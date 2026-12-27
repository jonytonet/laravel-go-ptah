package ptah

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/date"
	"go.laravel.com/str"
)

// The language of colsOnChange: the part of symfony/expression-language that
// ptah PHP uses, with the arithmetic and the comparisons of PHP 8. A formula
// reads data, the values of the form, and value, the one that changed:
//
//	merge(data, {'total': data['qty'] * data['price']})
//
// It can only compute: there are no objects, and no functions but the ones in
// callFunction.

// phpArray is an array of PHP: an ordered map with int64 and string keys.
type phpArray struct {
	keys   []any
	values map[any]any
}

func (a *phpArray) set(key, value any) {
	if a.values == nil {
		a.values = map[any]any{}
	}
	if _, known := a.values[key]; !known {
		a.keys = append(a.keys, key)
	}
	a.values[key] = value
}

func (a *phpArray) push(value any) {
	next := int64(0)
	for _, key := range a.keys {
		if i, ok := key.(int64); ok {
			next = max(next, i+1)
		}
	}
	a.set(next, value)
}

// arrayKey turns "12" into 12, as PHP does.
func arrayKey(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case bool:
		return boolInt(x), nil
	case int64:
		return x, nil
	case float64:
		return int64(x), nil
	case string:
		if i, err := strconv.ParseInt(x, 10, 64); err == nil && strconv.FormatInt(i, 10) == x {
			return i, nil
		}
		return x, nil
	}
	return nil, errors.New("illegal offset type")
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func toPHP(v any) any {
	switch x := v.(type) {
	case []any:
		a := &phpArray{}
		for _, item := range x {
			a.push(toPHP(item))
		}
		return a
	case map[string]any:
		a := &phpArray{}
		for _, name := range storedKeys(x) {
			key, _ := arrayKey(name)
			a.set(key, toPHP(x[name]))
		}
		return a
	}
	return v
}

// fromPHP writes an array with the keys 0 to n as a list, as json_encode does.
func fromPHP(v any) any {
	a, ok := v.(*phpArray)
	if !ok {
		return v
	}
	list, object := []any{}, map[string]any{}
	for i, key := range a.keys {
		value := fromPHP(a.values[key])
		if key == int64(i) {
			list = append(list, value)
		}
		object[fmt.Sprint(key)] = value
	}
	if len(list) == len(a.keys) {
		return list
	}
	return object
}

func phpTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != "" && x != "0"
	case *phpArray:
		return len(x.keys) > 0
	}
	return false
}

func phpText(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case bool:
		if x {
			return "1", nil
		}
		return "", nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return phpFloatText(x), nil
	case string:
		return x, nil
	}
	return "", errors.New("array to string conversion")
}

// phpFloatText is (string) of a float: 21, 0.1, 1.0E+20.
func phpFloatText(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NAN"
	case math.IsInf(f, 1):
		return "INF"
	case math.IsInf(f, -1):
		return "-INF"
	case f == math.Trunc(f) && math.Abs(f) < 1e15:
		return strconv.FormatInt(int64(f), 10)
	case math.Abs(f) >= 1e15 || math.Abs(f) < 1e-4:
		mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'E', -1, 64), "E")
		if !strings.Contains(mantissa, ".") {
			mantissa += ".0"
		}
		return mantissa + "E" + exponent[:1] + strings.TrimLeft(exponent[1:], "0")
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// identical is ===.
func identical(a, b any) bool {
	x, ok := a.(*phpArray)
	y, both := b.(*phpArray)
	if !ok || !both {
		return !ok && !both && a == b
	}
	if !slices.Equal(x.keys, y.keys) {
		return false
	}
	return !slices.ContainsFunc(x.keys, func(key any) bool { return !identical(x.values[key], y.values[key]) })
}

// numberOf is a numeric text as int64 or float64.
func numberOf(text string) (any, bool) {
	if !isNumericText(text) {
		return nil, false
	}
	text = strings.Trim(text, phpSpace)
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		return i, true
	}
	f, err := strconv.ParseFloat(text, 64)
	return f, err == nil || errors.Is(err, strconv.ErrRange)
}

// operandNumber is an operand of arithmetic: null is 0, and a text that is not
// a number is an error.
func operandNumber(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return int64(0), nil
	case bool:
		return boolInt(x), nil
	case int64, float64:
		return x, nil
	case string:
		if n, ok := numberOf(x); ok {
			return n, nil
		}
		return nil, fmt.Errorf("%q is not a number", x)
	}
	return nil, errors.New("an array is not a number")
}

func asFloat(n any) float64 {
	if i, ok := n.(int64); ok {
		return float64(i)
	}
	return n.(float64)
}

func asInt(n any) int64 {
	if f, ok := n.(float64); ok {
		return int64(f)
	}
	return n.(int64)
}

func arithmetic(op string, a, b any) (any, error) {
	if x, ok := a.(*phpArray); ok && op == "+" {
		if y, ok := b.(*phpArray); ok {
			union := &phpArray{}
			for _, from := range []*phpArray{y, x} {
				for _, key := range from.keys {
					union.set(key, from.values[key])
				}
			}
			return union, nil
		}
	}
	x, err := operandNumber(a)
	if err != nil {
		return nil, err
	}
	y, err := operandNumber(b)
	if err != nil {
		return nil, err
	}
	i, whole := x.(int64)
	j, bothWhole := y.(int64)
	whole = whole && bothWhole
	f, g := asFloat(x), asFloat(y)

	// An integer that overflows becomes a float.
	switch op {
	case "+":
		if sum := i + j; whole && (sum > i) == (j > 0) {
			return sum, nil
		}
		return f + g, nil
	case "-":
		if difference := i - j; whole && (difference < i) == (j > 0) {
			return difference, nil
		}
		return f - g, nil
	case "*":
		if product, ok := multiply(i, j); whole && ok {
			return product, nil
		}
		return f * g, nil
	case "/":
		if g == 0 {
			return nil, errors.New("division by zero")
		}
		if whole && j != -1 && i%j == 0 {
			return i / j, nil
		}
		if whole && j == -1 && i != math.MinInt64 {
			return -i, nil
		}
		return f / g, nil
	case "%":
		divisor := asInt(y)
		if divisor == 0 {
			return nil, errors.New("modulo by zero")
		}
		if divisor == -1 {
			return int64(0), nil
		}
		return asInt(x) % divisor, nil
	case "**":
		if whole && j >= 0 {
			power, ok := int64(1), true
			for n := int64(0); n < j && ok; n++ {
				if power, ok = multiply(power, i); i == 0 || i == 1 {
					break
				}
			}
			if ok {
				return power, nil
			}
		}
		return math.Pow(f, g), nil
	}
	return bitwise(op, asInt(x), asInt(y))
}

func multiply(a, b int64) (int64, bool) {
	high, low := bits.Mul64(uint64(max(a, -a)), uint64(max(b, -b)))
	product := a * b
	return product, a != math.MinInt64 && b != math.MinInt64 && high == 0 && low <= math.MaxInt64
}

func bitwise(op string, x, y int64) (any, error) {
	switch op {
	case "|":
		return x | y, nil
	case "^":
		return x ^ y, nil
	case "&":
		return x & y, nil
	}
	if y < 0 {
		return nil, errors.New("bit shift by a negative number")
	}
	if op == "<<" {
		return x << y, nil
	}
	return x >> y, nil
}

// looseCompare is <=> of PHP 8; false when the values cannot be compared.
func looseCompare(a, b any) (int, bool) {
	x, aList := a.(*phpArray)
	y, bList := b.(*phpArray)
	_, aBool := a.(bool)
	_, bBool := b.(bool)
	s, aText := a.(string)
	t, bText := b.(string)
	switch {
	case a == nil && bText:
		return cmp.Compare("", t), true
	case b == nil && aText:
		return cmp.Compare(s, ""), true
	case aBool, bBool, a == nil, b == nil:
		return cmp.Compare(boolInt(phpTruthy(a)), boolInt(phpTruthy(b))), true
	case aList && bList:
		if len(x.keys) != len(y.keys) {
			return cmp.Compare(len(x.keys), len(y.keys)), true
		}
		for _, key := range x.keys {
			other, ok := y.values[key]
			if !ok {
				return 0, false
			}
			if order, ok := looseCompare(x.values[key], other); order != 0 || !ok {
				return order, ok
			}
		}
		return 0, true
	case aList:
		return 1, true
	case bList:
		return -1, true
	}
	if aText {
		if n, ok := numberOf(s); ok {
			a = n
		}
	}
	if bText {
		if n, ok := numberOf(t); ok {
			b = n
		}
	}
	_, aText = a.(string)
	_, bText = b.(string)
	if aText || bText {
		// As written: "1.0" and "x" compare as texts.
		left, right := s, t
		if left == "" {
			left, _ = phpText(a)
		}
		if right == "" {
			right, _ = phpText(b)
		}
		return cmp.Compare(left, right), true
	}
	if i, ok := a.(int64); ok {
		if j, ok := b.(int64); ok {
			return cmp.Compare(i, j), true
		}
	}
	f, g := asFloat(a), asFloat(b)
	return cmp.Compare(f, g), !math.IsNaN(f) && !math.IsNaN(g)
}

// The lexer.

type tokenKind int

const (
	endToken tokenKind = iota
	constToken
	nameToken
	operatorToken
	punctuationToken
)

type token struct {
	kind  tokenKind
	text  string
	value any
}

var (
	numberToken     = regexp.MustCompile(`^(?:\d+(?:_\d+)*(?:\.(?:\d+(?:_\d+)*)?)?|\.\d+(?:_\d+)*)(?:[eE][+-]?\d+(?:_\d+)*)?`)
	identifierToken = regexp.MustCompile(`^[a-zA-Z_\x{7f}-\x{10ffff}][a-zA-Z0-9_\x{7f}-\x{10ffff}]*`)
	wordOperators   = []string{"starts with", "ends with", "contains", "matches", "not in", "not", "xor", "and", "or"}
	symbolOperators = []string{"===", "!==", "||", "&&", "==", "!=", ">=", "<=", "..", "**", "<<", ">>", "!", "|", "^", "&", "<", ">", "+", "-", "~", "*"}
	closing         = map[string]string{"(": ")", "[": "]", "{": "}"}
)

func lexFormula(source string) ([]token, error) {
	text := strings.Map(func(c rune) rune {
		if strings.ContainsRune("\r\n\t\v\f", c) {
			return ' '
		}
		return c
	}, source)
	var out []token
	var open []string
	add := func(kind tokenKind, text string, value any) { out = append(out, token{kind, text, value}) }
	// A word is an operator only between spaces or parentheses.
	isWord := func(i int, word string) bool {
		end := i + len(word)
		return strings.HasPrefix(text[i:], word) && (i == 0 || text[i-1] == ' ' || text[i-1] == '(') && end < len(text) && (text[end] == ' ' || text[end] == '(')
	}
	for i := 0; i < len(text); {
		rest := text[i:]
		c := rest[:1]
		if c == " " {
			i++
			continue
		}
		if number := numberToken.FindString(rest); number != "" {
			// 1..3 is a range, not 1. and .3.
			if at := strings.Index(rest, ".."); at > 0 && at < len(number) {
				number = number[:at]
			}
			i += len(number)
			clean := strings.ReplaceAll(number, "_", "")
			if n, err := strconv.ParseInt(clean, 10, 64); err == nil {
				add(constToken, number, n)
			} else {
				f, _ := strconv.ParseFloat(clean, 64)
				add(constToken, number, f)
			}
			continue
		}
		if closing[c] != "" {
			open = append(open, c)
			add(punctuationToken, c, nil)
			i++
			continue
		}
		if strings.Contains(")]}", c) {
			if len(open) == 0 || closing[open[len(open)-1]] != c {
				return nil, fmt.Errorf("unexpected %q", c)
			}
			open = open[:len(open)-1]
			add(punctuationToken, c, nil)
			i++
			continue
		}
		if c == `"` || c == "'" {
			j := 1
			for j < len(rest) && rest[j:j+1] != c {
				if rest[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(rest) {
				return nil, fmt.Errorf("unclosed %s", c)
			}
			add(constToken, "", unescapeC(rest[1:j]))
			i += j + 1
			continue
		}
		if strings.HasPrefix(rest, "/*") {
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				return nil, errors.New("unclosed comment")
			}
			i += end + 4
			continue
		}
		if k := slices.IndexFunc(wordOperators, func(word string) bool { return isWord(i, word) }); k >= 0 {
			add(operatorToken, wordOperators[k], nil)
			i += len(wordOperators[k])
			continue
		}
		if k := slices.IndexFunc(symbolOperators, func(op string) bool { return strings.HasPrefix(rest, op) }); k >= 0 {
			add(operatorToken, symbolOperators[k], nil)
			i += len(symbolOperators[k])
			continue
		}
		if isWord(i, "in") {
			add(operatorToken, "in", nil)
			i += 2
			continue
		}
		if c == "/" || c == "%" {
			add(operatorToken, c, nil)
			i++
			continue
		}
		if strings.HasPrefix(rest, "?.") || strings.HasPrefix(rest, "??") {
			add(punctuationToken, rest[:2], nil)
			i += 2
			continue
		}
		if strings.Contains(".,?:", c) {
			add(punctuationToken, c, nil)
			i++
			continue
		}
		name := identifierToken.FindString(rest)
		if name == "" {
			return nil, fmt.Errorf("unexpected character %q", c)
		}
		add(nameToken, name, nil)
		i += len(name)
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("unclosed %q", open[len(open)-1])
	}
	return append(out, token{}), nil
}

// unescapeC is stripcslashes.
func unescapeC(raw string) string {
	var out []byte
	digits := func(i, limit, base int) (value uint64, n int) {
		for n < limit && i+n < len(raw) {
			v, err := strconv.ParseUint(raw[i:i+n+1], base, 16)
			if err != nil {
				break
			}
			value, n = v, n+1
		}
		return value, n
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			out = append(out, raw[i])
			continue
		}
		if i++; i == len(raw) {
			break
		}
		if at := strings.IndexByte("ntravbf", raw[i]); at >= 0 {
			out = append(out, "\n\t\r\a\v\b\f"[at])
		} else if value, n := digits(i+1, 2, 16); raw[i] == 'x' && n > 0 {
			out = append(out, byte(value))
			i += n
		} else if value, n := digits(i, 3, 8); n > 0 {
			out = append(out, byte(value))
			i += n - 1
		} else {
			out = append(out, raw[i])
		}
	}
	return string(out)
}

// The parser, with the precedences of Symfony. A node computes its value; soft
// is true on the left of ??, where a missing key is null.

type node func(env *formula, soft bool) (any, error)

type formula struct {
	ctx         context.Context
	data, value any
}

type formulaParser struct {
	tokens []token
	at     int
}

func (p *formulaParser) current() token { return p.tokens[p.at] }

func (p *formulaParser) next() token {
	t := p.tokens[p.at]
	if p.at < len(p.tokens)-1 {
		p.at++
	}
	return t
}

func (p *formulaParser) is(text string) bool {
	return p.current().kind == punctuationToken && p.current().text == text
}

func (p *formulaParser) accept(text string) bool {
	if p.is(text) {
		p.next()
		return true
	}
	return false
}

func (p *formulaParser) expect(text string) error {
	if !p.accept(text) {
		return fmt.Errorf("expected %q, got %q", text, p.current().text)
	}
	return nil
}

func binaryPrecedence(op string) int {
	switch op {
	case "or", "||":
		return 10
	case "xor":
		return 12
	case "and", "&&":
		return 15
	case "|":
		return 16
	case "^":
		return 17
	case "&":
		return 18
	case "==", "===", "!=", "!==", "<", ">", ">=", "<=", "not in", "in", "contains", "starts with", "ends with", "matches":
		return 20
	case "..", "<<", ">>":
		return 25
	case "+", "-":
		return 30
	case "~":
		return 40
	case "*", "/", "%":
		return 60
	case "**":
		return 200
	}
	return -1
}

func constant(v any) node { return func(*formula, bool) (any, error) { return v, nil } }

func (p *formulaParser) expression(precedence int) (node, error) {
	left, err := p.primary()
	if err != nil {
		return nil, err
	}
	for p.current().kind == operatorToken {
		op := p.current().text
		own := binaryPrecedence(op)
		if own < 0 || own < precedence {
			break
		}
		p.next()
		if op != "**" {
			own++ // Only ** groups to the right.
		}
		right, err := p.expression(own)
		if err != nil {
			return nil, err
		}
		left = binary(op, left, right)
	}
	if precedence == 0 {
		return p.conditional(left)
	}
	return left, nil
}

func (p *formulaParser) conditional(test node) (node, error) {
	for p.accept("??") {
		left := test
		right, err := p.expression(0)
		if err != nil {
			return nil, err
		}
		test = func(env *formula, _ bool) (any, error) {
			if v, err := left(env, true); v != nil || err != nil {
				return v, err
			}
			return right(env, false)
		}
	}
	for p.accept("?") {
		condition, yes, no := test, test, constant(nil)
		var err error
		if !p.is(":") {
			if yes, err = p.expression(0); err != nil {
				return nil, err
			}
		}
		if p.accept(":") {
			if no, err = p.expression(0); err != nil {
				return nil, err
			}
		}
		test = func(env *formula, _ bool) (any, error) {
			v, err := condition(env, false)
			if err != nil {
				return nil, err
			}
			if phpTruthy(v) {
				return yes(env, false)
			}
			return no(env, false)
		}
	}
	return test, nil
}

func (p *formulaParser) primary() (node, error) {
	t := p.next()
	switch {
	case t.kind == operatorToken && slices.Contains([]string{"not", "!", "-", "+", "~"}, t.text):
		precedence := 500
		if t.text == "not" || t.text == "!" {
			precedence = 50
		}
		inner, err := p.expression(precedence)
		if err != nil {
			return nil, err
		}
		return p.postfix(unary(t.text, inner))
	case t.kind == constToken:
		return constant(t.value), nil
	case t.kind == punctuationToken && t.text == "(":
		inner, err := p.expression(0)
		if err != nil {
			return nil, err
		}
		if err := p.expect(")"); err != nil {
			return nil, err
		}
		return p.postfix(inner)
	case t.kind == punctuationToken && (t.text == "[" || t.text == "{"):
		list, err := p.array(closing[t.text])
		if err != nil {
			return nil, err
		}
		return p.postfix(list)
	case t.kind != nameToken:
		return nil, fmt.Errorf("unexpected %q", t.text)
	}

	switch t.text {
	case "true", "TRUE":
		return constant(true), nil
	case "false", "FALSE":
		return constant(false), nil
	case "null", "NULL":
		return constant(nil), nil
	}
	if p.is("(") {
		if !slices.Contains([]string{"merge", "now", "upper", "lower", "slug", "uuid"}, t.text) {
			return nil, fmt.Errorf("the function %q does not exist", t.text)
		}
		args, err := p.arguments()
		if err != nil {
			return nil, err
		}
		return p.postfix(func(env *formula, _ bool) (any, error) {
			values := make([]any, len(args))
			for i, arg := range args {
				var err error
				if values[i], err = arg(env, false); err != nil {
					return nil, err
				}
			}
			return callFunction(env.ctx, t.text, values)
		})
	}
	switch {
	case t.text == "data":
		return p.postfix(func(env *formula, _ bool) (any, error) { return env.data, nil })
	case t.text == "value":
		return p.postfix(func(env *formula, _ bool) (any, error) { return env.value, nil })
	case p.is("??"):
		return constant(nil), nil
	}
	return nil, fmt.Errorf("the variable %q does not exist", t.text)
}

// array parses [1, 2] and {'a': 1, b: 2, (1 + 1): 3}, after its first bracket.
func (p *formulaParser) array(end string) (node, error) {
	var keys, values []node
	for !p.is(end) {
		if len(values) > 0 {
			if err := p.expect(","); err != nil {
				return nil, err
			}
			if p.is(end) {
				break
			}
		}
		var key node
		if end == "}" {
			switch t := p.current(); {
			case t.kind == nameToken:
				key = constant(t.text)
				p.next()
			case t.kind == constToken:
				key = constant(t.value)
				p.next()
			case p.is("("):
				var err error
				if key, err = p.expression(0); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("%q is not a key", t.text)
			}
			if err := p.expect(":"); err != nil {
				return nil, err
			}
		}
		value, err := p.expression(0)
		if err != nil {
			return nil, err
		}
		keys, values = append(keys, key), append(values, value)
	}
	p.next()
	return func(env *formula, _ bool) (any, error) {
		out := &phpArray{}
		for i, value := range values {
			v, err := value(env, false)
			if err != nil {
				return nil, err
			}
			if keys[i] == nil {
				out.push(v)
				continue
			}
			key, err := keys[i](env, false)
			if err == nil {
				key, err = arrayKey(key)
			}
			if err != nil {
				return nil, err
			}
			out.set(key, v)
		}
		return out, nil
	}, nil
}

func (p *formulaParser) arguments() ([]node, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var args []node
	for !p.is(")") {
		if len(args) > 0 {
			if err := p.expect(","); err != nil {
				return nil, err
			}
		}
		arg, err := p.expression(0)
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
	}
	p.next()
	return args, nil
}

// postfix parses a['key'], a.b, and a?.b.
func (p *formulaParser) postfix(target node) (node, error) {
	for {
		inner := target
		switch {
		case p.is("."), p.is("?."):
			safe := p.next().text == "?."
			if name := p.next(); name.kind != nameToken && name.kind != operatorToken {
				return nil, errors.New("expected a name")
			}
			if p.is("(") {
				if _, err := p.arguments(); err != nil {
					return nil, err
				}
			}
			target = func(env *formula, soft bool) (any, error) {
				v, err := inner(env, soft)
				if err == nil && (v != nil || !safe && !soft) {
					err = errors.New("the data has no objects")
				}
				return nil, err
			}
		case p.accept("["):
			key, err := p.expression(0)
			if err != nil {
				return nil, err
			}
			if err := p.expect("]"); err != nil {
				return nil, err
			}
			target = item(inner, key)
		default:
			return target, nil
		}
	}
}

func item(target, key node) node {
	return func(env *formula, soft bool) (any, error) {
		v, err := target(env, soft)
		if err != nil {
			return nil, err
		}
		k, err := key(env, false)
		if err != nil {
			return nil, err
		}
		list, ok := v.(*phpArray)
		if !ok {
			if v == nil && soft {
				return nil, nil
			}
			return nil, errors.New("only an array has items")
		}
		if k, err = arrayKey(k); err != nil {
			return nil, err
		}
		found, ok := list.values[k]
		if !ok && !soft {
			return nil, fmt.Errorf("undefined key %q", fmt.Sprint(k))
		}
		return found, nil
	}
}

func unary(op string, inner node) node {
	return func(env *formula, _ bool) (any, error) {
		v, err := inner(env, false)
		if err != nil {
			return nil, err
		}
		switch op {
		case "not", "!":
			return !phpTruthy(v), nil
		case "-":
			return arithmetic("*", v, int64(-1))
		}
		n, err := operandNumber(v)
		if err == nil && op == "~" {
			return ^asInt(n), nil
		}
		return n, err
	}
}

func binary(op string, left, right node) node {
	return func(env *formula, _ bool) (any, error) {
		a, err := left(env, false)
		if err != nil {
			return nil, err
		}
		switch op {
		case "or", "||":
			if phpTruthy(a) {
				return true, nil
			}
		case "and", "&&":
			if !phpTruthy(a) {
				return false, nil
			}
		}
		b, err := right(env, false)
		if err != nil {
			return nil, err
		}
		return applyOperator(op, a, b)
	}
}

func applyOperator(op string, a, b any) (any, error) {
	order, comparable := 0, false
	switch op {
	case "==", "!=", "<", ">", "<=", ">=":
		order, comparable = looseCompare(a, b)
	}
	switch op {
	case "or", "||", "and", "&&":
		return phpTruthy(b), nil
	case "xor":
		return phpTruthy(a) != phpTruthy(b), nil
	case "in", "not in":
		list, ok := b.(*phpArray)
		if !ok {
			return nil, errors.New("in needs an array")
		}
		found := slices.ContainsFunc(list.keys, func(key any) bool { return identical(list.values[key], a) })
		return found == (op == "in"), nil
	case "==":
		return comparable && order == 0, nil
	case "!=":
		return !comparable || order != 0, nil
	case "<":
		return comparable && order < 0, nil
	case ">":
		return comparable && order > 0, nil
	case "<=":
		return comparable && order <= 0, nil
	case ">=":
		return comparable && order >= 0, nil
	case "===":
		return identical(a, b), nil
	case "!==":
		return !identical(a, b), nil
	case "~", "contains", "starts with", "ends with", "matches":
		text, err := phpText(a)
		if err != nil {
			return nil, err
		}
		other, err := phpText(b)
		if err != nil {
			return nil, err
		}
		switch op {
		case "~":
			return text + other, nil
		case "contains":
			return strings.Contains(text, other), nil
		case "starts with":
			return strings.HasPrefix(text, other), nil
		case "ends with":
			return strings.HasSuffix(text, other), nil
		}
		pattern, err := phpPattern(other)
		if err != nil {
			return nil, err
		}
		return boolInt(pattern.MatchString(text)), nil
	case "..":
		from, err := operandNumber(a)
		if err != nil {
			return nil, err
		}
		to, err := operandNumber(b)
		if err != nil {
			return nil, err
		}
		first, last := asInt(from), asInt(to)
		if math.Abs(float64(last)-float64(first)) > 100_000 {
			return nil, errors.New("the range is too long")
		}
		step := int64(1)
		if last < first {
			step = -1
		}
		out := &phpArray{}
		for n := first; ; n += step {
			out.set(int64(len(out.keys)), n)
			if n == last {
				return out, nil
			}
		}
	}
	return arithmetic(op, a, b)
}

// phpPattern compiles a pattern with its delimiters: /^\d+$/i.
func phpPattern(pattern string) (*regexp.Regexp, error) {
	invalid := fmt.Errorf("%q is not a pattern", pattern)
	if pattern == "" || isAlnum(rune(pattern[0])) || strings.ContainsAny(pattern[:1], "\\ \t\n") {
		return nil, invalid
	}
	end := pattern[:1]
	if other := map[string]string{"(": ")", "[": "]", "{": "}", "<": ">"}[end]; other != "" {
		end = other
	}
	at := strings.LastIndex(pattern, end)
	if at < 1 {
		return nil, invalid
	}
	return compilePattern(pattern[1:at], pattern[at+1:])
}

// compilePattern leaves out x, which Go does not have.
func compilePattern(body, flags string) (*regexp.Regexp, error) {
	if flags = keep(flags, func(c rune) bool { return strings.ContainsRune("ims", c) }); flags != "" {
		body = "(?" + flags + ")" + body
	}
	return regexp.Compile(body)
}

func callFunction(ctx context.Context, name string, args []any) (any, error) {
	switch name {
	case "merge":
		out := &phpArray{}
		for _, arg := range args {
			list, ok := arg.(*phpArray)
			if !ok {
				if arg != nil {
					out.push(arg)
				}
				continue
			}
			for _, key := range list.keys {
				if _, index := key.(int64); index {
					out.push(list.values[key])
				} else {
					out.set(key, list.values[key])
				}
			}
		}
		return out, nil
	case "now":
		return date.Now(ctx).UTC().Format("2006-01-02 15:04:05"), nil
	case "uuid":
		return str.UUID(), nil
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%s needs an argument", name)
	}
	text, err := phpText(args[0])
	switch name {
	case "upper":
		text = strings.ToUpper(text)
	case "lower":
		text = strings.ToLower(text)
	case "slug":
		text = str.Slug(strings.ReplaceAll(str.ASCII(text), "@", "-at-"))
	}
	return text, err
}

func evaluate(ctx context.Context, source string, data, value any) (any, error) {
	tokens, err := lexFormula(source)
	if err != nil {
		return nil, err
	}
	p := &formulaParser{tokens: tokens}
	root, err := p.expression(0)
	if err != nil {
		return nil, err
	}
	if t := p.current(); t.kind != endToken {
		return nil, fmt.Errorf("unexpected %q", t.text)
	}
	return root(&formula{ctx, data, value}, false)
}
