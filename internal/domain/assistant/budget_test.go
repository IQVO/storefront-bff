package assistant

import (
	"testing"
	"time"
)

var (
	morning = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	evening = time.Date(2026, 12, 6, 23, 59, 59, 999999999, time.UTC)
	nextDay = time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
)

func TestNewTokenBudgetDefaultsANonPositiveLimit(t *testing.T) {
	for limit, want := range map[int64]int64{0: DefaultDailyTokenBudget, -5: DefaultDailyTokenBudget, 1: 1, 300: 300} {
		if got := NewTokenBudget(limit).Limit(); got != want {
			t.Errorf("NewTokenBudget(%d).Limit() = %d, want %d", limit, got, want)
		}
	}
	if DefaultDailyTokenBudget != 2_000_000 {
		t.Fatalf("default = %d", DefaultDailyTokenBudget)
	}
}

func TestTokenBudgetAllowsUntilTheLimitIsSpent(t *testing.T) {
	b := NewTokenBudget(100)
	if !b.Allow(morning) || b.SpentOn(morning) != 0 {
		t.Fatal("a fresh budget must allow")
	}
	b.Spend(99, morning)
	if !b.Allow(evening) || b.SpentOn(evening) != 99 {
		t.Fatalf("99 of 100 spent must still allow (spent %d)", b.SpentOn(evening))
	}
	b.Spend(1, evening)
	if b.Allow(evening) || b.SpentOn(evening) != 100 {
		t.Fatalf("100 of 100 spent must refuse (spent %d)", b.SpentOn(evening))
	}
	b.Spend(50, evening)
	if b.Allow(evening) || b.SpentOn(evening) != 150 {
		t.Fatalf("an overspent turn is counted in full (spent %d)", b.SpentOn(evening))
	}
}

func TestTokenBudgetResetsAtMidnightUTC(t *testing.T) {
	b := NewTokenBudget(10)
	b.Spend(10, evening)
	if b.Allow(evening) {
		t.Fatal("spent budget must refuse")
	}
	if !b.Allow(nextDay) || b.SpentOn(nextDay) != 0 {
		t.Fatalf("a new UTC day must allow with nothing spent (spent %d)", b.SpentOn(nextDay))
	}
	b.Spend(3, nextDay)
	if b.SpentOn(nextDay) != 3 || b.SpentOn(evening) != 0 {
		t.Fatalf("spending on a new day starts from zero: today %d, other day %d", b.SpentOn(nextDay), b.SpentOn(evening))
	}
}

func TestTokenBudgetDayIsTheUTCDay(t *testing.T) {
	saoPaulo := time.FixedZone("-03", -3*60*60)
	b := NewTokenBudget(10)
	// 22:00 on Dec 6 in -03 is 01:00 UTC on Dec 7.
	b.Spend(10, time.Date(2026, 12, 6, 22, 0, 0, 0, saoPaulo))
	if b.Allow(nextDay) || !b.Allow(evening) {
		t.Fatal("the day must be the UTC day, not the local one")
	}
}

func TestTokenBudgetIgnoresNonPositiveSpend(t *testing.T) {
	b := NewTokenBudget(10)
	b.Spend(4, morning)
	b.Spend(0, morning)
	b.Spend(-3, morning)
	if b.SpentOn(morning) != 4 {
		t.Fatalf("spent = %d", b.SpentOn(morning))
	}
	b.Spend(0, nextDay)
	if b.SpentOn(morning) != 4 {
		t.Fatalf("an empty spend must not roll the day: spent %d", b.SpentOn(morning))
	}
}
