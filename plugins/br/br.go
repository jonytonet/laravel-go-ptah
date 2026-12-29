// Package br adds Brazilian field types to ptah: CEP, CNPJ, CPF, phone, and
// Pix key.
//
//	ptah.New().Plugins(br.New())
//
// A screen uses them in colsTipo, and colsFill says which fields receive what
// the CEP or the CNPJ finds:
//
//	{"colsNomeFisico": "zip", "colsTipo": "br.cep",
//	 "colsFill": {"street": "address", "district": "district", "city": "city", "state": "uf"}}
//
// The CEP gives street, district, city, and state. The CNPJ gives name,
// trade_name, street, number, complement, district, city, state, zip, email,
// and phone.
package br

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/httpclient"

	"github.com/jonytonet/laravel-go-ptah"
)

// Plugin is the plugin. Create it with [New].
type Plugin struct {
	offline        bool
	brasil, viaCEP string
}

// Option changes a [Plugin].
type Option func(p *Plugin)

// Offline sends nothing to another service: the types keep their masks and
// validations, and fill no field.
func Offline() Option { return func(p *Plugin) { p.offline = true } }

// Services sets the addresses of BrasilAPI and ViaCEP, for a copy of your own.
func Services(brasilAPI, viaCEP string) Option {
	return func(p *Plugin) {
		p.brasil, p.viaCEP = strings.TrimRight(brasilAPI, "/"), strings.TrimRight(viaCEP, "/")
	}
}

// New returns the plugin.
func New(options ...Option) *Plugin {
	p := &Plugin{brasil: "https://brasilapi.com.br", viaCEP: "https://viacep.com.br"}
	for _, change := range options {
		change(p)
	}
	return p
}

// Name is br.
func (*Plugin) Name() string { return "br" }

// Register adds the field types.
func (p *Plugin) Register(r *ptah.Registry) error {
	message := func(en, pt string) string {
		if r.Locale() == "pt_BR" {
			return pt
		}
		return en
	}
	check := func(valid func(text string) bool, why string) func(string) string {
		return func(text string) string {
			if valid(text) {
				return ""
			}
			return why
		}
	}
	invalid := message("The field :label is invalid.", "O campo :label é inválido.")
	cep := ptah.FieldType{
		Mask:  ptah.Mask{Patterns: []string{"00000-000"}, Store: "digits"},
		Valid: check(func(text string) bool { return len(digits(text)) == 8 }, message("The field :label must have 8 digits.", "O campo :label deve ter 8 dígitos.")),
	}
	cnpj := ptah.FieldType{
		Mask:  ptah.Mask{Patterns: []string{"**.***.***/****-00"}, Store: "alnum_upper"},
		Valid: check(isCNPJ, invalid),
	}
	if !p.offline {
		cep.Fill, cnpj.Fill = p.findCEP, p.findCNPJ
	}
	r.FieldType("br.cep", cep)
	r.FieldType("br.cnpj", cnpj)
	r.FieldType("br.cpf", ptah.FieldType{Mask: ptah.Mask{Patterns: []string{"000.000.000-00"}, Store: "digits"}, Valid: check(isCPF, invalid)})
	r.FieldType("br.phone", ptah.FieldType{
		Mask:  ptah.Mask{Patterns: []string{"(00) 0000-0000", "(00) 00000-0000"}, Store: "digits"},
		Valid: check(isPhone, message("The field :label must be a phone with its area code.", "O campo :label deve ser um telefone com DDD.")),
	})
	r.FieldType("br.pix", ptah.FieldType{
		Store:  func(text string) string { _, key := pixKey(text); return key },
		Format: showPix,
		Valid: check(func(text string) bool { kind, _ := pixKey(text); return kind != "" },
			message("The field :label is not a Pix key.", "O campo :label não é uma chave Pix.")),
	})
	return nil
}

// kept is how long the answer of a service stays in the cache.
const kept = 30 * 24 * time.Hour

var errNothing = errors.New("the service has no answer for it")

func (p *Plugin) findCEP(ctx context.Context, text string) (map[string]string, error) {
	cep := digits(text)
	return remembered(ctx, "cep:"+cep, func() (map[string]string, error) {
		// The second service gets part of the time the form waits.
		first, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		type brasil struct {
			Street   string `json:"street"`
			District string `json:"neighborhood"`
			City     string `json:"city"`
			State    string `json:"state"`
		}
		found, err := httpclient.Timeout(1500 * time.Millisecond).EnsureSuccessful().GetJSON[brasil](first, p.brasil+"/api/cep/v2/"+cep)
		if err == nil && found.City != "" {
			return address(found.Street, found.District, found.City, found.State), nil
		}
		type via struct {
			Street   string `json:"logradouro"`
			District string `json:"bairro"`
			City     string `json:"localidade"`
			State    string `json:"uf"`
		}
		other, failure := httpclient.Timeout(1500 * time.Millisecond).EnsureSuccessful().GetJSON[via](ctx, p.viaCEP+"/ws/"+cep+"/json/")
		if failure != nil {
			return nil, errors.Join(err, failure)
		}
		if other.City == "" {
			return nil, errNothing
		}
		return address(other.Street, other.District, other.City, other.State), nil
	})
}

func address(street, district, city, state string) map[string]string {
	return map[string]string{"street": street, "district": district, "city": city, "state": state}
}

func (p *Plugin) findCNPJ(ctx context.Context, text string) (map[string]string, error) {
	cnpj := bareCNPJ(text)
	return remembered(ctx, "cnpj:"+cnpj, func() (map[string]string, error) {
		type company struct {
			Name       string `json:"razao_social"`
			TradeName  string `json:"nome_fantasia"`
			StreetKind string `json:"descricao_tipo_de_logradouro"`
			Street     string `json:"logradouro"`
			Number     string `json:"numero"`
			Complement string `json:"complemento"`
			District   string `json:"bairro"`
			City       string `json:"municipio"`
			State      string `json:"uf"`
			Zip        any    `json:"cep"`
			Email      string `json:"email"`
			Phone      string `json:"ddd_telefone_1"`
		}
		found, err := httpclient.EnsureSuccessful().GetJSON[company](ctx, p.brasil+"/api/cnpj/v1/"+url.PathEscape(cnpj))
		if err != nil {
			return nil, err
		}
		if found.Name == "" {
			return nil, errNothing
		}
		out := address(strings.TrimSpace(found.StreetKind+" "+found.Street), found.District, found.City, found.State)
		out["name"], out["trade_name"], out["number"], out["complement"] = found.Name, found.TradeName, found.Number, found.Complement
		out["zip"], out["email"], out["phone"] = zipText(found.Zip), strings.ToLower(found.Email), digits(found.Phone)
		return out, nil
	})
}

// remembered keeps an answer. A failure is asked again the next time.
func remembered(ctx context.Context, key string, find func() (map[string]string, error)) (map[string]string, error) {
	key = "ptah:br:" + key
	if known, found, err := cache.Get[map[string]string](ctx, key); err == nil && found {
		return known, nil
	}
	found, err := find()
	if err != nil {
		return nil, err
	}
	// Without a cache the answer still serves.
	_ = cache.Put(ctx, key, found, kept)
	return found, nil
}
