package config

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The two reasoners of the shopping assistant (ASSISTANT_REASONER).
const (
	ReasonerDeterministic = "deterministic"
	ReasonerLLM           = "llm"
)

// AssistantConfig is the configuration of the shopping assistant of cmd/api
// (docs/adr/0010). The API key is a secret: it is never logged.
type AssistantConfig struct {
	// Reasoner is "deterministic" (the default: no model) or "llm".
	Reasoner string
	// MaxToolCalls is the tool-call budget of one turn (default 8).
	MaxToolCalls int
	// TurnBudget is the time budget of one turn (default 25 s).
	TurnBudget time.Duration
	// Model is the model the llm reasoner asks (default claude-sonnet-4-5).
	Model string
	// BaseURL is the model API's base URL (required for llm: the BFF
	// hard-codes no host; the chart defaults it to the provider's public API).
	BaseURL string
	// APIKey authenticates the BFF to the model API (required for llm).
	APIKey string
	// DailyTokenBudget is the model tokens (input + output) one pod may spend
	// per UTC day (ASSISTANT_DAILY_TOKEN_BUDGET, default 2000000).
	DailyTokenBudget int64
	// RatePerMinute is the requests one client may make to each assistant
	// route per minute, and its burst (ASSISTANT_RATE_PER_MINUTE, default 20,
	// docs/adr/0011).
	RatePerMinute int
}

const (
	defaultAssistantModel            = "claude-sonnet-4-5"
	defaultAssistantMaxToolCalls     = 8
	maxAssistantToolCalls            = 32
	defaultAssistantTurnBudget       = 25 * time.Second
	defaultAssistantDailyTokenBudget = 2_000_000
	defaultAssistantRatePerMinute    = 20
)

// loadAssistant reads the assistant's variables. Each problem names its
// variable; ASSISTANT_REASONER=llm without ANTHROPIC_API_KEY or LLM_BASE_URL
// refuses to boot.
func loadAssistant(getenv func(string) string) (AssistantConfig, []string) {
	cfg := AssistantConfig{
		Reasoner:     valueOr(strings.TrimSpace(getenv("ASSISTANT_REASONER")), ReasonerDeterministic),
		MaxToolCalls: defaultAssistantMaxToolCalls,
		TurnBudget:   defaultAssistantTurnBudget,
		Model:        valueOr(strings.TrimSpace(getenv("LLM_MODEL")), defaultAssistantModel),
		BaseURL:      strings.TrimSpace(getenv("LLM_BASE_URL")),
		APIKey:       strings.TrimSpace(getenv("ANTHROPIC_API_KEY")),
	}
	problems := llmProblems(cfg)
	if v := getenv("ASSISTANT_MAX_TOOL_CALLS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxAssistantToolCalls {
			problems = append(problems, "ASSISTANT_MAX_TOOL_CALLS must be a whole number from 1 to 32")
		}
		cfg.MaxToolCalls = n
	}
	if v := getenv("BUDGET_ASSISTANT_TURN_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms <= 0 {
			problems = append(problems, "BUDGET_ASSISTANT_TURN_MS must be a positive number of milliseconds")
		}
		cfg.TurnBudget = time.Duration(ms) * time.Millisecond
	}
	cfg.DailyTokenBudget = defaultAssistantDailyTokenBudget
	if v := getenv("ASSISTANT_DAILY_TOKEN_BUDGET"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			problems = append(problems, "ASSISTANT_DAILY_TOKEN_BUDGET must be a whole number of tokens, at least 1")
		}
		cfg.DailyTokenBudget = n
	}
	rate, problem := loadRatePerMinute(getenv)
	cfg.RatePerMinute = rate
	if problem != "" {
		problems = append(problems, problem)
	}
	return cfg, problems
}

// loadRatePerMinute reads ASSISTANT_RATE_PER_MINUTE: a whole number >= 1,
// default 20.
func loadRatePerMinute(getenv func(string) string) (int, string) {
	v := getenv("ASSISTANT_RATE_PER_MINUTE")
	if v == "" {
		return defaultAssistantRatePerMinute, ""
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return n, "ASSISTANT_RATE_PER_MINUTE must be a whole number of requests per minute, at least 1"
	}
	return n, ""
}

// llmProblems checks the reasoner choice and what the llm reasoner needs.
func llmProblems(cfg AssistantConfig) []string {
	var problems []string
	if cfg.Reasoner != ReasonerDeterministic && cfg.Reasoner != ReasonerLLM {
		problems = append(problems, "ASSISTANT_REASONER must be deterministic or llm")
	}
	if cfg.Reasoner == ReasonerLLM && cfg.APIKey == "" {
		problems = append(problems, "ANTHROPIC_API_KEY is required when ASSISTANT_REASONER is llm")
	}
	if cfg.Reasoner == ReasonerLLM && cfg.BaseURL == "" {
		problems = append(problems, "LLM_BASE_URL is required when ASSISTANT_REASONER is llm")
	}
	if cfg.BaseURL != "" && !absoluteHTTPURL(cfg.BaseURL) {
		problems = append(problems, "LLM_BASE_URL must be an absolute http(s) URL without user info")
	}
	return problems
}

func absoluteHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}
