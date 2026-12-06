package assistant

import "time"

// DefaultDailyTokenBudget is the model tokens (input plus output) one pod may
// spend in one UTC day (ASSISTANT_DAILY_TOKEN_BUDGET).
const DefaultDailyTokenBudget int64 = 2_000_000

// TokenBudget is the daily model-token budget of one pod: it allows a turn to
// ask the model while the tokens spent on the current UTC day are under the
// limit, and starts again from zero at 00:00 UTC. A turn that is allowed is
// counted in full, so the last turn of a day may overspend it. Not safe for
// concurrent use; the zero value is not usable (use NewTokenBudget).
type TokenBudget struct {
	limit int64
	day   time.Time
	spent int64
}

// NewTokenBudget builds a budget of limit tokens a day; a limit of zero or
// less means DefaultDailyTokenBudget.
func NewTokenBudget(limit int64) TokenBudget {
	if limit < 1 {
		limit = DefaultDailyTokenBudget
	}
	return TokenBudget{limit: limit}
}

// Limit is the number of tokens allowed per UTC day.
func (b TokenBudget) Limit() int64 { return b.limit }

// Allow says whether a turn at now may still ask the model.
func (b TokenBudget) Allow(now time.Time) bool {
	return b.SpentOn(now) < b.limit
}

// SpentOn is the number of tokens spent on now's UTC day.
func (b TokenBudget) SpentOn(now time.Time) int64 {
	if !b.day.Equal(utcDay(now)) {
		return 0
	}
	return b.spent
}

// Spend counts n tokens spent at now; a new UTC day starts from zero. A count
// of zero or less changes nothing.
func (b *TokenBudget) Spend(n int64, now time.Time) {
	if n <= 0 {
		return
	}
	day := utcDay(now)
	if !b.day.Equal(day) {
		b.day, b.spent = day, 0
	}
	b.spent += n
}

// utcDay is 00:00 UTC of now's UTC day.
func utcDay(now time.Time) time.Time {
	return now.UTC().Truncate(24 * time.Hour)
}
