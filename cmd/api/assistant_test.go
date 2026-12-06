package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/config"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

func TestRunRefusesTheLLMReasonerWithoutItsKey(t *testing.T) {
	getenv := func(k string) string {
		if k == "ASSISTANT_REASONER" {
			return "llm"
		}
		if strings.HasSuffix(k, "_URL") {
			return "http://127.0.0.1:1"
		}
		return ""
	}
	err := run(context.Background(), getenv, quietLog(), nil)
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY is required when ASSISTANT_REASONER is llm") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewAssistantWiresTheConfiguredReasoner(t *testing.T) {
	gw := usecases.NewGateway(nil, composition.DefaultBudgets())
	for _, a := range []config.AssistantConfig{
		{Reasoner: config.ReasonerDeterministic, MaxToolCalls: 8, TurnBudget: 25 * time.Second},
		{Reasoner: config.ReasonerLLM, MaxToolCalls: 4, TurnBudget: time.Second, Model: "m", BaseURL: "http://llm.example.invalid", APIKey: "k"},
	} {
		got, err := newAssistant(gw, config.Config{Budgets: composition.DefaultBudgets(), Assistant: a}, quietLog())
		if err != nil || got == nil {
			t.Fatalf("%s: %v", a.Reasoner, err)
		}
	}
	bad := config.AssistantConfig{Reasoner: config.ReasonerLLM, BaseURL: "http://llm.example.invalid"}
	if _, err := newAssistant(gw, config.Config{Assistant: bad}, quietLog()); err == nil {
		t.Fatal("an llm reasoner without a key must not be wired")
	}
}

// The boot line names the resolved model, never "", and the token budget.
func TestNewAssistantLogsTheResolvedModel(t *testing.T) {
	gw := usecases.NewGateway(nil, composition.DefaultBudgets())
	for want, a := range map[string]config.AssistantConfig{
		`"model":"claude-sonnet-4-5"`: {Reasoner: config.ReasonerLLM, BaseURL: "http://llm.example.invalid", APIKey: "k", DailyTokenBudget: 7},
		`"model":"claude-haiku-4-5"`:  {Reasoner: config.ReasonerLLM, Model: "claude-haiku-4-5", BaseURL: "http://llm.example.invalid", APIKey: "k", DailyTokenBudget: 7},
		`"model":"deterministic"`:     {Reasoner: config.ReasonerDeterministic, DailyTokenBudget: 7},
	} {
		var buf bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&buf, nil))
		if _, err := newAssistant(gw, config.Config{Budgets: composition.DefaultBudgets(), Assistant: a}, log); err != nil {
			t.Fatal(err)
		}
		line := buf.String()
		if !strings.Contains(line, want) || !strings.Contains(line, `"daily_token_budget":7`) || strings.Contains(line, `"k"`) {
			t.Errorf("boot line %s, want %s", line, want)
		}
	}
}
