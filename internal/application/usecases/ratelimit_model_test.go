package usecases

import (
	"context"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// limiterBucket is the model of one client's bucket: its credit (in nanoseconds of refill) at the instant at.
type limiterBucket struct {
	credit time.Duration
	at     time.Time
}

// limiterHarness drives an AssistantRateLimiter with a small key cap and a test clock against a model: one
// classic token bucket per route and client (credit in nanoseconds, capped at perMinute intervals, one interval
// per request), and the cap rule: before a NEW key is added to a limiter at its cap, every full bucket is
// forgotten and, when none was, the one closest to full; a forgotten client starts again with a full bucket.
type limiterHarness struct {
	l        *AssistantRateLimiter
	now      time.Time
	interval time.Duration
	capacity time.Duration
	maxKeys  int
	buckets  map[string]limiterBucket
	cov      *modelCoverage
}

var (
	limiterRoutes  = []string{"/assistant/turns", "/assistant/feedback"}
	limiterClients = []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "session-a", "session-b"}
)

func (h *limiterHarness) creditOf(b limiterBucket) time.Duration {
	return min(h.capacity, b.credit+h.now.Sub(b.at))
}

func (h *limiterHarness) tick(t *rapid.T) {
	h.now = h.now.Add(rapid.SampledFrom([]time.Duration{0, time.Nanosecond, h.interval - time.Nanosecond, h.interval,
		h.interval + time.Nanosecond, 7 * time.Second, time.Minute}).Draw(t, "tick"))
}

// makeRoom is the model of the cap rule. It returns the keys the limiter may have forgotten: every full bucket
// and, when none was full, any of the buckets closest to full (the order among equally full ones is unspecified).
func (h *limiterHarness) makeRoom() (forget map[string]bool, eitherOf []string) {
	forget = map[string]bool{}
	if len(h.buckets) < h.maxKeys {
		return forget, nil
	}
	best := time.Duration(-1)
	for k, b := range h.buckets {
		c := h.creditOf(b)
		switch {
		case c == h.capacity:
			forget[k] = true
		case c > best:
			best, eitherOf = c, []string{k}
		case c == best:
			eitherOf = append(eitherOf, k)
		}
	}
	if len(h.buckets)-len(forget) < h.maxKeys {
		eitherOf = nil
	}
	return forget, eitherOf
}

func (h *limiterHarness) request(t *rapid.T) {
	route, client := rapid.SampledFrom(limiterRoutes).Draw(t, "route"), rapid.SampledFrom(limiterClients).Draw(t, "client")
	key := route + " " + client
	b, known := h.buckets[key]
	var forget map[string]bool
	var eitherOf []string
	if !known {
		forget, eitherOf = h.makeRoom()
		b = limiterBucket{credit: h.capacity, at: h.now}
	}
	ok, wait := h.l.Allow(context.Background(), route, client)
	h.forgetKeys(t, forget, eitherOf)
	credit := h.creditOf(b)
	if credit >= h.interval {
		if !ok || wait != 0 {
			t.Fatalf("Allow(%q) = (%v, %v) with credit %v, want admitted", key, ok, wait, credit)
		}
		h.buckets[key] = limiterBucket{credit: credit - h.interval, at: h.now}
		h.cov.ran("allow:admitted")
		return
	}
	if want := h.interval - credit; ok || wait != want {
		t.Fatalf("Allow(%q) = (%v, %v) with credit %v, want refused with wait %v", key, ok, wait, credit, want)
	}
	h.buckets[key] = limiterBucket{credit: credit, at: h.now}
	h.cov.ran("allow:refused")
}

// forgetKeys applies the cap rule to the model; of equally full buckets it takes the one the limiter dropped.
func (h *limiterHarness) forgetKeys(t *rapid.T, forget map[string]bool, eitherOf []string) {
	for k := range forget {
		delete(h.buckets, k)
		h.cov.ran("cap:forget-full")
	}
	if len(eitherOf) == 0 {
		return
	}
	for _, k := range eitherOf {
		if _, kept := h.l.buckets[k]; !kept {
			delete(h.buckets, k)
			h.cov.ran("cap:forget-closest")
			return
		}
	}
	t.Fatalf("at the cap with no full bucket, none of the closest to full %v was forgotten", eitherOf)
}

func (h *limiterHarness) check(t *rapid.T) {
	if got := h.l.size(); got != len(h.buckets) || got > h.maxKeys {
		t.Fatalf("the limiter holds %d buckets, the model %d (cap %d)", got, len(h.buckets), h.maxKeys)
	}
	for k := range h.buckets {
		if _, ok := h.l.buckets[k]; !ok {
			t.Fatalf("the limiter forgot %q, the model still holds it", k)
		}
	}
}

func (h *limiterHarness) states() []string {
	if len(h.buckets) == h.maxKeys {
		return []string{"at-cap"}
	}
	return nil
}

func runLimiterModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		configured := rapid.SampledFrom([]int{-1, 0, 1, 2, 3, 7}).Draw(t, "perMinute")
		per := configured
		if configured < 1 {
			per = 20
		}
		l := NewAssistantRateLimiter(configured)
		if l.PerMinute() != per {
			t.Fatalf("PerMinute = %d, want %d", l.PerMinute(), per)
		}
		h := &limiterHarness{l: l, now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), interval: time.Minute / time.Duration(per),
			maxKeys: rapid.IntRange(1, 4).Draw(t, "maxKeys"), buckets: map[string]limiterBucket{}, cov: cov}
		h.capacity = time.Duration(per) * h.interval
		l.maxKeys, l.now = h.maxKeys, func() time.Time { return h.now }
		cov.repeat(t, map[string]func(*rapid.T){"request": h.request, "tick": h.tick}, h.check, h.states)
	})
}

// TestAssistantRateLimiterModelProp: a model-based test of the per-client rate limit of the assistant routes
// (docs/adr/0011) against one token bucket per route and client: a request is admitted exactly when its bucket
// holds one interval (minute/perMinute) of credit, a refusal advises exactly the missing credit as its wait, two
// routes of one client and two clients of one route never share a bucket, and the limiter never holds more than
// its cap: at the cap a new client first makes every full bucket go, else one of the buckets closest to full, and
// a forgotten client starts with a full bucket.
func TestAssistantRateLimiterModelProp(t *testing.T) { runLimiterModel(t, nil) }

// TestAssistantRateLimiterModelPropCoverage: requests were admitted and refused, and the cap made full buckets
// and closest-to-full buckets go.
func TestAssistantRateLimiterModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runLimiterModel(t, cov)
	cov.require(t, []string{"allow:admitted", "allow:refused", "cap:forget-full", "cap:forget-closest"}, "at-cap")
}
