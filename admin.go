package ptah

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/web"
)

// What the screens of the modules share: companies, roles, users, the menu.

const adminPageSize = 20

// adminFlag reads a switch; a request that does not send it keeps fallback.
func adminFlag(input map[string]any, key string, fallback bool) bool {
	if value, sent := input[key]; sent {
		return truthyFilter(value)
	}
	return fallback
}

// wholeAt reads a number, or a text that is one; anything else is zero.
func wholeAt(input map[string]any, key string) int64 {
	if text, ok := input[key].(string); ok {
		n, _ := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		return n
	}
	return intValue(input[key])
}

// optionalNumber is nil unless the value is a number.
func optionalNumber(v any) any {
	if !isNumeric(v) {
		return nil
	}
	return int64(floatOf(v))
}

func pageAt(input map[string]any) int64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(textAt(input, "page")), 10, 31)
	return max(int64(n), 1)
}

// pathID is an id of the path; zero, which no record has, when it is not one.
func pathID(r *web.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return max(n, 0)
}

func toast(text, level string) object { return object{"text": text, "level": level} }

// adminQuery is a page of a table.
type adminQuery struct {
	table, columns, order string
	where                 fragment
	size                  int64
	// ranges leaves from and to null in an empty page; without it they are zero.
	ranges bool
}

// read clamps the page to the last one.
func (q adminQuery) read(ctx context.Context, page int64) ([]Record, object, error) {
	where := allOf(frag("true"), q.where)
	counted, err := firstRecord(ctx, frag("select count(*) as total from "+q.table+" where "+where.sql, where.args...))
	if err != nil {
		return nil, nil, err
	}
	size := max(q.size, 1)
	total, _ := intOf(counted["total"])
	last := max((total+size-1)/size, 1)
	page = min(page, last)
	records, err := selectRecords(ctx, frag("select "+firstFilled(q.columns, "*")+" from "+q.table+" where "+where.sql+" order by "+q.order+" limit ? offset ?",
		append(where.args, size, (page-1)*size)...))
	if err != nil {
		return nil, nil, err
	}
	var from, to any
	if len(records) > 0 {
		from, to = (page-1)*size+1, (page-1)*size+int64(len(records))
	} else if !q.ranges {
		from, to = int64(0), int64(0)
	}
	return records, object{"page": page, "last_page": last, "per_page": size, "total": total, "from": from, "to": to}, nil
}

// saveRow writes pairs of column and value with the timestamps. A zero id
// creates the row.
func saveRow(ctx context.Context, table string, id int64, pairs ...any) error {
	var values assignments
	for i := 0; i+1 < len(pairs); i += 2 {
		values.set(pairs[i].(string), frag("?", pairs[i+1]))
	}
	values.set("updated_at", frag("current_timestamp"))
	statement := updateTable(table, values, frag("id = ?", id))
	if id == 0 {
		values.set("created_at", frag("current_timestamp"))
		statement = insertInto(table, values)
	}
	_, err := execute(ctx, statement)
	return err
}

// trash hides rows; they stay in the table.
func trash(ctx context.Context, table string, where fragment) error {
	_, err := execute(ctx, updateTable(table, assignments{{"deleted_at", frag("current_timestamp")}}, allOf(frag("deleted_at is null"), where)))
	return err
}

func anyRow(ctx context.Context, query fragment) (bool, error) {
	row, err := firstRecord(ctx, query)
	return row != nil, err
}

// kept is a row by its id, unless it is in the trash; nil when there is none.
func kept(ctx context.Context, table string, id int64) (Record, error) {
	return firstRecord(ctx, frag("select * from "+table+" where id = ? and deleted_at is null", id))
}

// outcome answers an action: ok, the messages, and extra. The first danger
// message is the error, and any error makes the answer a 422. listed also puts
// the errors of the fields in it.
func outcome(messages []any, errors ordered, extra object, listed bool) *web.Response {
	var failure any
	for _, message := range messages {
		if failure == nil && textAt(message, "level") == "danger" {
			failure = textAt(message, "text")
		}
	}
	out := object{"ok": failure == nil && len(errors.keys) == 0, "messages": append([]any{}, messages...)}
	if len(errors.keys) > 0 {
		failure = nil
	}
	out["error"] = failure
	if listed {
		out["errors"] = errors
	}
	for key, value := range extra {
		out[key] = value
	}
	if out["ok"] == true {
		return respond(out)
	}
	return unprocessable(out)
}

func done(text string) *web.Response {
	return outcome([]any{toast(text, "success")}, ordered{}, nil, false)
}

// rule is the text of a failed validation.
func (p *Ptah) rule(key, attribute string, n ...int64) string {
	limit := ""
	if len(n) > 0 {
		limit = strconv.FormatInt(n[0], 10)
	}
	return p.t(key, "attribute", attribute, "n", limit)
}

func isLonger(text string, n int) bool { return len([]rune(text)) > n }

func isBlank(text string) bool { return strings.TrimSpace(text) == "" }

// sendAdmin answers with a value, or with the error.
func sendAdmin(value any, err error) *web.Response {
	if err != nil {
		return web.Fail(err)
	}
	return respond(value)
}

func denied() error { return web.Errorf(http.StatusForbidden, "Forbidden") }

// roundTrip turns a struct into canonical values.
func roundTrip(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	out, _ := decodeJSON(data)
	return out
}
