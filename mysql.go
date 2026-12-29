package ptah

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"go.laravel.com/db"
)

// MySQL. The package writes its SQL for PostgreSQL, and every statement goes
// through sql.go. On MySQL it is translated there, so PostgreSQL receives what
// it always did. The translation knows the constructs this package uses, not
// the whole language.

func onMySQL(ctx context.Context) bool {
	dialect := db.From(ctx).Dialect()
	return dialect == db.MySQL || dialect == db.MariaDB
}

// prepared is the statement as the database of ctx reads it.
func prepared(ctx context.Context, query string) string {
	if onMySQL(ctx) {
		return toMySQL(query)
	}
	return numbered(query)
}

// sqlToken is a piece of a statement; kind is 's' for a text, 'q' for a quoted
// identifier, 'w' for a word, 'n' for a number, ' ' for a space, and 'p' for
// the rest.
type sqlToken struct {
	kind byte
	text string
}

func (t sqlToken) is(word string) bool { return t.kind != 's' && strings.EqualFold(t.text, word) }

func sqlTokens(query string) []sqlToken {
	var out []sqlToken
	for i := 0; i < len(query); {
		c, start := query[i], i
		kind := byte('p')
		switch {
		case c == '\'' || c == '"':
			kind = 's'
			if c == '"' {
				kind = 'q'
			}
			for i++; i < len(query); i++ {
				if query[i] == c {
					if i+1 < len(query) && query[i+1] == c {
						i++
						continue
					}
					break
				}
			}
			i = min(i+1, len(query))
		case isWordByte(c) && !isDigit(rune(c)):
			for kind = 'w'; i < len(query) && isWordByte(query[i]); {
				i++
			}
		case isDigit(rune(c)):
			for kind = 'n'; i < len(query) && (isDigit(rune(query[i])) || query[i] == '.'); {
				i++
			}
		case strings.IndexByte(" \t\r\n", c) >= 0:
			for kind = ' '; i < len(query) && strings.IndexByte(" \t\r\n", query[i]) >= 0; {
				i++
			}
		case strings.HasPrefix(query[i:], "::"):
			i += 2
		default:
			i++
		}
		out = append(out, sqlToken{kind, query[start:i]})
	}
	return out
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// before is the index of the last token before i that is not a space, or -1.
func before(tokens []sqlToken, i int) int {
	for i--; i >= 0 && tokens[i].kind == ' '; {
		i--
	}
	return i
}

func after(tokens []sqlToken, i int) int {
	for i++; i < len(tokens) && tokens[i].kind == ' '; {
		i++
	}
	return i
}

// notFunctions are the words that come before a parenthesis without calling it.
var notFunctions = []string{"in", "and", "or", "not", "where", "select", "on", "as", "then", "else", "when", "case", "by", "values", "set", "like", "having", "from", "any", "exists"}

// operandStart is where the expression that ends at the last token begins.
func operandStart(tokens []sqlToken) int {
	i := len(tokens) - 1
	if tokens[i].is(")") {
		for depth := 0; i >= 0; i-- {
			if tokens[i].is(")") {
				depth++
			} else if tokens[i].is("(") {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if i > 0 && tokens[i-1].kind == 'w' && !slices.Contains(notFunctions, strings.ToLower(tokens[i-1].text)) {
			i--
		}
	}
	for i > 1 && tokens[i-1].is(".") {
		i -= 2
	}
	return max(i, 0)
}

// mysqlText is a value read as text. The collation makes it comparable with a
// column of any other.
const mysqlText = "char) collate utf8mb4_unicode_ci"

// mysqlCasts are the types of MySQL for those a cast names; an empty one means
// that a bound value needs no cast.
var mysqlCasts = map[string][2]string{
	"text": {"", mysqlText}, "boolean": {"", "signed"}, "bigint": {"", "signed"}, "integer": {"", "signed"},
	"numeric": {"decimal(65, 20)", "decimal(65, 20)"}, "date": {"date", "date"}, "time": {"time(6)", "time(6)"},
	"timestamp": {"datetime(6)", "datetime(6)"}, "timestamptz": {"datetime(6)", "datetime(6)"},
	"json": {"", mysqlText}, "jsonb": {"", mysqlText},
}

// mysqlReserved are the names of columns that PostgreSQL takes without quotes
// and MySQL does not.
var mysqlReserved = []string{"key", "rows"}

var (
	secondsSince  = regexp.MustCompile(`extract\(epoch from \(?localtimestamp - ([\w."]+)\)?\)::bigint`)
	pluralOfUnits = regexp.MustCompile(`\? \* interval '1 (second|day)'`)
	jsonMember    = regexp.MustCompile(`->> '(\w+)'`)
	countedWhere  = regexp.MustCompile(`count\(\*\) filter \(where ((?:[^()]|\([^()]*\))*)\)`)
	conflictOn    = regexp.MustCompile(`on conflict \([^)]*\) do update set`)
)

func toMySQL(query string) string {
	query = secondsSince.ReplaceAllString(query, "timestampdiff(second, $1, localtimestamp)")
	query = pluralOfUnits.ReplaceAllString(query, "interval ? $1")
	query = jsonMember.ReplaceAllString(query, "->> '$$.$1'")
	query = countedWhere.ReplaceAllString(query, "count(case when $1 then 1 end)")
	query = strings.ReplaceAll(query, "is not distinct from", "<=>")
	query = strings.Replace(query, " default values", " () values ()", 1)
	upsert := conflictOn.MatchString(query)
	query = conflictOn.ReplaceAllString(query, "on duplicate key update")

	in := sqlTokens(query)
	out := make([]sqlToken, 0, len(in))
	for i := 0; i < len(in); i++ {
		t := in[i]
		last := before(out, len(out))
		switch {
		case t.kind == 'q':
			t.text = "`" + strings.ReplaceAll(t.text[1:len(t.text)-1], `""`, `"`) + "`"
		case t.text == "::" && last >= 0:
			i = castToMySQL(in, i, &out)
			continue
		case t.kind != 'w':
		case t.is("ilike"):
			t.text = "like"
		case t.is("current_timestamp"), t.is("localtimestamp"):
			// Without the fraction, rows of the same second would have no order.
			if next := after(in, i); next >= len(in) || !in[next].is("(") {
				t.text += "(6)"
			}
		case t.is("excluded"):
			// excluded.name is values(name).
			name := in[i+2]
			if name.kind == 'q' {
				name.text = "`" + name.text[1:len(name.text)-1] + "`"
			} else if slices.Contains(mysqlReserved, name.text) {
				name.text = "`" + name.text + "`"
			}
			out = append(out, sqlToken{'p', "values(" + name.text + ")"})
			i += 2
			continue
		case t.is("returning"):
			// The id comes from the driver (see [firstRecord]).
			for len(out) > 0 && out[len(out)-1].kind == ' ' {
				out = out[:len(out)-1]
			}
			if upsert {
				out = append(out, sqlToken{'p', ", id = last_insert_id(id)"})
			}
			i = len(in)
			continue
		case slices.Contains(mysqlReserved, t.text):
			if last < 0 || !slices.ContainsFunc([]string{"primary", "foreign", "duplicate", "unique"}, out[last].is) {
				t.text = "`" + t.text + "`"
			}
		}
		out = append(out, t)
	}
	return tokensText(out)
}

func tokensText(tokens []sqlToken) string {
	var out strings.Builder
	for _, t := range tokens {
		out.WriteString(t.text)
	}
	return out.String()
}

// castToMySQL writes the cast that in[i] begins, and returns the index of its
// last token.
func castToMySQL(in []sqlToken, i int, out *[]sqlToken) int {
	start := operandStart(*out)
	bound := start == len(*out)-1 && (*out)[start].is("?")
	target, known := mysqlCasts[strings.ToLower(in[i+1].text)]
	i++
	if !known {
		return i
	}
	kind := target[1]
	if bound {
		kind = target[0]
	}
	if kind != "" {
		if kind != mysqlText {
			kind += ")"
		}
		// One token, so a second cast takes it whole.
		*out = append((*out)[:start], sqlToken{'p', "cast(" + tokensText((*out)[start:]) + " as " + kind})
	}
	// A day after a date is an interval, and not a sum.
	if plus := after(in, i); kind == "date" && plus < len(in) && in[plus].is("+") {
		if days := after(in, plus); days < len(in) && in[days].kind == 'n' {
			*out = append(*out, sqlToken{'p', " + interval " + in[days].text + " day"})
			return days
		}
	}
	return i
}

// mysqlKinds are the names PostgreSQL gives to the types of MySQL, which are
// the ones the engine knows.
var mysqlKinds = map[string]string{
	"varchar": "character varying", "char": "character", "tinytext": "text", "text": "text", "mediumtext": "text", "longtext": "text",
	"tinyint": "smallint", "smallint": "smallint", "year": "smallint", "mediumint": "integer", "int": "integer", "bigint": "bigint",
	"decimal": "numeric", "float": "real", "double": "double precision", "date": "date", "datetime": "timestamp without time zone",
	"timestamp": "timestamp without time zone", "time": "time without time zone", "json": "json", "enum": "USER-DEFINED", "set": "text",
}

// mysqlShape describes the columns of a table with the names and the values
// of the catalog of PostgreSQL.
func mysqlShape(ctx context.Context, table string) ([]Record, error) {
	rows, err := selectRecords(ctx, frag(`select column_name as "name", column_type as "udt", data_type as "kind", is_nullable as "nullable", column_default as "fallback",
			extra as "extra", character_maximum_length as "length", character_maximum_length as "size", numeric_precision as "precision", numeric_scale as "scale"
		from information_schema.columns where table_schema = database() and table_name = ? order by ordinal_position`, table))
	for _, r := range rows {
		extra, fallback := strings.ToLower(textAt(r, "extra")), r["fallback"]
		native := textAt(r, "kind")
		kind := firstFilled(mysqlKinds[native], native)
		if textAt(r, "udt") == "tinyint(1)" {
			kind = "boolean"
		}
		text, set := fallback.(string)
		switch {
		case !set, strings.Contains(extra, "default_generated"):
		case kind == "boolean":
			fallback = map[bool]string{true: "true", false: "false"}[text == "1"]
		case slices.Contains([]string{"character varying", "character", "text", "USER-DEFINED"}, kind):
			fallback = "'" + strings.ReplaceAll(text, "'", "''") + "'"
		}
		r["kind"], r["fallback"], r["generated"] = kind, fallback, strings.Contains(extra, "auto_increment")
	}
	return rows, err
}

func mysqlForeignKeys(table string) fragment {
	return frag(`select k.column_name as "name", k.referenced_table_name as "target", k.referenced_column_name as "key"
		from information_schema.key_column_usage k join information_schema.columns c
			on c.table_schema = k.table_schema and c.table_name = k.table_name and c.column_name = k.column_name
		where k.table_schema = database() and k.table_name = ? and k.referenced_table_name is not null
			and not exists (select 1 from information_schema.key_column_usage other where other.constraint_schema = k.constraint_schema
				and other.constraint_name = k.constraint_name and other.table_name = k.table_name and other.ordinal_position > 1)
		order by c.ordinal_position`, table)
}

// mysqlChecks are the conditions on a column, with the texts between plain
// quotes.
func mysqlChecks(table, column string) fragment {
	return frag(`select replace(c.check_clause, '\\''', '''') as "def" from information_schema.check_constraints c join information_schema.table_constraints t
			on t.constraint_schema = c.constraint_schema and t.constraint_name = c.constraint_name
		where t.table_schema = database() and t.table_name = ? and c.check_clause like concat('%`+"`"+`', ?, '`+"`"+`%') order by c.constraint_name`, table, column)
}

var (
	inlineReference = regexp.MustCompile(`(\w+) bigint( not null)? references (\w+) \((\w+)\) on delete (cascade|set null)`)
	lastParenthesis = regexp.MustCompile(`\)\s*$`)
)

// tableForMySQL translates a "create table" of this package.
//
// A json of ptah, which is not a jsonb, is a text there: the JSON type of MySQL sorts the keys, and
// the filters of a person and the changes of a record have an order.
func tableForMySQL(statement string) string {
	var keys strings.Builder
	statement = inlineReference.ReplaceAllStringFunc(statement, func(found string) string {
		m := inlineReference.FindStringSubmatch(found)
		// MySQL reads a reference beside the column, and ignores it.
		keys.WriteString(", foreign key (" + m[1] + ") references " + m[3] + " (" + m[4] + ") on delete " + m[5])
		return m[1] + " bigint unsigned" + m[2]
	})
	for _, change := range [][2]string{
		{"bigserial primary key", "bigint unsigned auto_increment primary key"}, {"timestamp(6)", "datetime(6)"}, {"timestamptz", "datetime(6)"},
		{"numeric(", "decimal("}, {" uuid", " char(36)"}, {" json,", " longtext,"},
	} {
		statement = strings.ReplaceAll(statement, change[0], change[1])
	}
	statement = toMySQL(statement)
	if keys.Len() > 0 {
		statement = lastParenthesis.ReplaceAllString(statement, keys.String()+")")
	}
	return statement
}

// describe reads the columns of a table: query asks PostgreSQL.
func describe(ctx context.Context, table string, query fragment) ([]Record, error) {
	if onMySQL(ctx) {
		return mysqlShape(ctx, table)
	}
	return selectRecords(ctx, query)
}

// addToUsersOnMySQL adds the columns that are not there: MySQL has no "add
// column if not exists".
func addToUsersOnMySQL(ctx context.Context, wanted []string) error {
	columns, err := readColumns(ctx, "users")
	if err != nil {
		return err
	}
	for _, definition := range wanted {
		name, _, _ := strings.Cut(definition, " ")
		if !slices.ContainsFunc(columns, func(c tableColumn) bool { return c.name == name }) {
			if err := runAll(ctx, "alter table users add column "+definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// insertsReturning is an insert that gives the id back; mysqlNotNull is the
// error of a column that takes no null.
var (
	insertsReturning = regexp.MustCompile(`(?s)^\s*insert .* returning "?id"?\s*$`)
	mysqlNotNull     = regexp.MustCompile(`Column '(\w+)' cannot be null|Field '(\w+)' doesn't have a default value`)
)

func mysqlInsert(ctx context.Context, query fragment) (Record, error) {
	result, err := db.From(ctx).ExecContext(ctx, toMySQL(query.sql), query.args...)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	return Record{"id": id}, err
}

// mysqlTypes asks for the types of a query outside the transaction, where the
// driver tells them. It reads no row.
func mysqlTypes(ctx context.Context, query fragment) ([]string, error) {
	sql := strings.TrimSuffix(toMySQL(query.sql), " for update")
	rows, err := db.From(ctx).Pool().QueryContext(ctx, "select * from ("+sql+") as q limit 0", query.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	kinds := make([]string, len(columns))
	for i, column := range columns {
		kinds[i] = column.DatabaseTypeName()
	}
	return kinds, err
}
