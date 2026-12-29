package br

import "testing"

func TestDocuments(t *testing.T) {
	for _, x := range []struct {
		valid func(string) bool
		text  string
		want  bool
	}{
		{isCPF, "529.982.247-25", true}, {isCPF, "52998224725", true}, {isCPF, "52998224724", false}, {isCPF, "11111111111", false}, {isCPF, "a52998224725", false},
		{isCNPJ, "11.222.333/0001-81", true}, {isCNPJ, "12.abc.345/01DE-35", true}, {isCNPJ, "12ABC34501DE34", false}, {isCNPJ, "00000000000000", false},
		{isPhone, "(41) 99999-1234", true}, {isPhone, "(41) 3333-1234", true}, {isPhone, "(20) 99999-1234", false}, {isPhone, "(41) 89999-1234", false}, {isPhone, "9999-1234", false}, {isPhone, "tel 4133331234", false},
	} {
		if got := x.valid(x.text); got != x.want {
			t.Errorf("%s: %v", x.text, got)
		}
	}
}

func TestPixKeys(t *testing.T) {
	for _, x := range [][3]string{
		{"529.982.247-25", "cpf", "52998224725"},
		{"12.abc.345/01de-35", "cnpj", "12ABC34501DE35"},
		{" Ana@Example.com ", "email", "ana@example.com"},
		{"(41) 99999-1234", "phone", "+5541999991234"},
		{"+55 41 99999-1234", "phone", "+5541999991234"},
		{"+55 55 99999-1234", "phone", "+5555999991234"},
		{"123E4567-E89B-12D3-A456-426614174000", "random", "123e4567-e89b-12d3-a456-426614174000"},
		{"ana", "", "ana"}, {"a@b", "", "a@b"}, {"+1 41 99999-1234", "", "+1 41 99999-1234"},
	} {
		if kind, key := pixKey(x[0]); kind != x[1] || key != x[2] {
			t.Errorf("%s: %s %s", x[0], kind, key)
		}
	}
	for stored, want := range map[string]string{
		"52998224725": "529.982.247-25 (CPF)", "12ABC34501DE35": "12.ABC.345/01DE-35 (CNPJ)", "+5541999991234": "(41) 99999-1234", "ana@example.com": "ana@example.com",
	} {
		if got := showPix(stored); got != want {
			t.Errorf("%s: %s", stored, got)
		}
	}
}

func TestZipText(t *testing.T) {
	for want, v := range map[string]any{"01001000": 1001000.0, "80010000": "80010-000", "": nil} {
		if got := zipText(v); got != want {
			t.Errorf("%v: %q", v, got)
		}
	}
}
