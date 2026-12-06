package assistant

import "time"

// DefaultRatePerMinute is the requests one client may make to one assistant
// route per minute, and the burst it may spend at once
// (ASSISTANT_RATE_PER_MINUTE, docs/adr/0011).
const DefaultRatePerMinute = 20

// RateBucket is one client's token bucket on one assistant route: it holds up
// to PerMinute tokens and gets one back every minute/PerMinute. It is kept as
// the time the bucket is full again (the generic cell rate algorithm, the
// exact equivalent of a token bucket), so it needs no float and no timer.
// Not safe for concurrent use; the zero value is not usable (use
// NewRateBucket).
type RateBucket struct {
	perMinute int
	// fullAt is when the bucket holds PerMinute tokens again; a time in the
	// past means it is full.
	fullAt time.Time
}

// NewRateBucket builds a full bucket of perMinute tokens refilled over one
// minute; zero or less means DefaultRatePerMinute.
func NewRateBucket(perMinute int) RateBucket {
	if perMinute < 1 {
		perMinute = DefaultRatePerMinute
	}
	return RateBucket{perMinute: perMinute}
}

// PerMinute is the rate and the burst of the bucket.
func (b RateBucket) PerMinute() int { return b.perMinute }

// interval is the time one token takes to come back.
func (b RateBucket) interval() time.Duration { return time.Minute / time.Duration(b.perMinute) }

// Take spends one token at now. When the bucket is empty it spends nothing
// and says how long until a token is back.
func (b *RateBucket) Take(now time.Time) (bool, time.Duration) {
	fullAt := b.fullAt
	if fullAt.Before(now) {
		fullAt = now
	}
	// The bucket is empty when spending one more token would put it more than
	// the whole burst (perMinute intervals) behind now.
	behind := fullAt.Add(b.interval()).Sub(now)
	if limit := time.Duration(b.perMinute) * b.interval(); behind > limit {
		return false, behind - limit
	}
	b.fullAt = fullAt.Add(b.interval())
	return true, 0
}

// Full says whether the bucket holds its whole burst at now: such a bucket is
// the same as a new one, so a limiter may forget it.
func (b RateBucket) Full(now time.Time) bool { return !b.fullAt.After(now) }

// FullAt is when the bucket holds its whole burst again.
func (b RateBucket) FullAt() time.Time { return b.fullAt }

// RetryAfterSeconds is a wait as the whole seconds of a Retry-After header:
// rounded up, and at least 1.
func RetryAfterSeconds(wait time.Duration) int {
	if wait <= 0 {
		return 1
	}
	secs := int(wait / time.Second)
	if wait%time.Second > 0 {
		secs++
	}
	return secs
}
