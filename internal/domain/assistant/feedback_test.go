package assistant

import (
	"errors"
	"strings"
	"testing"
)

const goodTurn = "turn-0123456789abcdef01234567"

func TestValidTurnID(t *testing.T) {
	for id, want := range map[string]bool{
		goodTurn:                         true,
		"turn-ffffffffffffffffffffffff":  true,
		"turn-0123456789abcdef0123456":   false, // 23 hex
		"turn-0123456789abcdef012345678": false, // 25 hex
		"turn-0123456789ABCDEF01234567":  false, // upper case
		"turn-0123456789abcdef0123456g":  false,
		"tern-0123456789abcdef01234567":  false,
		"0123456789abcdef0123456789abc":  false,
		"":                               false,
		"turn-":                          false,
	} {
		if got := ValidTurnID(id); got != want {
			t.Errorf("ValidTurnID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestValidateFeedbackAcceptsEveryRatingAndReason(t *testing.T) {
	for _, r := range []string{"up", "down"} {
		for _, why := range append([]string{""}, FeedbackReasons()...) {
			if err := ValidateFeedback(goodTurn, r, why); err != nil {
				t.Errorf("(%s, %q): %v", r, why, err)
			}
		}
	}
	want := []string{"wrong_product", "wrong_price_or_delivery", "unhelpful", "unsafe", "other"}
	if got := FeedbackReasons(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("reasons = %v", got)
	}
}

func TestValidateFeedbackRefusals(t *testing.T) {
	for name, c := range map[string]struct{ turn, rating, reason, detail string }{
		"bad turn":       {"turn-1", "up", "", "turnId"},
		"no rating":      {goodTurn, "", "", "rating"},
		"bad rating":     {goodTurn, "UP", "", "rating"},
		"neutral":        {goodTurn, "meh", "", "rating"},
		"unknown reason": {goodTurn, "down", "too_slow", "reason"},
		"free text":      {goodTurn, "down", "the kettle was ugly", "reason"},
	} {
		err := ValidateFeedback(c.turn, c.rating, c.reason)
		var inv *InvalidError
		if !errors.As(err, &inv) || !strings.Contains(inv.Detail, c.detail) {
			t.Errorf("%s: %v, want an InvalidError naming %s", name, err, c.detail)
			continue
		}
		if c.reason != "" && strings.Contains(inv.Detail, c.reason) {
			t.Errorf("%s: the detail echoes the sent value: %q", name, inv.Detail)
		}
	}
}

func TestFeedbackReasonLabel(t *testing.T) {
	if FeedbackReasonLabel("") != "none" || FeedbackReasonLabel("unsafe") != "unsafe" {
		t.Fatal("an absent reason is labelled none, a present one is itself")
	}
}
