package ptah

import (
	"go.laravel.com/auth"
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
		if allowed, err := gate.Allows(r, s.key, action); !allowed || err != nil {
			return false, err
		}
	}
	return p.screenAllows(r, s, action)
}

// canAbility answers an ability such as orders.approve:update from the roles,
// when the permissions module is on, and any other from the gate.
func (p *Ptah) canAbility(r *web.Request, s *Screen, ability string) (bool, error) {
	if p.cfg.Permissions {
		if key, action, ok := aclAbility(ability); ok {
			if _, known := userKey(auth.ID(r)); !known {
				return false, nil
			}
			return p.canDo(r, key, action)
		}
	}
	return p.askGate(r, s, ability)
}

func (p *Ptah) authorize(r *web.Request, s *Screen, action Action) error {
	allowed, err := p.can(r, s, action)
	if err == nil && !allowed {
		err = p.forbidden()
	}
	return err
}
