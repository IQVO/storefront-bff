package assistant

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"pgregory.net/rapid"
)

// basketModel is what a Basket must hold: the products in first-seen order (at most six, each id once) and the
// proposals in first-proposed order (at most four, each product once, the last proposal for a product winning).
type basketModel struct {
	products  []Product
	proposals []Proposal
}

// basketHarness drives one Basket against basketModel.
type basketHarness struct {
	b   Basket
	m   basketModel
	cov *modelCoverage
}

var basketIDs = []string{"a", "b", "c", "d", "e", "f", "g", "h"}

// reasonPool holds blank, multi-line and boundary-length reasons (200 and 201 runes after collapsing).
var reasonPool = []string{
	"", " \n\t ", "because", "  two   words\nnewline ", "\u00a0fits\u2003you\u00a0",
	strings.Repeat("é", 250), strings.Repeat("r", 200), " " + strings.Repeat("s", 201) + " ", strings.Repeat("w ", 120),
}

// modelReason is the reason as the basket must keep it: every run of white space is one blank, none at the ends,
// at most 200 runes.
func modelReason(s string) string {
	var out []rune
	pendingBlank := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			pendingBlank = len(out) > 0
			continue
		}
		if pendingBlank {
			out = append(out, ' ')
			pendingBlank = false
		}
		out = append(out, r)
	}
	if len(out) > MaxReasonRunes {
		out = out[:MaxReasonRunes]
	}
	return string(out)
}

func (h *basketHarness) addProduct(t *rapid.T) {
	p := Product{
		ID: rapid.SampledFrom(basketIDs).Draw(t, "id"), Title: rapid.SampledFrom([]string{"t", "kettle"}).Draw(t, "title"),
		PriceMinor: rapid.Int64Range(0, 3).Draw(t, "price"), Currency: "EUR", InStock: rapid.Bool().Draw(t, "stock"),
	}
	h.b.AddProduct(p)
	switch {
	case len(h.m.products) >= MaxProducts:
		h.cov.ran("add:full")
	case h.m.indexOfProduct(p.ID) >= 0:
		h.cov.ran("add:duplicate")
	default:
		h.m.products = append(h.m.products, p)
		h.cov.ran("add:kept")
	}
}

func (m *basketModel) indexOfProduct(id string) int {
	for i, p := range m.products {
		if p.ID == id {
			return i
		}
	}
	return -1
}

func (m *basketModel) indexOfProposal(id string) int {
	for i, p := range m.proposals {
		if p.ProductID == id {
			return i
		}
	}
	return -1
}

// predictPropose says what Propose must do: the outcome label and whether it is refused.
func (m *basketModel) predictPropose(p Proposal) (string, bool) {
	switch {
	case p.Quantity < 1 || p.Quantity > 99:
		return "propose:bad-quantity", true
	case modelReason(p.Reason) == "":
		return "propose:blank-reason", true
	case m.indexOfProposal(p.ProductID) >= 0:
		return "propose:replace", false
	case len(m.proposals) >= 4:
		return "propose:fifth-product", true
	}
	return "propose:new", false
}

func (h *basketHarness) propose(t *rapid.T) {
	p := Proposal{
		ProductID: rapid.SampledFrom(basketIDs).Draw(t, "id"), Title: rapid.SampledFrom([]string{"t", "mug"}).Draw(t, "title"),
		Quantity: rapid.OneOf(rapid.IntRange(1, 99), rapid.SampledFrom([]int{-1, 0, 1, 2, 98, 99, 100, 101})).Draw(t, "quantity"),
		Reason:   rapid.OneOf(rapid.SampledFrom(reasonPool), rapid.Just("fits")).Draw(t, "reason"),
	}
	outcome, refused := h.m.predictPropose(p)
	before := h.m.snapshot()
	err := h.b.Propose(p)
	h.cov.ran(outcome)
	var inv *InvalidError
	switch {
	case refused && !errors.As(err, &inv):
		t.Fatalf("Propose(%+v) = %v, want an *InvalidError (%s)", p, err, outcome)
	case refused:
		h.checkAgainst(t, before) // a refused proposal changes nothing
		return
	case err != nil:
		t.Fatalf("Propose(%+v) = %v, want accepted (%s)", p, err, outcome)
	}
	p.Reason = modelReason(p.Reason)
	if i := h.m.indexOfProposal(p.ProductID); i >= 0 {
		h.m.proposals[i] = p
	} else {
		h.m.proposals = append(h.m.proposals, p)
	}
}

func (m basketModel) snapshot() basketModel {
	return basketModel{products: append([]Product{}, m.products...), proposals: append([]Proposal{}, m.proposals...)}
}

// checkAgainst compares the basket with a model: both lists, never nil, as copies the caller may change.
func (h *basketHarness) checkAgainst(t *rapid.T, m basketModel) {
	products, proposals := h.b.Products(), h.b.Proposals()
	if products == nil || proposals == nil {
		t.Fatal("Products or Proposals returned nil")
	}
	if !reflect.DeepEqual(products, m.products) && (len(products) > 0 || len(m.products) > 0) {
		t.Fatalf("products %+v, model %+v", products, m.products)
	}
	if !reflect.DeepEqual(proposals, m.proposals) && (len(proposals) > 0 || len(m.proposals) > 0) {
		t.Fatalf("proposals %+v, model %+v", proposals, m.proposals)
	}
	if len(products) > 0 {
		products[0].ID = "changed-by-caller"
		if h.b.Products()[0].ID != m.products[0].ID {
			t.Fatal("Products returns the basket's own slice")
		}
	}
	if len(proposals) > 0 {
		proposals[0].Quantity = -7
		if h.b.Proposals()[0].Quantity != m.proposals[0].Quantity {
			t.Fatal("Proposals returns the basket's own slice")
		}
	}
}

func (h *basketHarness) check(t *rapid.T) { h.checkAgainst(t, h.m) }

func (h *basketHarness) states() []string {
	var s []string
	if len(h.m.products) == MaxProducts {
		s = append(s, "products-full")
	}
	if len(h.m.proposals) == MaxProposals {
		s = append(s, "proposals-full")
	}
	return s
}

func runBasketModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := &basketHarness{cov: cov}
		cov.repeat(t, map[string]func(*rapid.T){"addProduct": h.addProduct, "propose": h.propose}, h.check, h.states)
	})
}

// TestBasketModelProp: a model-based test of Basket. After any sequence of AddProduct and Propose calls the basket
// holds exactly what the model predicts: at most six products in first-seen order (a duplicate or a seventh is
// ignored) and at most four proposals in first-proposed order, the last one for a product winning, its reason
// collapsed to one line of at most 200 runes. A quantity off 1..99, a blank reason or a fifth product is refused
// with an *InvalidError and changes nothing. The returned slices are copies.
func TestBasketModelProp(t *testing.T) { runBasketModel(t, nil) }

// TestBasketModelPropCoverage: the generator runs every action and outcome and fills both lists.
func TestBasketModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runBasketModel(t, cov)
	cov.require(t, []string{"add:kept", "add:duplicate", "add:full", "propose:bad-quantity", "propose:blank-reason",
		"propose:replace", "propose:fifth-product", "propose:new"}, "products-full", "proposals-full")
}
