package tui

import (
	"context"

	"github.com/charmbracelet/huh"

	"github.com/hermes/bizagent/cli/internal/onboard"
	"github.com/hermes/bizagent/cli/internal/providers"
)

// RunInitWizard executes the universal BYOK onboarding wizard (models.dev registry, live /models
// discovery with Bubble Tea spinner, OS keyring persistence, and daemon credential push).
func RunInitWizard(ctx context.Context, opts onboard.Options) (*onboard.Result, error) {
	return onboard.RunInteractive(ctx, opts)
}

// BuildInitProviderSelectForm constructs the searchable Huh? provider selector populated from models.dev.
func BuildInitProviderSelectForm(state *onboard.FormState, list ...providers.ProviderMeta) *huh.Form {
	return onboard.BuildProviderSelectForm(state, list...)
}

// BuildInitModelSelectForm constructs the searchable Huh? reasoning/fast model selector (or manual fallback).
func BuildInitModelSelectForm(state *onboard.FormState, models []string, sourceNote string) *huh.Form {
	return onboard.BuildModelSelectForm(state, models, sourceNote)
}
