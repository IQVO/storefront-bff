package assistant

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestBasketProductsAreDedupedAndBounded(t *testing.T) {
	var b Basket
	if got := b.Products(); got == nil || len(got) != 0 {
		t.Fatalf("empty basket products = %#v", got)
	}
	b.AddProduct(Product{ID: "p1", Title: "first"})
	b.AddProduct(Product{ID: "p1", Title: "again"})
	for i := 2; i <= 8; i++ {
		b.AddProduct(Product{ID: "p" + strconv.Itoa(i)})
	}
	got := b.Products()
	if len(got) != MaxProducts || got[0].Title != "first" || got[5].ID != "p6" {
		t.Fatalf("products = %+v", got)
	}
	got[0].Title = "changed"
	if b.Products()[0].Title != "first" {
		t.Fatal("Products must return a copy")
	}
}

func TestBasketProposals(t *testing.T) {
	var b Basket
	if got := b.Proposals(); got == nil || len(got) != 0 {
		t.Fatalf("empty proposals = %#v", got)
	}
	for _, q := range []int{MinQuantity, MaxQuantity} {
		if err := b.Propose(Proposal{ProductID: "p" + strconv.Itoa(q), Quantity: q, Reason: "  fits \n your   need "}); err != nil {
			t.Fatalf("quantity %d: %v", q, err)
		}
	}
	if got := b.Proposals()[0].Reason; got != "fits your need" {
		t.Fatalf("reason = %q", got)
	}
	if err := b.Propose(Proposal{ProductID: "p1", Quantity: 3, Reason: "more"}); err != nil {
		t.Fatal(err)
	}
	if got := b.Proposals(); len(got) != 2 || got[0].Quantity != 3 || got[0].Reason != "more" {
		t.Fatalf("a second proposal for p1 must replace the first: %+v", got)
	}
	_ = b.Propose(Proposal{ProductID: "p3", Quantity: 1, Reason: "r"})
	_ = b.Propose(Proposal{ProductID: "p4", Quantity: 1, Reason: "r"})
	if err := b.Propose(Proposal{ProductID: "p4", Quantity: 2, Reason: "r"}); err != nil {
		t.Fatalf("replacing in a full basket: %v", err)
	}
	expectInvalid(t, b.Propose(Proposal{ProductID: "p5", Quantity: 1, Reason: "r"}), "a turn may propose at most 4 products")
}

func TestBasketRefusesBadProposals(t *testing.T) {
	var b Basket
	for _, c := range []struct {
		p    Proposal
		want string
	}{
		{Proposal{ProductID: "p", Quantity: 0, Reason: "r"}, "quantity must be between 1 and 99"},
		{Proposal{ProductID: "p", Quantity: 100, Reason: "r"}, "quantity must be between 1 and 99"},
		{Proposal{ProductID: "p", Quantity: 1, Reason: " \n "}, "reason must not be blank"},
	} {
		expectInvalid(t, b.Propose(c.p), c.want)
	}
	if len(b.Proposals()) != 0 {
		t.Fatal("a refused proposal was kept")
	}
}

func TestBasketCutsLongReasons(t *testing.T) {
	var b Basket
	if err := b.Propose(Proposal{ProductID: "p", Quantity: 1, Reason: strings.Repeat("é", MaxReasonRunes+5)}); err != nil {
		t.Fatal(err)
	}
	if got := b.Proposals()[0].Reason; got != strings.Repeat("é", MaxReasonRunes) {
		t.Fatalf("reason has %d runes", len([]rune(got)))
	}
	exact := strings.Repeat("a", MaxReasonRunes)
	_ = b.Propose(Proposal{ProductID: "q", Quantity: 1, Reason: exact})
	if got := b.Proposals()[1].Reason; got != exact {
		t.Fatalf("a 200-character reason was changed: %d", len(got))
	}
}

func expectInvalid(t *testing.T, err error, detail string) {
	t.Helper()
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Detail != detail {
		t.Fatalf("error = %v, want detail %q", err, detail)
	}
}

func TestChooseHandoff(t *testing.T) {
	for _, c := range []struct {
		ready, proposals bool
		want             Handoff
		ok               bool
	}{
		{true, true, Handoff{Kind: HandoffCheckout, Path: "/checkout"}, true},
		{true, false, Handoff{Kind: HandoffCheckout, Path: "/checkout"}, true},
		{false, true, Handoff{Kind: HandoffViewCart, Path: "/cart"}, true},
		{false, false, Handoff{}, false},
	} {
		got, ok := ChooseHandoff(c.ready, c.proposals)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ChooseHandoff(%v, %v) = %+v %v", c.ready, c.proposals, got, ok)
		}
	}
}
