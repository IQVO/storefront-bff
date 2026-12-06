package usecases

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// The bounded reason label of storefront_bff.assistant.turns: why the turn
// was (or was not) answered by the model.
const (
	// ReasonNone: the model answered.
	ReasonNone = "none"
	// ReasonModelFailed: the model failed (an error, an empty reply).
	ReasonModelFailed = "model_failed"
	// ReasonTimeout: the model ran out of its share of the turn budget.
	ReasonTimeout = "timeout"
	// ReasonBreakerOpen: the model API's circuit breaker was open.
	ReasonBreakerOpen = "breaker_open"
	// ReasonBudgetExhausted: the pod's daily token budget is spent; the
	// model was not asked.
	ReasonBudgetExhausted = "budget_exhausted"
	// ReasonDeterministicConfigured: ASSISTANT_REASONER=deterministic.
	ReasonDeterministicConfigured = "deterministic_configured"
)

// fallbackReason names a model failure for the reason label.
func fallbackReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	if errors.Is(err, reasoning.ErrBreakerOpen) {
		return ReasonBreakerOpen
	}
	return ReasonModelFailed
}

// tokenLedger is the pod's daily token budget (ASSISTANT_DAILY_TOKEN_BUDGET)
// shared by every turn: the domain rule behind a mutex, with a clock.
type tokenLedger struct {
	mu     sync.Mutex
	budget assistant.TokenBudget
	now    func() time.Time
}

func newTokenLedger(limit int64) *tokenLedger {
	return &tokenLedger{budget: assistant.NewTokenBudget(limit), now: time.Now}
}

// allow says whether a turn may still ask the model today.
func (l *tokenLedger) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.budget.Allow(l.now())
}

// spend counts the tokens a turn's model calls spent.
func (l *tokenLedger) spend(n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.budget.Spend(n, l.now())
}

func (l *tokenLedger) spentToday() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.budget.SpentOn(l.now())
}

func (l *tokenLedger) limit() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.budget.Limit()
}

// observeBudget exports the ledger as two gauges, so an alert can compute
// the share of the budget spent: storefront_bff.assistant.tokens_spent_today
// and storefront_bff.assistant.token_budget.
func observeBudget(m metric.Meter, l *tokenLedger) {
	spent, _ := m.Int64ObservableGauge("storefront_bff.assistant.tokens_spent_today", metric.WithUnit("{token}"),
		metric.WithDescription("Model tokens (input + output) this pod spent on the current UTC day."))
	limit, _ := m.Int64ObservableGauge("storefront_bff.assistant.token_budget", metric.WithUnit("{token}"),
		metric.WithDescription("The pod's daily model-token budget (ASSISTANT_DAILY_TOKEN_BUDGET)."))
	_, _ = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		o.ObserveInt64(spent, l.spentToday())
		o.ObserveInt64(limit, l.limit())
		return nil
	}, spent, limit)
}
