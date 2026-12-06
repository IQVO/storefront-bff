package http

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// AssistantLimiter is the per-client rate limit of the assistant routes
// (docs/adr/0011). *usecases.AssistantRateLimiter implements it.
type AssistantLimiter interface {
	// Allow spends one of client's tokens on route; refused, it says how
	// long until one is back.
	Allow(ctx context.Context, route, client string) (bool, time.Duration)
}

// WithAssistantRateLimit puts l in front of POST /assistant/turns and POST
// /assistant/feedback. Without it the routes are not limited.
func WithAssistantRateLimit(l AssistantLimiter) Option {
	return func(s *Server) { s.limiter = l }
}

// pRateLimited is the 429 of the assistant routes. Replay class RETRYABLE
// (fleet idempotency rule): nothing was done and the answer depends on time,
// so it is never stored; this edge stores no answer at all.
var pRateLimited = problemKind{http.StatusTooManyRequests, "rate-limited", "Too many assistant requests from this client"}

// maxClientKeyLen bounds a client key (an IPv6 address is at most 45
// characters): a forged header cannot grow the limiter's memory.
const maxClientKeyLen = 64

// limited guards an assistant route: a client over its rate is answered 429
// rate-limited with Retry-After (whole seconds) before the body is read, so a
// refused request never reaches the model.
func (s *Server) limited(route string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.limiter == nil {
			next(w, r)
			return
		}
		if ok, wait := s.limiter.Allow(r.Context(), route, clientKey(r)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(assistant.RetryAfterSeconds(wait)))
			writeProblem(w, pRateLimited, "retry after the number of seconds in Retry-After")
			return
		}
		next(w, r)
	}
}

// clientKey names the client: the first X-Forwarded-For entry (the shopper's
// address storefront-web forwards), else the peer's host.
func clientKey(r *http.Request) string {
	first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ",")
	key := strings.TrimSpace(first)
	if key == "" {
		key = r.RemoteAddr
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			key = host
		}
	}
	if len(key) > maxClientKeyLen {
		return key[:maxClientKeyLen]
	}
	return key
}
