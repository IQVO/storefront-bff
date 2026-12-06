package usecases

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// DefaultAssistantRateLimitKeys bounds the buckets one limiter holds (one per
// route and client): memory stays bounded whatever the number of clients.
const DefaultAssistantRateLimitKeys = 10000

// AssistantRateLimiter is the per-client rate limit of the assistant routes
// (ASSISTANT_RATE_PER_MINUTE, docs/adr/0011): one domain token bucket per
// route and client, behind a mutex, with a clock. A full bucket is the same
// as a new one, so it is forgotten when the limiter meets its cap; if none is
// full, the bucket closest to full goes. Per pod, like the token budget.
type AssistantRateLimiter struct {
	mu        sync.Mutex
	perMinute int
	maxKeys   int
	buckets   map[string]*assistant.RateBucket
	now       func() time.Time
	refused   metric.Int64Counter
}

// NewAssistantRateLimiter builds a limiter of perMinute requests a minute
// (and the same burst) per route and client; zero or less means 20.
func NewAssistantRateLimiter(perMinute int) *AssistantRateLimiter {
	refused, _ := otel.Meter(assistantScope).Int64Counter("storefront_bff.assistant.rate_limited",
		metric.WithDescription("Assistant requests refused with 429 rate-limited before any work, by route (/assistant/turns, /assistant/feedback)."))
	return &AssistantRateLimiter{
		perMinute: assistant.NewRateBucket(perMinute).PerMinute(),
		maxKeys:   DefaultAssistantRateLimitKeys,
		buckets:   map[string]*assistant.RateBucket{},
		now:       time.Now,
		refused:   refused,
	}
}

// PerMinute is the rate (and burst) of every bucket.
func (l *AssistantRateLimiter) PerMinute() int { return l.perMinute }

// Allow spends one of client's tokens on route. Refused, it counts the refusal
// and says how long until a token is back.
func (l *AssistantRateLimiter) Allow(ctx context.Context, route, client string) (bool, time.Duration) {
	ok, wait := l.take(route + " " + client)
	if !ok {
		l.refused.Add(ctx, 1, metric.WithAttributes(attribute.String("route", route)))
	}
	return ok, wait
}

func (l *AssistantRateLimiter) take(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, found := l.buckets[key]
	if !found {
		l.makeRoom(now)
		nb := assistant.NewRateBucket(l.perMinute)
		b = &nb
		l.buckets[key] = b
	}
	return b.Take(now)
}

// makeRoom keeps the map under its cap before a new key: it forgets every
// full bucket and, when none was, the one closest to full.
func (l *AssistantRateLimiter) makeRoom(now time.Time) {
	if len(l.buckets) < l.maxKeys {
		return
	}
	oldest, oldestAt := "", time.Time{}
	for k, b := range l.buckets {
		if b.Full(now) {
			delete(l.buckets, k)
			continue
		}
		if oldest == "" || b.FullAt().Before(oldestAt) {
			oldest, oldestAt = k, b.FullAt()
		}
	}
	if len(l.buckets) >= l.maxKeys {
		delete(l.buckets, oldest)
	}
}

func (l *AssistantRateLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// AssistantFeedbackInput is one shopper rating of an assistant turn: the
// turn id, up or down and an optional reason from a closed set. There is no
// free text (docs/adr/0011).
type AssistantFeedbackInput struct {
	TurnID string
	Rating string
	Reason string
}

// newFeedbackCounter is storefront_bff.assistant.feedback{rating,reason}.
func newFeedbackCounter(m metric.Meter) metric.Int64Counter {
	c, _ := m.Int64Counter("storefront_bff.assistant.feedback",
		metric.WithDescription("Shopper ratings of assistant turns, by rating (up, down) and reason "+
			"(none, wrong_product, wrong_price_or_delivery, unhelpful, unsafe, other)."))
	return c
}

// RecordAssistantFeedback records one rating: it is counted and logged in
// ONE info line "assistant feedback" (turn_id, rating, reason) that joins the
// turn's own log line in Loki. Nothing is stored. A rating that breaks the
// rules is a 422 and records nothing.
func (a *Assistant) RecordAssistantFeedback(ctx context.Context, in AssistantFeedbackInput) error {
	var inv *assistant.InvalidError
	if err := assistant.ValidateFeedback(in.TurnID, in.Rating, in.Reason); errors.As(err, &inv) {
		return composition.Invalid(inv.Detail)
	}
	reason := assistant.FeedbackReasonLabel(in.Reason)
	a.feedback.Add(ctx, 1, metric.WithAttributes(attribute.String("rating", in.Rating), attribute.String("reason", reason)))
	a.cfg.Logger.InfoContext(ctx, "assistant feedback",
		"turn_id", logLine(in.TurnID), "rating", logLine(in.Rating), "reason", logLine(reason))
	return nil
}

// logLine strips line breaks from a value written to a log line. The feedback
// values are already validated against closed sets and the turn id pattern, so
// this changes nothing for an accepted rating; it keeps a forged line out of
// the log should validation ever loosen (log injection, CWE-117).
func logLine(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", ""), "\r", "")
}
