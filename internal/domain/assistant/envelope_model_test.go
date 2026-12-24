package assistant

import (
	"testing"

	"pgregory.net/rapid"
)

// offeredAuthority is the closed tool catalogue as docs/adr/0010 states it: four L1 reads and three L2 tools.
var offeredAuthority = map[string]Authority{
	"search_catalog": L1, "get_product": L1, "get_cart": L1, "get_order_status": L1,
	"rank_delivery_options": L2, "suggest_reorder": L2, "propose_cart_line": L2,
}

// envelopeHarness drives one turn's Envelope against a model: the budget, the calls admitted so far and the set
// of (tool, arguments) pairs already admitted.
type envelopeHarness struct {
	e      *Envelope
	budget int
	used   int
	seen   map[[2]string]bool
	last   [2]string
	cov    *modelCoverage
}

// toolPool holds every offered tool plus tools that are not offered: an L3 tool of the MCP surface, the empty
// name, a case variant and a name with a NUL that would collide with the repeat key if keys were joined loosely.
var toolPool = []string{
	"search_catalog", "get_product", "get_cart", "get_order_status", "rank_delivery_options", "suggest_reorder",
	"propose_cart_line", "complete_checkout", "update_cart", "", "SEARCH_CATALOG", "get_cart\x00{}",
}

var argsPool = []string{"{}", `{"a":1}`, `{"a":2}`, "\x00{}"}

// predictAdmit is the envelope's rule order: not offered, then budget, then repeat.
func (h *envelopeHarness) predictAdmit(tool, args string) Refusal {
	if _, offered := offeredAuthority[tool]; !offered {
		return RefusedNotOffered
	}
	if h.used >= h.budget {
		return RefusedBudget
	}
	if h.seen[[2]string{tool, args}] {
		return RefusedRepeat
	}
	return Admitted
}

func (h *envelopeHarness) admit(t *rapid.T) {
	h.call(t, rapid.SampledFrom(toolPool).Draw(t, "tool"), rapid.SampledFrom(argsPool).Draw(t, "args"))
}

// again repeats the last call exactly (a model that asks the same thing twice).
func (h *envelopeHarness) again(t *rapid.T) {
	if h.last == [2]string{} {
		return
	}
	h.call(t, h.last[0], h.last[1])
}

func (h *envelopeHarness) call(t *rapid.T, tool, args string) {
	want := h.predictAdmit(tool, args)
	if got := h.e.Admit(tool, args); got != want {
		t.Fatalf("Admit(%q, %q) = %q, want %q (used %d of %d)", tool, args, got, want, h.used, h.budget)
	}
	h.last = [2]string{tool, args}
	h.cov.ran("admit:" + string(want))
	if want == Admitted {
		h.used++
		h.seen[[2]string{tool, args}] = true
	}
}

func (h *envelopeHarness) check(t *rapid.T) {
	if h.e.Used() != h.used || h.e.MaxCalls() != h.budget {
		t.Fatalf("Used=%d MaxCalls=%d, model says %d of %d", h.e.Used(), h.e.MaxCalls(), h.used, h.budget)
	}
	if h.used > h.budget {
		t.Fatalf("used %d of %d", h.used, h.budget)
	}
}

func (h *envelopeHarness) states() []string {
	if h.used == h.budget {
		return []string{"budget-spent"}
	}
	return nil
}

func runEnvelopeModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		configured := rapid.SampledFrom([]int{-1, 0, 1, 2, 3, 8}).Draw(t, "max")
		budget := configured
		if configured < 1 {
			budget = 8
		}
		h := &envelopeHarness{e: NewEnvelope(configured), budget: budget, seen: map[[2]string]bool{}, cov: cov}
		cov.repeat(t, map[string]func(*rapid.T){"admit": h.admit, "again": h.again}, h.check, h.states)
	})
}

// TestEnvelopeModelProp: a model-based test of the control envelope of one turn: a tool outside the closed
// catalogue is refused first, then a spent budget, then a repeat of the same tool with the same arguments; a
// refused call spends nothing and is not remembered; a budget of zero or less is 8.
func TestEnvelopeModelProp(t *testing.T) { runEnvelopeModel(t, nil) }

// TestEnvelopeModelPropCoverage: every answer of the envelope came up and the budget was spent.
func TestEnvelopeModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runEnvelopeModel(t, cov)
	cov.require(t, []string{"admit:", "admit:" + string(RefusedNotOffered), "admit:" + string(RefusedBudget),
		"admit:" + string(RefusedRepeat)}, "budget-spent")
}

// TestCatalogueAuthorityProp: the catalogue is exactly the seven tools of the ADR with their levels, in a stable
// order, as a copy; AuthorityOf agrees with it and knows no other name.
func TestCatalogueAuthorityProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		cat := Catalogue()
		if len(cat) != len(offeredAuthority) {
			t.Fatalf("catalogue %v", cat)
		}
		for _, tl := range cat {
			if offeredAuthority[tl.Name] != tl.Authority {
				t.Fatalf("%s at %s", tl.Name, tl.Authority)
			}
		}
		cat[0].Authority = "L3"
		if Catalogue()[0].Authority == "L3" {
			t.Fatal("Catalogue returns its own slice")
		}
		name := rapid.OneOf(rapid.SampledFrom(toolPool), rapid.String()).Draw(t, "name")
		auth, ok := AuthorityOf(name)
		want, offered := offeredAuthority[name]
		if ok != offered || auth != want {
			t.Fatalf("AuthorityOf(%q) = %q %v, want %q %v", name, auth, ok, want, offered)
		}
	})
}
