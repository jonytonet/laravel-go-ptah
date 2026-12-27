package ptah

import (
	"log/slog"
	"regexp"
	"strconv"
	"strings"
)

// CellMethod computes the text of a cell (colsMetodoCustom). args are the ones
// in the config, with %field% replaced by the value of the row. The text is
// escaped unless the column has colsMetodoRaw.
type CellMethod func(args []any, row Record) string

// ActionVisibility decides whether an action shows for a row, for an
// actionVisibleWhen that names a function ("@CanPay"). The row does not have
// the columns the person cannot see.
type ActionVisibility func(row Record) bool

// methodName compares names as the PHP compares classes: either slash, any
// case, and App\Services\ or not.
func methodName(name string) string {
	name = strings.ToLower(strings.Trim(strings.ReplaceAll(strings.TrimSpace(name), "/", `\`), `\`))
	return strings.TrimPrefix(name, `app\services\`)
}

func visibilityName(name string) string {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	return strings.ToLower(strings.Trim(strings.TrimSpace(strings.ReplaceAll(name, "/", `\`)), `\`))
}

var (
	methodCall = regexp.MustCompile(`^(.+)\\(\w+)\((.*)\)\n?$`)
	fieldToken = regexp.MustCompile(`^%([\w.]+)%$`)
)

// cellText calls the function a config names, such as
// CellFormatter\dateTime(%created_at%, 'd/m/Y'). It is false when nothing is
// registered under that name; the cell then shows its value.
func (p *Ptah) cellText(call string, row Record) (text string, ok bool) {
	parts := methodCall.FindStringSubmatch(call)
	if parts == nil {
		return "", false
	}
	method := p.cellMethods[methodName(parts[1]+`\`+parts[2])]
	if method == nil {
		return "", false
	}
	var args []any
	if list := strings.Trim(parts[3], " \t\n\r\x00\v"); list != "" {
		for _, token := range splitArguments(list) {
			args = append(args, argument(token, row))
		}
	}
	defer func() {
		if cause := recover(); cause != nil {
			slog.Warn("ptah: a cell method panicked; the cell shows the value", "call", call, "panic", cause)
			text, ok = "", false
		}
	}()
	return method(args, row), true
}

func argument(token string, row Record) any {
	token = strings.Trim(token, " \t\n\r\x00\v")
	if field := fieldToken.FindStringSubmatch(token); field != nil {
		if v := row[field[1]]; v != nil {
			return v
		}
		var v any = row
		for part := range strings.SplitSeq(field[1], ".") {
			if list, ok := v.([]any); ok {
				i, err := strconv.Atoi(part)
				if err != nil || i < 0 || i >= len(list) {
					return ""
				}
				v = list[i]
			} else {
				v = asMap(v)[part]
			}
		}
		if v == nil {
			return ""
		}
		return v
	}
	if n := len(token); n >= 2 && (token[0] == '\'' || token[0] == '"') && token[n-1] == token[0] {
		return token[1 : n-1]
	}
	if isNumericText(token) {
		if n, err := strconv.ParseInt(token, 10, 64); err == nil {
			return n
		}
		return phpFloat(token)
	}
	return token
}

// splitArguments is str_getcsv: commas inside double quotes do not split.
func splitArguments(text string) []string {
	var out []string
	for {
		var field strings.Builder
		rest := strings.TrimLeft(text, " \t\n\r\v\f")
		if strings.HasPrefix(rest, `"`) {
			i := 1
			for ; i < len(rest); i++ {
				if rest[i] == '\\' && i+1 < len(rest) {
					field.WriteByte(rest[i])
					i++
				} else if rest[i] == '"' {
					if i+1 >= len(rest) || rest[i+1] != '"' {
						i++
						break
					}
					i++
				}
				field.WriteByte(rest[i])
			}
			text = rest[i:]
		}
		value, more, found := strings.Cut(text, ",")
		out = append(out, field.String()+value)
		if !found {
			return out
		}
		text = more
	}
}

// actionVisible decides actionVisibleWhen. Without a rule the action always
// shows; a rule that cannot be read hides it.
func (p *Ptah) actionVisible(action map[string]any, row Record) (visible bool) {
	switch when := action["actionVisibleWhen"].(type) {
	case nil:
		return true
	case []any:
		for _, rule := range when {
			if !ruleMatches(asMap(rule), row) {
				return false
			}
		}
		return true
	case map[string]any:
		return ruleMatches(when, row)
	case string:
		when = strings.TrimSpace(when)
		if !strings.HasPrefix(when, "@") {
			return when == ""
		}
		check := p.visibility[visibilityName(when)]
		if check == nil {
			p.warnOnce("visibility:"+when, "ptah: an actionVisibleWhen function is not registered; the action stays hidden", "name", when)
			return false
		}
		defer func() {
			if cause := recover(); cause != nil {
				p.warnOnce("panic:"+when, "ptah: an actionVisibleWhen function panicked; the action stays hidden", "name", when, "panic", cause)
				visible = false
			}
		}()
		return check(row)
	}
	return false
}
