package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadAssistantDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := AssistantConfig{Reasoner: ReasonerDeterministic, MaxToolCalls: 8, TurnBudget: 25 * time.Second, Model: "claude-sonnet-4-5",
		DailyTokenBudget: 2_000_000, RatePerMinute: 20}
	if cfg.Assistant != want {
		t.Fatalf("assistant = %+v", cfg.Assistant)
	}
}

func TestLoadAssistantOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"ASSISTANT_REASONER": "llm", "ANTHROPIC_API_KEY": "k-test", "ASSISTANT_MAX_TOOL_CALLS": "5",
		"BUDGET_ASSISTANT_TURN_MS": "9000", "LLM_MODEL": "claude-haiku-4-5", "LLM_BASE_URL": "http://llm.example.invalid:8080",
		"ASSISTANT_DAILY_TOKEN_BUDGET": "500000", "ASSISTANT_RATE_PER_MINUTE": "7",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := AssistantConfig{Reasoner: ReasonerLLM, MaxToolCalls: 5, TurnBudget: 9 * time.Second,
		Model: "claude-haiku-4-5", BaseURL: "http://llm.example.invalid:8080", APIKey: "k-test", DailyTokenBudget: 500_000,
		RatePerMinute: 7}
	if cfg.Assistant != want {
		t.Fatalf("assistant = %+v", cfg.Assistant)
	}
}

func TestLoadAssistantRefusals(t *testing.T) {
	for _, c := range []struct {
		extra map[string]string
		names string
	}{
		{map[string]string{"ASSISTANT_REASONER": "llm", "LLM_BASE_URL": "https://llm.example"}, "ANTHROPIC_API_KEY"},
		{map[string]string{"ASSISTANT_REASONER": "llm", "ANTHROPIC_API_KEY": "k-test"}, "LLM_BASE_URL is required"},
		{map[string]string{"ASSISTANT_REASONER": "model"}, "ASSISTANT_REASONER"},
		{map[string]string{"ASSISTANT_MAX_TOOL_CALLS": "0"}, "ASSISTANT_MAX_TOOL_CALLS"},
		{map[string]string{"ASSISTANT_MAX_TOOL_CALLS": "33"}, "ASSISTANT_MAX_TOOL_CALLS"},
		{map[string]string{"ASSISTANT_MAX_TOOL_CALLS": "many"}, "ASSISTANT_MAX_TOOL_CALLS"},
		{map[string]string{"BUDGET_ASSISTANT_TURN_MS": "0"}, "BUDGET_ASSISTANT_TURN_MS"},
		{map[string]string{"BUDGET_ASSISTANT_TURN_MS": "soon"}, "BUDGET_ASSISTANT_TURN_MS"},
		{map[string]string{"LLM_BASE_URL": "/v1"}, "LLM_BASE_URL"},
		{map[string]string{"LLM_BASE_URL": "ftp://llm.example"}, "LLM_BASE_URL"},
		{map[string]string{"LLM_BASE_URL": "https://u:p@llm.example"}, "LLM_BASE_URL"},
		{map[string]string{"ASSISTANT_DAILY_TOKEN_BUDGET": "0"}, "ASSISTANT_DAILY_TOKEN_BUDGET"},
		{map[string]string{"ASSISTANT_DAILY_TOKEN_BUDGET": "-1"}, "ASSISTANT_DAILY_TOKEN_BUDGET"},
		{map[string]string{"ASSISTANT_DAILY_TOKEN_BUDGET": "2e6"}, "ASSISTANT_DAILY_TOKEN_BUDGET"},
		{map[string]string{"ASSISTANT_DAILY_TOKEN_BUDGET": "lots"}, "ASSISTANT_DAILY_TOKEN_BUDGET"},
		{map[string]string{"ASSISTANT_RATE_PER_MINUTE": "0"}, "ASSISTANT_RATE_PER_MINUTE"},
		{map[string]string{"ASSISTANT_RATE_PER_MINUTE": "-2"}, "ASSISTANT_RATE_PER_MINUTE"},
		{map[string]string{"ASSISTANT_RATE_PER_MINUTE": "1.5"}, "ASSISTANT_RATE_PER_MINUTE"},
		{map[string]string{"ASSISTANT_RATE_PER_MINUTE": "fast"}, "ASSISTANT_RATE_PER_MINUTE"},
	} {
		_, err := Load(env(c.extra))
		if err == nil || !strings.Contains(err.Error(), c.names) {
			t.Errorf("%v: error = %v, want one naming %s", c.extra, err, c.names)
		}
		if err != nil && strings.Contains(err.Error(), "k-test") {
			t.Errorf("the error leaks the key: %v", err)
		}
	}
}

func TestLoadAssistantBounds(t *testing.T) {
	for _, n := range []string{"1", "32"} {
		if _, err := Load(env(map[string]string{"ASSISTANT_MAX_TOOL_CALLS": n})); err != nil {
			t.Errorf("ASSISTANT_MAX_TOOL_CALLS=%s: %v", n, err)
		}
	}
	if _, err := Load(env(map[string]string{"LLM_BASE_URL": "https://llm.example"})); err != nil {
		t.Errorf("an https base URL: %v", err)
	}
	cfg, err := Load(env(map[string]string{"ASSISTANT_DAILY_TOKEN_BUDGET": "1"}))
	if err != nil || cfg.Assistant.DailyTokenBudget != 1 {
		t.Errorf("ASSISTANT_DAILY_TOKEN_BUDGET=1: %+v %v", cfg.Assistant, err)
	}
	cfg, err = Load(env(map[string]string{"ASSISTANT_RATE_PER_MINUTE": "1"}))
	if err != nil || cfg.Assistant.RatePerMinute != 1 {
		t.Errorf("ASSISTANT_RATE_PER_MINUTE=1: %+v %v", cfg.Assistant, err)
	}
}
