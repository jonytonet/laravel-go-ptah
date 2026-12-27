package ptah

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/db"
)

// fragment is a piece of SQL and the values bound to its ? placeholders. Text
// from a config or a request never becomes SQL: it is a bound value, or an
// identifier checked against the columns of the database.
type fragment struct {
	sql  string
	args []any
}

func frag(sql string, args ...any) fragment { return fragment{sql: sql, args: args} }

func (f fragment) empty() bool { return f.sql == "" }

// joinFragments joins the non-empty fragments with AND or OR, each in
// parentheses.
func joinFragments(word string, parts ...fragment) fragment {
	parts = slices.DeleteFunc(slices.Clone(parts), fragment.empty)
	if len(parts) == 1 {
		return parts[0]
	}
	var out fragment
	texts := make([]string, len(parts))
	for i, part := range parts {
		texts[i] = "(" + part.sql + ")"
		out.args = append(out.args, part.args...)
	}
	out.sql = strings.Join(texts, " "+word+" ")
	return out
}

func allOf(parts ...fragment) fragment { return joinFragments("AND", parts...) }
func anyOf(parts ...fragment) fragment { return joinFragments("OR", parts...) }

var (
	safeIdentifier  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)
	plainIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// isSafe reports a column, or a table and a column (SqlIdentifier of the PHP).
func isSafe(identifier string) bool { return safeIdentifier.MatchString(identifier) }

func isPlain(identifier string) bool { return plainIdentifier.MatchString(identifier) }

// quote quotes an identifier. It panics on an unsafe one: the caller checks
// identifiers first, and quoting anyway would hide that it did not.
func quote(identifier string) string {
	if !isSafe(identifier) {
		panic("ptah: unsafe SQL identifier " + strconv.Quote(identifier))
	}
	return `"` + strings.ReplaceAll(identifier, ".", `"."`) + `"`
}

// numbered rewrites ? placeholders to $1, $2, and so on, leaving quoted text
// alone.
func numbered(query string) string {
	var out strings.Builder
	var inside byte
	n := 0
	for i := range len(query) {
		c := query[i]
		switch {
		case inside != 0:
			if c == inside {
				inside = 0
			}
		case c == '\'' || c == '"':
			inside = c
		case c == '?':
			n++
			out.WriteByte('$')
			out.WriteString(strconv.Itoa(n))
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

// selectRecords reads rows whose columns are only known when the screen is
// configured, so there is no struct for them. It joins the transaction of ctx.
func selectRecords(ctx context.Context, query fragment) ([]Record, error) {
	rows, err := db.From(ctx).QueryContext(ctx, numbered(query.sql), query.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	records := []Record{}
	for rows.Next() {
		record, err := scanRecord(rows, columns)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// firstRecord reads the first row, or nil when there is none.
func firstRecord(ctx context.Context, query fragment) (Record, error) {
	records, err := selectRecords(ctx, query)
	if err != nil || len(records) == 0 {
		return nil, err
	}
	return records[0], nil
}

func execute(ctx context.Context, query fragment) (int64, error) {
	result, err := db.From(ctx).ExecContext(ctx, numbered(query.sql), query.args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func scanRecord(rows *sql.Rows, columns []*sql.ColumnType) (Record, error) {
	values := make([]any, len(columns))
	into := make([]any, len(columns))
	for i := range values {
		into[i] = &values[i]
	}
	if err := rows.Scan(into...); err != nil {
		return nil, err
	}
	record := make(Record, len(columns))
	for i, column := range columns {
		value, err := columnValue(column.DatabaseTypeName(), values[i])
		if err != nil {
			return nil, err
		}
		record[column.Name()] = value
	}
	return record, nil
}

// columnValue converts a value of the driver to its JSON form by the type the
// database reports. A decimal stays text: a float64 would lose cents.
func columnValue(kind string, value any) (any, error) {
	switch x := value.(type) {
	case nil:
		return nil, nil
	case time.Time:
		switch kind {
		case "DATE":
			return x.Format(time.DateOnly), nil
		case "TIMESTAMPTZ":
			return x.UTC().Format(time.RFC3339Nano), nil
		}
		return x.Format("2006-01-02T15:04:05.999999999"), nil
	case []byte:
		return columnValue(kind, string(x))
	case string:
		switch kind {
		case "JSON", "JSONB":
			return decodeJSON([]byte(x))
		case "TIME":
			// The driver writes 10:30:00.000000.
			if whole, frac, ok := strings.Cut(x, "."); ok {
				if frac = strings.TrimRight(frac, "0"); frac == "" {
					return whole, nil
				}
				return whole + "." + frac, nil
			}
		}
		return x, nil
	}
	return canonical(value), nil
}

// tableColumn is a column as information_schema describes it.
type tableColumn struct {
	name     string
	dataType string
	nullable bool
	// defaultValue is the DEFAULT as the database writes it; empty for none.
	defaultValue string
}

// readColumns describes a table of the public schema; empty when it does not
// exist.
func readColumns(ctx context.Context, table string) ([]tableColumn, error) {
	records, err := selectRecords(ctx, frag(`select column_name::text as name, data_type::text as kind, is_nullable::text as nullable, column_default::text as fallback
		from information_schema.columns where table_schema = 'public' and table_name = ? order by ordinal_position`, table))
	if err != nil {
		return nil, err
	}
	columns := make([]tableColumn, len(records))
	for i, r := range records {
		columns[i] = tableColumn{
			name: scalarText(r["name"]), dataType: scalarText(r["kind"]),
			nullable: r["nullable"] == "YES", defaultValue: strings.TrimSpace(scalarText(r["fallback"])),
		}
	}
	return columns, nil
}

// catalog remembers the columns of the tables a request touches. Nothing from
// a config or a client becomes the name of a table or a column without being
// found here first. It serves one request, so it needs no lock.
type catalog struct {
	tables map[string][]tableColumn
}

func newCatalog(table string, columns []tableColumn) *catalog {
	return &catalog{tables: map[string][]tableColumn{table: columns}}
}

func (c *catalog) columns(ctx context.Context, table string) ([]tableColumn, error) {
	if !isPlain(table) {
		return nil, nil
	}
	if found, ok := c.tables[table]; ok {
		return found, nil
	}
	found, err := readColumns(ctx, table)
	if err != nil {
		return nil, err
	}
	c.tables[table] = found
	return found, nil
}

func (c *catalog) hasTable(ctx context.Context, table string) (bool, error) {
	columns, err := c.columns(ctx, table)
	return len(columns) > 0, err
}

// columnType is the type of table.column; empty unless both exist.
func (c *catalog) columnType(ctx context.Context, table, column string) (string, error) {
	columns, err := c.columns(ctx, table)
	if err != nil {
		return "", err
	}
	for _, found := range columns {
		if strings.EqualFold(found.name, column) {
			return found.dataType, nil
		}
	}
	return "", nil
}
