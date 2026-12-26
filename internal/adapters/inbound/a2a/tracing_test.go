package a2a

import "testing"

// The skill id is client-chosen: only the two advertised ids name a span.
func TestSpanSkillIsBounded(t *testing.T) {
	for in, want := range map[string]string{
		skillFindProducts:    skillFindProducts,
		skillPrepareCheckout: skillPrepareCheckout,
		"a@b.example":        "unknown",
	} {
		if got := spanSkill(in); got != want {
			t.Errorf("spanSkill(%q) = %q, want %q", in, got, want)
		}
	}
}
