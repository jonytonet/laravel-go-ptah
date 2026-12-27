package ptah

import (
	"net/http"

	"go.laravel.com/web"
)

// Action is what a person does in a screen.
type Action string

const (
	Read   Action = "read"
	Create Action = "create"
	Update Action = "update"
	Delete Action = "delete"
)

// Gate decides who may do what. The routes already require a login; without a
// gate, a person who logged in may do everything a screen allows.
type Gate interface {
	Allows(r *web.Request, screen string, action Action) (bool, error)
}

// AbilityGate is a [Gate] that also answers the abilities a config names, in
// permissions.create, actionPermission, or the permission of a bulk action. An
// ability nobody answers is denied.
type AbilityGate interface {
	AllowsAbility(r *web.Request, screen, ability string) (bool, error)
}

func (p *Ptah) gateOf(s *Screen) Gate {
	if s.gate != nil {
		return s.gate
	}
	return p.gate
}

func (p *Ptah) can(r *web.Request, s *Screen, action Action) (bool, error) {
	if gate := p.gateOf(s); gate != nil {
		return gate.Allows(r, s.key, action)
	}
	return true, nil
}

func (p *Ptah) canAbility(r *web.Request, s *Screen, ability string) (bool, error) {
	if gate, ok := p.gateOf(s).(AbilityGate); ok {
		return gate.AllowsAbility(r, s.key, ability)
	}
	return false, nil
}

func (p *Ptah) authorize(r *web.Request, s *Screen, action Action) error {
	allowed, err := p.can(r, s, action)
	if err == nil && !allowed {
		err = web.Errorf(http.StatusForbidden, "%s", p.t("crud_permission_denied"))
	}
	return err
}
