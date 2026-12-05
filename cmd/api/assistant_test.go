package main

import (
	"context"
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
