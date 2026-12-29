package ptah

import (
	"context"
	"testing"
)

func TestFormulas(t *testing.T) {
	const data = `{"qty": "3", "price": "10.50", "total": null, "name": "abc", "empty": ""}`
	for source, want := range map[string]string{
		`merge(data, {'total': data['qty'] * data['price']})['total']`: `31.5`,
		`data['qty'] * 2`:                  `6`,
		`data['total'] * 2`:                `0`,
		`7 / 2`:                            `3.5`,
		`8 / 2`:                            `4`,
		`2 ** 3 ** 2`:                      `512`,
		`1 + 2 * 3`:                        `7`,
		`-2 ** 2`:                          `4`,
		`'a' ~ 1 ~ 2.50`:                   `"a12.5"`,
		`data['qty'] > 2 ? 'much' : 'few'`: `"much"`,
		`data['none'] ?? 'x'`:              `"x"`,
		`other ?? 1`:                       `1`,
		`data['none']?.x ?? 'y'`:           `"y"`,
		`data['qty'] ?: 0`:                 `"3"`,
		`'3' in ['3', 4]`:                  `true`,
		`3 in ['3']`:                       `false`,
		`3 not in ['3']`:                   `true`,
		`'10' == '1e1'`:                    `true`,
		`'abc' == 0`:                       `false`,
		`null == false`:                    `true`,
		`1 === 1.0`:                        `false`,
		`'abc' starts with 'a' and not ('abc' ends with 'x')`: `true`,
		`'ABC-12' matches '/^[A-Z]+-\\d+$/'`:                  `1`,
		`1..3`:                                                `[1,2,3]`,
		`upper('ação') ~ lower('X')`:                          `"AÇÃOx"`,
		`slug('Olá Mundo @ Ptah_2026!')`:                      `"ola-mundo-at-ptah-2026"`,
		`{'a': 1, b: 2, (1 + 1): 3}`:                          `{"2":3,"a":1,"b":2}`,
		`merge({'a': 1}, {'a': 9}, null)`:                     `{"a":9}`,
		`9223372036854775807 + 1`:                             `9223372036854776000`,
		`(0 - 9223372036854775807) * 2`:                       `-18446744073709552000`,
		`6 % 4 | 1`:                                           `3`,
		`1 << 4 >> 2`:                                         `4`,
		`"a\x41\n" ~ '\''`:                                    `"aA\n'"`,
		`1_000.5 + .5`:                                        `1001`,
		`value ~ '' ~ 1e20`:                                   `"v1.0E+20"`,
		`/* a comment */ 1 xor 0`:                             `true`,
	} {
		got, err := evaluate(context.Background(), source, toPHP(parsed(t, data)), "v")
		if text := string(encodeJSON(fromPHP(got))); err != nil || text != want {
			t.Errorf("%s: got %s (%v), want %s", source, text, err, want)
		}
	}
	for _, source := range []string{
		`data['empty'] * 2`, `data['name'] + 1`, `data['none']`, `1 / 0`, `1 % 0`, `data.qty`, `data.save()`, `system('ls')`, `record`, `(1 + 2`, `1 +`, `'a' ~ [1]`,
		`'x`, `]`, `1 2`, `{1 2}`, `1 in 2`, `1..999999999`, `'a' matches 'a'`, `$`, ``,
	} {
		if got, err := evaluate(context.Background(), source, toPHP(parsed(t, data)), nil); err == nil {
			t.Errorf("%s: got %v, want an error", source, got)
		}
	}
}

func TestRules(t *testing.T) {
	p := testPtah("en")
	for _, x := range []struct{ rule, good, bad string }{
		{"min:3", "3", "2,5"}, {"max:3", "3", "3.1"}, {"between:1,2.5", "2.5", "3"}, {"minLength:2", "éa", "é"}, {"maxLength:2", "éa", "éab"}, {"digits:3", "123", "12a"},
		{"digitsBetween:2,3", "1-2", "1"}, {`regex:/^\d+$/i`, "12", "a"}, {`regex:^a`, "ab", "b"}, {"in:a, b", "b", "c"}, {"notIn:a,b", "c", "a"},
		{"after:2026-01-01", "02/01/2026", "2026-01-01"}, {"before:2026-01-01", "2025-12-31T10:00", "x"}, {"confirmed:other", "same", "different"},
		{"dateFormat:d/m/Y", "29/02/2024", "29/02/2026"}, {"email", "a@b.co", "a@b"}, {"url", "https://a.b", "a.b"}, {"integer", "-12", "1.5"}, {"numeric", "1.234,5", "abc"},
		{"alpha", "ação", "a1"}, {"alphaNum", "ação1", "a-1"}, {"ncm", "1234.56.78", "1234567"}, {"phone", "(11) 98888-7777", "123"},
		{"cpf", "529.982.247-25", "529.982.247-24"}, {"cnpj", "11.444.777/0001-61", "11.444.777/0001-60"},
		{"cnpj", "12.ABC.345/01DE-35", "12.ABC.345/01DE-36"}, {"cnpj", "12abc34501de35", "12ABC34501DEA5"}, {"cnpj", "11444777000161", "00000000000000"},
		{"nobodyKnows", "x", ""},
	} {
		data := map[string]any{"other": "same"}
		if message := p.ruleError(context.Background(), x.rule, x.good, "F", data); message != "" {
			t.Errorf("%s of %q: %s", x.rule, x.good, message)
		}
		if message := p.ruleError(context.Background(), x.rule, x.bad, "F", data); message == "" && x.bad != "" {
			t.Errorf("%s of %q must fail", x.rule, x.bad)
		}
	}
}

func TestStoredValue(t *testing.T) {
	p := testPtah("pt_BR")
	for _, x := range []struct{ column, value, want string }{
		{`"colsRenderer": "money", "colsRendererCents": true`, `123456`, `123456`},
		{`"colsMask": "money_brl", "colsMaskTransform": "money_to_float"`, `"R$ 2.160,00"`, `2160`},
		{`"colsMask": "money_brl"`, `"-25,50"`, `-25.5`},
		{`"colsMask": "money_brl"`, `""`, `null`},
		{`"colsMask": "money_brl", "colsMaskEmpty": "zero"`, `""`, `""`},
		{`"colsMaskTransform": "digits_only"`, `"529.982.247-25"`, `"52998224725"`},
		{`"colsMask": "digits"`, `"12.3-4"`, `"1234"`},
		{`"colsMask": "uppercase"`, `"ração"`, `"RAÇÃO"`},
		{`"colsMaskTransform": "plate_clean"`, `"abc-1d23"`, `"ABC1D23"`},
		{`"colsMaskTransform": "date_br_to_iso"`, `"01/12/2024"`, `"2024-12-01"`},
		{`"colsMaskTransform": "date_iso_to_br"`, `"2024-12-01"`, `"01/12/2024"`},
		{`"colsMaskTransform": "nope"`, `"x"`, `"x"`},
	} {
		c := testConfig(t, `{"cols": [{"colsNomeFisico": "v", `+x.column+`}]}`).cols[0]
		if got := string(encodeJSON(p.storedValue(c, parsed(t, x.value)))); got != x.want {
			t.Errorf("%s of %s: got %s, want %s", x.column, x.value, got, x.want)
		}
	}
}
