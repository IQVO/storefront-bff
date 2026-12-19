package assistant

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

// budgetHarness drives one TokenBudget over a time-ordered clock against its own ledger: the UTC day number
// (whole days since the Unix epoch, floored, so instants before 1970 count too) and the tokens spent on it.
type budgetHarness struct {
	b     TokenBudget
	limit int64
	now   time.Time
	day   int64
	spent int64
	cov   *modelCoverage
}

var budgetZones = []*time.Location{time.UTC, time.FixedZone("west", -11*3600), time.FixedZone("east", 14*3600)}

func utcDayNumber(t time.Time) int64 {
	secs := t.Unix()
	day := secs / 86400
	if secs%86400 < 0 {
		day--
	}
	return day
}

// at is the model clock in one of the zones: the zone never matters.
func (h *budgetHarness) at(t *rapid.T) time.Time {
	return h.now.In(rapid.SampledFrom(budgetZones).Draw(t, "zone"))
}

// tick moves the clock forward: not at all, a nanosecond, an hour, to the last nanosecond of the UTC day, onto the
// next UTC midnight, or more than a day.
func (h *budgetHarness) tick(t *rapid.T) {
	next := (utcDayNumber(h.now) + 1) * 86400
	toMidnight := time.Unix(next, 0).Sub(h.now)
	d := rapid.SampledFrom([]time.Duration{0, time.Nanosecond, time.Hour, toMidnight - time.Nanosecond, toMidnight, 25 * time.Hour}).Draw(t, "tick")
	h.now = h.now.Add(d)
}

func (h *budgetHarness) spend(t *rapid.T) {
	n := rapid.SampledFrom([]int64{-3, -1, 0, 1, 2, h.limit - 1, h.limit, h.limit + 1}).Draw(t, "n")
	h.b.Spend(n, h.at(t))
	day := utcDayNumber(h.now)
	switch {
	case n <= 0:
		h.cov.ran("spend:ignored")
		return
	case day != h.day:
		h.day, h.spent = day, 0
		h.cov.ran("spend:new-day")
	default:
		h.cov.ran("spend:same-day")
	}
	h.spent += n
}

// spentNow is what the ledger says was spent on the current UTC day.
func (h *budgetHarness) spentNow() int64 {
	if utcDayNumber(h.now) != h.day {
		return 0
	}
	return h.spent
}

func (h *budgetHarness) check(t *rapid.T) {
	at := h.at(t)
	if got := h.b.SpentOn(at); got != h.spentNow() {
		t.Fatalf("SpentOn(%v) = %d, ledger says %d", at, got, h.spentNow())
	}
	if got, want := h.b.Allow(at), h.spentNow() < h.limit; got != want {
		t.Fatalf("Allow(%v) = %v with %d spent of %d", at, got, h.spentNow(), h.limit)
	}
	if h.b.Limit() != h.limit {
		t.Fatalf("Limit = %d, want %d", h.b.Limit(), h.limit)
	}
}

func (h *budgetHarness) states() []string {
	switch s := h.spentNow(); {
	case s > h.limit:
		return []string{"overspent", "exhausted"}
	case s == h.limit:
		return []string{"exhausted"}
	case s > 0:
		return []string{"spending"}
	}
	return nil
}

func runBudgetModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		configured := rapid.SampledFrom([]int64{-1, 0, 1, 2, 5, 20}).Draw(t, "limit")
		limit := configured
		if configured < 1 {
			limit = 2_000_000
		}
		start := rapid.SampledFrom([]time.Time{
			time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 23, 59, 59, 999999999, time.UTC),
			time.Date(1969, 12, 31, 22, 0, 0, 0, time.UTC),
		}).Draw(t, "start")
		h := &budgetHarness{b: NewTokenBudget(configured), limit: limit, now: start, day: utcDayNumber(start) - 7, cov: cov}
		cov.repeat(t, map[string]func(*rapid.T){"spend": h.spend, "tick": h.tick}, h.check, h.states)
	})
}

// TestTokenBudgetModelProp: a model-based test of TokenBudget over a time-ordered clock against a per-UTC-day
// ledger: a spend of zero or less changes nothing, a spend on a new UTC day starts from zero, a turn is allowed
// exactly while the day's spend is under the limit (the last allowed turn may overspend), a limit of zero or less
// is 2,000,000, and the time zone of an instant never matters (also before 1970).
func TestTokenBudgetModelProp(t *testing.T) { runBudgetModel(t, nil) }

// TestTokenBudgetModelPropCoverage: every action and outcome ran, and the day's budget was exhausted and overspent.
func TestTokenBudgetModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runBudgetModel(t, cov)
	cov.require(t, []string{"spend:ignored", "spend:new-day", "spend:same-day"}, "spending", "exhausted", "overspent")
}

// bucketHarness drives one RateBucket against the classic token bucket, kept as credit in nanoseconds: a full
// bucket holds perMinute*interval of credit, time adds credit up to that cap, a take needs one interval of credit
// and spends it, and a refused take must wait for the missing credit.
type bucketHarness struct {
	b        RateBucket
	interval time.Duration
	capacity time.Duration
	credit   time.Duration
	now      time.Time
	lastWait time.Duration
	cov      *modelCoverage
}

func (h *bucketHarness) advance(d time.Duration) {
	h.now = h.now.Add(d)
	h.credit = min(h.capacity, h.credit+d)
}

// take advances the clock by a drawn gap (boundaries around one interval included) and takes one token.
func (h *bucketHarness) take(t *rapid.T) {
	gaps := []time.Duration{0, 0, 0, time.Nanosecond, h.interval - time.Nanosecond, h.interval, h.interval + time.Nanosecond, time.Minute}
	anyGap := rapid.Custom(func(t *rapid.T) time.Duration {
		return time.Duration(rapid.Int64Range(0, int64(3*time.Second)).Draw(t, "ns"))
	})
	h.advance(rapid.OneOf(rapid.SampledFrom(gaps), anyGap).Draw(t, "gap"))
	h.takeNow(t, "take")
}

// retry waits exactly the wait the last refusal advised (then one nanosecond less, half the time): the take
// succeeds exactly when the whole wait has passed.
func (h *bucketHarness) retry(t *rapid.T) {
	if h.lastWait == 0 {
		return
	}
	early := rapid.Bool().Draw(t, "early")
	d := h.lastWait
	if early {
		d -= time.Nanosecond
	}
	h.advance(d)
	if early {
		h.takeNow(t, "retry-early")
	} else {
		h.takeNow(t, "retry-on-time")
	}
}

func (h *bucketHarness) takeNow(t *rapid.T, label string) {
	ok, wait := h.b.Take(h.now)
	if h.credit >= h.interval {
		if !ok || wait != 0 {
			t.Fatalf("%s: Take = (%v, %v) with credit %v of %v, want admitted", label, ok, wait, h.credit, h.capacity)
		}
		h.credit -= h.interval
		h.lastWait = 0
		h.cov.ran(label + ":admitted")
		return
	}
	if want := h.interval - h.credit; ok || wait != want {
		t.Fatalf("%s: Take = (%v, %v) with credit %v, want refused with wait %v", label, ok, wait, h.credit, want)
	}
	h.lastWait = wait
	h.cov.ran(label + ":refused")
}

func (h *bucketHarness) check(t *rapid.T) {
	full := h.credit == h.capacity
	if h.b.Full(h.now) != full {
		t.Fatalf("Full = %v with credit %v of %v", h.b.Full(h.now), h.credit, h.capacity)
	}
	if !full && !h.b.FullAt().Equal(h.now.Add(h.capacity-h.credit)) {
		t.Fatalf("FullAt = %v, want %v", h.b.FullAt(), h.now.Add(h.capacity-h.credit))
	}
	if full && h.b.FullAt().After(h.now) {
		t.Fatalf("a full bucket is full only at %v (now %v)", h.b.FullAt(), h.now)
	}
}

func (h *bucketHarness) states() []string {
	switch {
	case h.credit == h.capacity:
		return []string{"full"}
	case h.credit < h.interval:
		return []string{"empty"}
	}
	return []string{"partial"}
}

func runBucketModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		configured := rapid.SampledFrom([]int{-1, 0, 1, 2, 3, 7, 61}).Draw(t, "perMinute")
		per := configured
		if configured < 1 {
			per = 20
		}
		b := NewRateBucket(configured)
		if b.PerMinute() != per {
			t.Fatalf("PerMinute = %d, want %d", b.PerMinute(), per)
		}
		interval := time.Minute / time.Duration(per)
		h := &bucketHarness{b: b, interval: interval, capacity: time.Duration(per) * interval, cov: cov,
			now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
		h.credit = h.capacity
		cov.repeat(t, map[string]func(*rapid.T){"take": h.take, "retry": h.retry}, h.check, h.states)
	})
}

// TestRateBucketModelProp: a model-based test of RateBucket (a GCRA kept as the time it is full again) against
// the classic token bucket with credit in nanoseconds: every take is admitted exactly when one interval
// (minute/perMinute) of credit is there; a refused take spends nothing and advises exactly the missing credit as
// its wait, so a retry after that wait is admitted and one nanosecond earlier is not; Full and FullAt agree with
// the credit; zero or less per minute is 20.
func TestRateBucketModelProp(t *testing.T) { runBucketModel(t, nil) }

// TestRateBucketModelPropCoverage: takes were admitted and refused, retries came on time and early, and the
// bucket was full, partial and empty.
func TestRateBucketModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runBucketModel(t, cov)
	cov.require(t, []string{"take:admitted", "take:refused", "retry-on-time:admitted", "retry-early:refused"}, "full", "partial", "empty")
}
