package ptah

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/str"
)

// forgeField is a column of --fields, or of a table that exists.
type forgeField struct {
	name, kind string
	size       int64
	// precision and scale are of a decimal.
	precision, scale        int64
	nullable, unique, index bool
	// fallback is the default of the column; nil for none.
	fallback *string
	label    string
	options  []string
	// foreign is the table a foreignId points at.
	foreign string
}

var forgeKinds = []string{
	"string", "char", "text", "longtext", "integer", "biginteger", "smallinteger", "decimal", "float", "double", "boolean",
	"date", "datetime", "timestamp", "time", "json", "jsonb", "enum",
}

// PostgreSQL has no unsigned or tiny integers.
var forgeAliases = map[string]string{
	"int": "integer", "unsignedinteger": "integer", "uint": "integer", "uint4": "integer", "mediuminteger": "integer", "unsignedmediuminteger": "integer",
	"bigint": "biginteger", "unsignedbiginteger": "biginteger", "ubigint": "biginteger", "ubigint8": "biginteger",
	"foreignid": "biginteger", "foreign": "biginteger",
	"tinyinteger": "smallinteger", "unsignedsmallinteger": "smallinteger", "unsignedtinyinteger": "smallinteger", "bool": "boolean",
}

// The columns ptah fills in by itself.
var filledColumns = []string{"id", "created_at", "updated_at", "deleted_at", "created_by", "updated_by", "deleted_by"}

var (
	forgeColumn = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	plainNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
	forgeEntity = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
)

// splitOutside splits text at a separator that is not inside parentheses.
func splitOutside(text string, separator rune) []string {
	depth := 0
	parts := []string{""}
	for _, r := range text {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		if r == separator && depth == 0 {
			parts = append(parts, "")
		} else {
			parts[len(parts)-1] += string(r)
		}
	}
	return parts
}

// parseFields reads "name:string(120),price:decimal(10,2):nullable".
func parseFields(spec string) ([]forgeField, error) {
	var fields []forgeField
	for _, raw := range splitOutside(spec, ',') {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		f, err := parseField(raw)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(fields, func(other forgeField) bool { return other.name == f.name }) {
			return nil, fmt.Errorf("the field %q appears twice", f.name)
		}
		fields = append(fields, f)
	}
	if len(fields) == 0 {
		return nil, errors.New(`give at least one field, as in --fields="name:string,price:decimal(10,2)"`)
	}
	return fields, nil
}

func parseField(raw string) (f forgeField, err error) {
	parts := splitOutside(raw, ':')
	f.name = strings.TrimSpace(parts[0])
	switch {
	case !forgeColumn.MatchString(f.name) || strings.Trim(f.name, "_") == "":
		return f, fmt.Errorf("the field name %q is not valid: use snake_case", f.name)
	case slices.Contains(filledColumns, f.name):
		return f, fmt.Errorf("ptah fills %q in by itself: leave it out of the fields", f.name)
	}
	kind, arguments := "string", ""
	if len(parts) > 1 {
		kind, arguments, _ = strings.Cut(strings.TrimSpace(parts[1]), "(")
		arguments = strings.TrimRight(arguments, ")")
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "foreignid" || kind == "foreign" {
		f.foreign = relatedTable(f.name)
	}
	f.kind = firstFilled(forgeAliases[kind], kind)
	if !slices.Contains(forgeKinds, f.kind) {
		return f, fmt.Errorf("unknown type %q in %q: use %s, or a name of Laravel for PHP such as unsignedBigInteger or foreignId",
			kind, raw, strings.Join(forgeKinds, ", "))
	}

	var numbers []int64
	for part := range strings.SplitSeq(arguments, ",") {
		if n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 32); err == nil && n >= 0 {
			numbers = append(numbers, n)
		}
	}
	number := func(i int, fallback int64) int64 {
		if i < len(numbers) {
			return numbers[i]
		}
		return fallback
	}
	switch f.kind {
	case "string", "char":
		f.size = number(0, 255)
	case "decimal":
		f.precision, f.scale = number(0, 10), number(1, 2)
	case "enum":
		for value := range strings.SplitSeq(arguments, "|") {
			if value = strings.TrimSpace(value); value != "" {
				f.options = append(f.options, value)
			}
		}
		if len(f.options) == 0 {
			return f, fmt.Errorf("%q needs its values, as in enum(draft|published)", raw)
		}
	}
	for _, modifier := range parts[min(2, len(parts)):] {
		modifier = strings.TrimSpace(modifier)
		key, value, valued := strings.Cut(modifier, "=")
		value = strings.TrimSpace(value)
		if inner, ok := strings.CutPrefix(modifier, "default("); ok && strings.HasSuffix(inner, ")") {
			key, value, valued = "default", strings.TrimSpace(strings.TrimSuffix(inner, ")")), true
		}
		switch {
		case modifier == "nullable":
			f.nullable = true
		case modifier == "unique":
			f.unique = true
		case modifier == "index":
			f.index = true
		case key == "default" && valued:
			f.fallback = new(strings.Trim(value, `'"`))
		case (key == "label" || key == "surname") && valued:
			f.label = value
		case modifier != "":
			return f, fmt.Errorf("unknown modifier %q in %q", modifier, raw)
		}
	}
	return f, nil
}

// relatedTable is the table customer_id points at. The tables of ptah have its
// prefix.
func relatedTable(column string) string {
	table := plural(strings.TrimSuffix(column, "_id"))
	if slices.Contains([]string{"companies", "departments", "roles", "pages", "page_objects", "role_permissions", "user_roles", "permission_audits"}, table) {
		return "ptah_" + table
	}
	return table
}

func (f *forgeField) isNumber() bool {
	return slices.Contains([]string{"integer", "biginteger", "smallinteger", "decimal", "float", "double"}, f.kind)
}

func (f *forgeField) isMoment() bool { return f.kind == "datetime" || f.kind == "timestamp" }

func (f *forgeField) isJSON() bool { return f.kind == "json" || f.kind == "jsonb" }

func (f *forgeField) isText() bool {
	return slices.Contains([]string{"string", "char", "text", "longtext"}, f.kind)
}

// needed reports whether a new record must bring the field.
func (f *forgeField) needed() bool { return !f.nullable && f.fallback == nil && f.kind != "boolean" }

// goName is the field of the model: customer_id is CustomerID.
func (f *forgeField) goName() string {
	var out strings.Builder
	for word := range strings.SplitSeq(f.name, "_") {
		if slices.Contains([]string{"id", "url", "api", "ip"}, word) {
			out.WriteString(strings.ToUpper(word))
		} else {
			out.WriteString(ucfirst(word))
		}
	}
	name := out.String()
	// model.Model is embedded, and TableName is a method of the model.
	if name == "Model" || name == "TableName" || name[0] >= '0' && name[0] <= '9' {
		name = "Field" + name
	}
	return name
}

func (f *forgeField) baseType() string {
	switch f.kind {
	case "integer":
		return "int32"
	case "biginteger":
		return "int64"
	case "smallinteger":
		return "int16"
	case "decimal":
		return "numeric.Decimal"
	case "float", "double":
		return "float64"
	case "boolean":
		return "bool"
	case "date":
		return "date.Date"
	case "datetime", "timestamp":
		return "time.Time"
	case "json", "jsonb":
		return "db.JSON[any]"
	}
	return "string"
}

// zeroDefault reports whether the default is the zero value of the type, which
// writing it is the same as leaving it out.
func (f *forgeField) zeroDefault() bool {
	n, err := strconv.ParseFloat(*f.fallback, 64)
	return *f.fallback == "" || *f.fallback == "false" || err == nil && n == 0 && f.isNumber()
}

// pointer reports whether the model needs a pointer: for null, and to write a
// zero in a column whose default is another value.
func (f *forgeField) pointer() bool {
	return f.nullable || f.fallback != nil && (f.isNumber() || f.kind == "boolean") && !f.zeroDefault()
}

func (f *forgeField) modelType() string {
	if f.pointer() {
		return "*" + f.baseType()
	}
	return f.baseType()
}

func (f *forgeField) modelLine() string {
	tag, name := "json:"+strconv.Quote(f.name), ""
	if str.Snake(f.goName()) != f.name {
		name = f.name
	}
	if f.fallback != nil && !f.zeroDefault() {
		name += ",default"
	}
	if name != "" {
		tag += " db:" + strconv.Quote(name)
	}
	return fmt.Sprintf("%s %s `%s`", f.goName(), f.modelType(), tag)
}

// goLiteral is a value as Go source, in the type of the column.
func (f *forgeField) goLiteral(value string) string {
	if f.kind == "boolean" && (value == "true" || value == "false") {
		return value
	}
	if f.isNumber() && plainNumber.MatchString(value) {
		return value
	}
	return strconv.Quote(value)
}

var blueprintMethods = map[string]string{
	"string": "String", "char": "Char", "text": "Text", "longtext": "LongText", "integer": "Integer", "biginteger": "BigInteger",
	"smallinteger": "SmallInteger", "float": "Float", "double": "Double", "boolean": "Boolean", "date": "Date", "datetime": "DateTime",
	"timestamp": "TimestampTZ", "time": "Time", "json": "JSON", "jsonb": "JSONB",
}

// columnLine adds the column in a migration.
func (f *forgeField) columnLine() string {
	name := strconv.Quote(f.name)
	line := "table."
	switch {
	case f.foreign != "":
		line += "ForeignID(" + name + ")"
	case f.kind == "enum":
		line += "Enum(" + name + ", " + f.quotedOptions() + ")"
	case f.kind == "decimal":
		line += fmt.Sprintf("Decimal(%s, %d, %d)", name, f.precision, f.scale)
	default:
		line += blueprintMethods[f.kind] + "(" + name + ")"
		if (f.kind == "string" || f.kind == "char") && f.size != 255 {
			line += fmt.Sprintf(".Length(%d)", f.size)
		}
	}
	if f.nullable {
		line += ".Nullable()"
	}
	if f.fallback != nil {
		line += ".Default(" + f.goLiteral(*f.fallback) + ")"
	}
	switch {
	case f.unique:
		line += ".Unique()"
	case f.index, f.foreign == "" && f.kind == "biginteger" && strings.HasSuffix(f.name, "_id"):
		line += ".Index()"
	}
	if f.foreign != "" {
		line += ".References(" + strconv.Quote(f.foreign) + ")"
		if f.nullable {
			line += ".NullOnDelete()"
		} else {
			line += ".CascadeOnDelete()"
		}
	}
	return line
}

func (f *forgeField) quotedOptions() string {
	quoted := make([]string, len(f.options))
	for i, option := range f.options {
		quoted[i] = strconv.Quote(option)
	}
	return strings.Join(quoted, ", ")
}

// fake is the value of the field in a factory; empty to leave it out.
func (f *forgeField) fake() string {
	named := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(f.name, word) })
	}
	unique := ""
	if f.unique {
		unique = "Unique()."
	}
	value := ""
	switch f.kind {
	case "string", "char":
		switch {
		case f.size < 12:
			value = fmt.Sprintf("fake.%sAlphanumeric(%d)", unique, min(max(f.size, 1), 8))
		case named("email"):
			value = "fake." + unique + "Email()"
		case named("phone", "telefone", "celular", "fone"):
			value = "fake." + unique + "PhoneNumber()"
		case named("city", "cidade") && !f.unique:
			value = "fake.City()"
		case named("company", "empresa", "razao"):
			value = "fake." + unique + "Company()"
		case named("url", "site", "link"):
			value = "fake." + unique + "URL()"
		case named("name", "nome"):
			value = "fake." + unique + "Name()"
		case f.unique:
			value = "fake.Unique().Alphanumeric(12)"
		case f.size < 40:
			value = "fake.Word()"
		default:
			value = "fake.Words(3)"
		}
	case "text", "longtext":
		value = "fake.Paragraph()"
	case "enum":
		value = "fake.Pick(" + f.quotedOptions() + ")"
	case "integer", "biginteger", "smallinteger":
		value = f.baseType() + "(fake." + unique + "Number(1, 1000))"
		if strings.HasSuffix(f.name, "_id") {
			if f.pointer() {
				return ""
			}
			value = "1"
		}
	case "decimal":
		top := int64(1)
		for range min(max(f.precision-f.scale, 0), 3) {
			top *= 10
		}
		value = fmt.Sprintf("fake.Decimal(0, %d, %d)", max(top-1, 1), f.scale)
		if f.precision <= f.scale {
			value = fmt.Sprintf("fake.Decimal(0, 0, %d)", f.scale)
		}
	case "float", "double":
		value = "fake.Float(0, 1000)"
	case "boolean":
		value = "fake.Boolean(80)"
	case "date":
		value = "fake.PastDate(365 * 24 * time.Hour)"
	case "datetime", "timestamp":
		value = "fake.Past(30 * 24 * time.Hour)"
	case "time":
		value = `"10:30:00"`
	default:
		value = "db.NewJSON[any](map[string]any{})"
	}
	if f.pointer() {
		return "new(" + value + ")"
	}
	return value
}

// rules are the validation rules of the field in the JSON API. A partial update
// receives only what changes, but nothing there may become empty.
func (f *forgeField) rules(update bool) string {
	var out []string
	if f.needed() || update && f.isText() && !f.nullable {
		out = append(out, "rule.Required")
	}
	switch {
	case f.foreign != "":
		out = append(out, fmt.Sprintf(`rule.Exists(%q, "id")`, f.foreign))
	case f.kind == "enum":
		out = append(out, "rule.In("+f.quotedOptions()+")")
	case f.kind == "string" || f.kind == "char":
		out = append(out, fmt.Sprintf("rule.Max(%d)", f.size))
		if strings.Contains(f.name, "email") {
			out = append(out, "rule.Email")
		}
	}
	return strings.Join(out, ", ")
}

func (f *forgeField) ruleLine(update bool) string {
	if rules := f.rules(update); rules != "" {
		return "rule.Field(&f." + f.goName() + ", " + rules + ")"
	}
	return ""
}

func (f *forgeField) inputLine(update bool) string {
	kind := f.modelType()
	if update {
		kind = f.baseType()
		if f.nullable {
			kind = "*" + kind
		}
	}
	if f.isJSON() {
		kind = "any"
	}
	if update {
		kind = "validation.Sometimes[" + kind + "]"
	}
	return fmt.Sprintf("%s %s `json:%q`", f.goName(), kind, f.name)
}

// documentFunc is what the API needs for a JSON column that may be null.
const documentFunc = `
// document is nil for null, which the column then holds.
func document(value any) *db.JSON[any] {
	if value == nil {
		return nil
	}

	return new(db.NewJSON(value))
}
`

// createdLine sets the field of the model from the input of the API.
func (f *forgeField) createdLine() string {
	value := "form." + f.goName()
	switch {
	case f.isJSON() && f.pointer():
		value = "document(" + value + ")"
	case f.isJSON():
		value = "db.NewJSON(" + value + ")"
	}
	return f.goName() + ": " + value
}

func (f *forgeField) isMoney() bool {
	return slices.ContainsFunc([]string{"price", "preco", "valor", "value", "amount", "total", "cost", "custo", "salario", "salary"},
		func(word string) bool { return strings.Contains(f.name, word) })
}

// configColumn is the field in the config of the screen.
func (f *forgeField) configColumn() object {
	kind, align, rules := "text", "text-start", []any{}
	switch f.kind {
	case "string", "char":
		rules = append(rules, fmt.Sprintf("maxLength:%d", f.size))
	case "enum":
		kind = "select"
	case "boolean":
		kind, align = "boolean", "text-center"
	case "text", "longtext":
		kind = "textarea"
	case "integer", "biginteger", "smallinteger":
		kind, align, rules = "number", "text-end", append(rules, "integer")
	case "decimal", "float", "double":
		kind, align, rules = "number", "text-end", append(rules, "numeric")
	case "date":
		kind, align = "date", "text-center"
	case "datetime", "timestamp":
		kind, align = "datetime-local", "text-center"
	case "time":
		kind = "time"
	}
	if strings.Contains(f.name, "email") {
		rules = append(rules, "email")
	}
	column := object{
		"colsNomeFisico": f.name, "colsNomeLogico": firstFilled(f.label, fieldLabel(f.name)), "colsTipo": kind, "colsAlign": align,
		"colsGravar": true, "colsRequired": f.needed(), "colsValidations": rules, "colsIsFilterable": true,
	}
	switch {
	case f.kind == "boolean":
		column["colsRenderer"], column["colsHelper"] = "boolean", "yesOrNot"
	case kind == "date" || kind == "datetime-local":
		column["colsHelper"] = "dateFormat"
	case f.isMoney() && slices.Contains([]string{"decimal", "float", "double"}, f.kind):
		column["colsHelper"], column["colsReverse"] = "currencyFormat", true
		if f.kind == "decimal" {
			column["colsRenderer"] = "money"
		}
	case f.kind == "enum":
		options, order := object{}, []any{}
		for _, value := range f.options {
			options[fieldLabel(value)] = value
			order = append(order, value)
		}
		column["colsSelect"], column["colsSelectOrder"] = options, order
	}
	if strings.HasSuffix(f.name, "_id") {
		column["colsRelacao"], column["colsRelacaoExibe"] = "", ""
	}
	if f.fallback != nil {
		value := any(*f.fallback)
		if n, err := strconv.ParseFloat(*f.fallback, 64); err == nil && f.kind != "enum" {
			value = n
		}
		if f.kind == "boolean" && (*f.fallback == "true" || *f.fallback == "false") {
			value = *f.fallback == "true"
		}
		column["colsDefaultValue"] = value
	}
	return column
}

// openAPIType is the field in the OpenAPI document.
func (f *forgeField) openAPIType() object {
	schema := object{}
	switch f.kind {
	case "string", "char":
		schema["type"], schema["maxLength"] = "string", f.size
		if strings.Contains(f.name, "email") {
			schema["format"] = "email"
		}
	case "text", "longtext":
		schema["type"] = "string"
	case "enum":
		schema["type"], schema["enum"] = "string", f.options
	case "integer", "smallinteger":
		schema["type"], schema["format"] = "integer", "int32"
	case "biginteger":
		schema["type"], schema["format"] = "integer", "int64"
	case "decimal":
		schema["type"], schema["format"], schema["example"] = "string", "decimal", "10.50"
	case "float", "double":
		schema["type"] = "number"
	case "boolean":
		schema["type"] = "boolean"
	case "date", "time":
		schema["type"], schema["format"] = "string", f.kind
	case "datetime", "timestamp":
		schema["type"], schema["format"] = "string", "date-time"
	}
	if f.nullable && schema["type"] != nil {
		schema["type"] = []any{schema["type"], "null"}
	}
	return schema
}
