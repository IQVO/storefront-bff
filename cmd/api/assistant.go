package main

import (
	"log/slog"

	"github.com/IQVO/storefront-bff/internal/adapters/outbound/llm/anthropic"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/config"
)

// newAssistant wires the shopping assistant (docs/adr/0010): the deterministic
// responder always, and the Anthropic reasoner in front of it when
// ASSISTANT_REASONER is llm. The API key is never logged.
func newAssistant(gw *usecases.Gateway, cfg config.Config, log *slog.Logger) (*usecases.Assistant, error) {
	a := cfg.Assistant
	uc := usecases.AssistantConfig{MaxToolCalls: a.MaxToolCalls, TurnBudget: a.TurnBudget, FallbackReserve: cfg.Budgets.Query,
		DailyTokenBudget: a.DailyTokenBudget, Logger: log}
	if a.Reasoner == config.ReasonerLLM {
		r, err := anthropic.New(anthropic.Config{APIKey: a.APIKey, Model: a.Model, BaseURL: a.BaseURL})
		if err != nil {
			return nil, err
		}
		uc.Reasoner, uc.Model = r, r.Model()
	}
	// model is the adapter's resolved model, or "deterministic" (the span's
	// gen_ai.request.model then): never empty.
	model := valueOrDeterministic(uc.Model)
	log.Info("assistant configured", "reasoner", a.Reasoner, "model", model,
		"max_tool_calls", a.MaxToolCalls, "turn_budget_ms", a.TurnBudget.Milliseconds(), "daily_token_budget", a.DailyTokenBudget,
		"rate_per_minute", a.RatePerMinute)
	return usecases.NewAssistant(gw, uc), nil
}

func valueOrDeterministic(model string) string {
	if model == "" {
		return config.ReasonerDeterministic
	}
	return model
}
