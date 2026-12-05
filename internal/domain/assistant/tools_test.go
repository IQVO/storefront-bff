package assistant

import (
	"math"
	"reflect"
	"testing"
)

func TestCatalogueIsTheL1AndL2ToolsOnly(t *testing.T) {
	want := []Tool{
		{"search_catalog", L1}, {"get_product", L1}, {"get_cart", L1}, {"get_order_status", L1},
		{"rank_delivery_options", L2}, {"suggest_reorder", L2}, {"propose_cart_line", L2},
	}
	got := Catalogue()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalogue = %v", got)
	}
	got[0].Name = "changed"
	if Catalogue()[0].Name != "search_catalog" {
		t.Fatal("Catalogue must return a copy")
	}
}

func TestAuthorityOf(t *testing.T) {
	for name, want := range map[string]Authority{"search_catalog": L1, "suggest_reorder": L2, "propose_cart_line": L2} {
		if got, ok := AuthorityOf(name); !ok || got != want {
			t.Errorf("AuthorityOf(%q) = %q, %v", name, got, ok)
		}
	}
	for _, name := range []string{"create_cart", "update_cart", "prepare_checkout", "", "SEARCH_CATALOG"} {
		if got, ok := AuthorityOf(name); ok || got != "" {
			t.Errorf("AuthorityOf(%q) = %q, %v; want not offered", name, got, ok)
		}
	}
}

func TestEnvelopeBudgetRepeatAndUnknownTools(t *testing.T) {
	e := NewEnvelope(2)
	if e.MaxCalls() != 2 {
		t.Fatalf("max = %d", e.MaxCalls())
	}
	steps := []struct {
		tool, args string
		want       Refusal
		used       int
	}{
		{"update_cart", "{}", RefusedNotOffered, 0},
		{"search_catalog", `{"query":"kettle"}`, Admitted, 1},
		{"search_catalog", `{"query":"kettle"}`, RefusedRepeat, 1},
		{"get_product", `{"query":"kettle"}`, Admitted, 2},
		{"get_cart", "{}", RefusedBudget, 2},
		{"get_product", `{"query":"kettle"}`, RefusedBudget, 2},
	}
	for i, s := range steps {
		if got := e.Admit(s.tool, s.args); got != s.want || e.Used() != s.used {
			t.Fatalf("step %d: Admit(%s) = %q used %d, want %q used %d", i, s.tool, got, e.Used(), s.want, s.used)
		}
	}
}

func TestEnvelopeRepeatKeySeparatesToolAndArguments(t *testing.T) {
	e := NewEnvelope(8)
	// "a"+"b" must not collide with "ab"+"" through a naive concatenation.
	if e.Admit("get_cart", `{"x":1}`) != Admitted || e.Admit("get_cart", `{"x":2}`) != Admitted {
		t.Fatal("different arguments must both be admitted")
	}
}

func TestNewEnvelopeDefaultsTheBudget(t *testing.T) {
	for _, n := range []int{0, -1} {
		if got := NewEnvelope(n).MaxCalls(); got != DefaultMaxToolCalls {
			t.Errorf("NewEnvelope(%d).MaxCalls() = %d", n, got)
		}
	}
	if got := NewEnvelope(1).MaxCalls(); got != 1 {
		t.Errorf("NewEnvelope(1).MaxCalls() = %d", got)
	}
}

func TestCanonicalArgs(t *testing.T) {
	a := CanonicalArgs(map[string]any{"b": 1, "a": "x"})
	b := CanonicalArgs(map[string]any{"a": "x", "b": 1})
	if a != b || a != `{"a":"x","b":1}` {
		t.Fatalf("canonical forms %s / %s", a, b)
	}
	if CanonicalArgs(nil) != "{}" || CanonicalArgs(map[string]any{}) != "{}" {
		t.Fatal("no arguments must be {}")
	}
	if got := CanonicalArgs(map[string]any{"x": math.Inf(1)}); got != "{}" {
		t.Fatalf("unencodable arguments = %s", got)
	}
}
