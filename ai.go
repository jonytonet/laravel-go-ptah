package ptah

import (
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// AIConfig are the settings of the assistant.
type AIConfig struct {
	// Enabled turns the assistant on. PTAH_MODULE_AI_AGENT sets it.
	Enabled bool
}

func aiFrom(env *config.Env) AIConfig {
	return AIConfig{Enabled: env.Bool("PTAH_MODULE_AI_AGENT", false)}
}

func (p *Ptah) canManageAI(r *web.Request) (bool, error) { return p.canManageStructure(r) }
