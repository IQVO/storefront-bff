package assistant

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func TestNewRateBucketDefaultsANonPositiveRate(t *testing.T) {
	for rate, want := range map[int]int{0: DefaultRatePerMinute, -3: DefaultRatePerMinute, 1: 1, 20: 20} {
		if got := NewRateBucket(rate).PerMinute(); got != want {
			t.Errorf("NewRateBucket(%d).PerMinute() = %d, want %d", rate, got, want)
		}
	}
	if DefaultRatePerMinute != 20 {
		t.Fatalf("default = %d", DefaultRatePerMinute)
	}
}

func TestRateBucketAllowsTheBurstThenRefuses(t *testing.T) {
	b := NewRateBucket(3)
	for i := range 3 {
		if ok, wait := b.Take(t0); !ok || wait != 0 {
			t.Fatalf("request %d of the burst: ok=%v wait=%v", i+1, ok, wait)
		}
	}
	ok, wait := b.Take(t0)
	if ok || wait != 20*time.Second {
		t.Fatalf("the 4th request in the same instant: ok=%v wait=%v, want refused for 20s (one emission interval)", ok, wait)
	}
	// A refusal spends nothing: the wait does not grow.
	if ok, again := b.Take(t0); ok || again != wait {
		t.Fatalf("a second refusal: ok=%v wait=%v", ok, again)
	}
}

func TestRateBucketRefillsAtTheRate(t *testing.T) {
	b := NewRateBucket(3)
	for range 3 {
		b.Take(t0)
	}
	if ok, wait := b.Take(t0.Add(19 * time.Second)); ok || wait != time.Second {
		t.Fatalf("19s later: ok=%v wait=%v, want refused for 1s", ok, wait)
	}
	if ok, _ := b.Take(t0.Add(20 * time.Second)); !ok {
		t.Fatal("one token is back after 20s")
	}
	if ok, _ := b.Take(t0.Add(20 * time.Second)); ok {
		t.Fatal("only one token was back after 20s")
	}
}

func TestRateBucketNeverHoldsMoreThanTheBurst(t *testing.T) {
	b := NewRateBucket(2)
	later := t0.Add(time.Hour)
	b.Take(t0)
	for i := range 2 {
		if ok, _ := b.Take(later); !ok {
			t.Fatalf("request %d after an idle hour must pass", i+1)
		}
	}
	if ok, _ := b.Take(later); ok {
		t.Fatal("an idle hour must not bank more than the burst")
	}
}

func TestRateBucketIsFullOnceIdle(t *testing.T) {
	b := NewRateBucket(2)
	if !b.Full(t0) {
		t.Fatal("a fresh bucket is full")
	}
	b.Take(t0)
	if b.Full(t0) || b.Full(t0.Add(30*time.Second-time.Nanosecond)) {
		t.Fatal("a bucket that spent a token is not full until it refilled")
	}
	if !b.Full(t0.Add(30 * time.Second)) {
		t.Fatal("the bucket is full again once the token is back")
	}
}

func TestRateBucketReadyAt(t *testing.T) {
	b := NewRateBucket(2)
	b.Take(t0)
	b.Take(t0)
	if got := b.FullAt(); !got.Equal(t0.Add(time.Minute)) {
		t.Fatalf("FullAt = %v, want %v", got, t0.Add(time.Minute))
	}
}

func TestRetryAfterSecondsRoundsUpToAWholeSecond(t *testing.T) {
	for d, want := range map[time.Duration]int{
		0: 1, -time.Second: 1, time.Nanosecond: 1, time.Second: 1,
		time.Second + time.Nanosecond: 2, 2999 * time.Millisecond: 3, 3 * time.Second: 3,
	} {
		if got := RetryAfterSeconds(d); got != want {
			t.Errorf("RetryAfterSeconds(%v) = %d, want %d", d, got, want)
		}
	}
}
