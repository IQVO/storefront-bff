package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const (
	reorderOrder = `{"orderId":"ord-1","shopperId":"shopper-secret","status":"DELIVERED","destinationPostalPrefix":"787","shipTo":{"line1":"1 Main St"},` +
		`"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2},{"lineNo":2,"catalogItemId":"p2","quantity":1},{"lineNo":3,"catalogItemId":"p1","quantity":1}],"groups":[]}`
	product1 = `{"catalogItemId":"p1","title":"Kettle","inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"},"listPrice":{"amountMinor":1999,"currency":"USD"}}`
	product2 = `{"catalogItemId":"p2","title":"Mug","inStock":false,"purchasable":true,"effectivePrice":{"amountMinor":500,"currency":"USD"},"listPrice":{"amountMinor":700,"currency":"USD"}}`
)

func reorderFake() *fakeUp {
	return newFake().on("GET /orders/ord-1", 200, reorderOrder).on("GET /orders/ord-1/tracking", 404, `{}`).
		on("GET /products/p1", 200, product1).on("GET /products/p2", 200, product2)
}

func TestSuggestReorderChecksEveryLineAgainstTheCurrentProduct(t *testing.T) {
	f := reorderFake()
	got, err := newGateway(f).SuggestReorder(context.Background(), "ord-1")
	if err != nil {
		t.Fatal(err)
	}
	p1, p2 := views.Money{AmountMinor: 1999, Currency: "USD"}, views.Money{AmountMinor: 500, Currency: "USD"}
	list2 := views.Money{AmountMinor: 700, Currency: "USD"}
	want := views.ReorderSuggestion{
		OrderID: "ord-1",
		Lines: []views.ReorderLine{
			{CatalogItemID: "p1", Title: "Kettle", Quantity: 3, Available: true, EffectivePrice: &p1, ListPrice: &p1},
			{CatalogItemID: "p2", Title: "Mug", Quantity: 1, Available: false, UnavailableReason: composition.ReasonOutOfStock, CurrentPriceChanged: true, EffectivePrice: &p2, ListPrice: &list2},
		},
		Messages: []views.Message{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("suggestion = %+v\nwant %+v", got, want)
	}
}

// It suggests; it never writes. Only reads of the order, its tracking and the
// products are made, and nothing is keyed.
func TestSuggestReorderMakesOnlyReadsAndNoCart(t *testing.T) {
	f := reorderFake()
	if _, err := newGateway(f).SuggestReorder(context.Background(), "ord-1"); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if c.Method != "GET" || c.IdempotencyKey != "" || c.Service == composition.ShoppingCart || c.Service == composition.Checkout {
			t.Fatalf("call %+v is not a plain read of the order or the catalog", c)
		}
	}
}

func TestSuggestReorderIsDeterministic(t *testing.T) {
	a, errA := newGateway(reorderFake()).SuggestReorder(context.Background(), "ord-1")
	b, errB := newGateway(reorderFake()).SuggestReorder(context.Background(), "ord-1")
	if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("two runs differ: %+v vs %+v (%v, %v)", a, b, errA, errB)
	}
}

func TestSuggestReorderDropsTheShopperAndTheAddress(t *testing.T) {
	got, err := newGateway(reorderFake()).SuggestReorder(context.Background(), "ord-1")
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.ToLower(mustJSON(t, got)); strings.Contains(s, "shopper") || strings.Contains(s, "main st") || strings.Contains(s, "ship") {
		t.Fatalf("suggestion leaks order data: %s", s)
	}
}

func TestSuggestReorderAProductThatIsGoneIsUnavailableNotAnError(t *testing.T) {
	f := reorderFake().on("GET /products/p2", 404, `{"type":"/problems/not-found","title":"No product"}`)
	got, err := newGateway(f).SuggestReorder(context.Background(), "ord-1")
	if err != nil {
		t.Fatal(err)
	}
	l := got.Lines[1]
	if l.CatalogItemID != "p2" || l.Available || l.UnavailableReason != composition.ReasonProductNotFound || l.EffectivePrice != nil || l.CurrentPriceChanged || l.Quantity != 1 {
		t.Fatalf("line = %+v", l)
	}
	if !got.Lines[0].Available {
		t.Fatalf("the other line must stay available: %+v", got.Lines[0])
	}
}

func TestSuggestReorderCapsAndTruncatesWithMessages(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"orderId":"ord-big","status":"DELIVERED","lines":[{"lineNo":1,"catalogItemId":"p1","quantity":80},{"lineNo":2,"catalogItemId":"p1","quantity":80}`)
	f := newFake().on("GET /products/p1", 200, product1)
	for i := range composition.MaxCartLines {
		id := "q" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + string(rune('a'+i/26))
		sb.WriteString(`,{"lineNo":9,"catalogItemId":"` + id + `","quantity":1}`)
		f.on("GET /products/"+id, 200, `{"catalogItemId":"`+id+`","title":"T","inStock":true,"purchasable":true}`)
	}
	sb.WriteString(`],"groups":[]}`)
	f.on("GET /orders/ord-big", 200, sb.String())
	got, err := newGateway(f).SuggestReorder(context.Background(), "ord-big")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != composition.MaxCartLines || got.Lines[0].Quantity != composition.MaxLineQuantity {
		t.Fatalf("lines %d first %+v", len(got.Lines), got.Lines[0])
	}
	codes := []string{}
	for _, m := range got.Messages {
		codes = append(codes, m.Code)
		if m.Type != composition.MessageWarning {
			t.Fatalf("message %+v is not a warning", m)
		}
	}
	if !reflect.DeepEqual(codes, []string{"reorder-quantity-capped", "reorder-lines-truncated"}) {
		t.Fatalf("messages = %v", codes)
	}
}

func TestSuggestReorderOfAnOrderWithNoLines(t *testing.T) {
	f := newFake().on("GET /orders/ord-2", 200, `{"orderId":"ord-2","status":"CANCELLED","lines":[],"groups":[]}`)
	got, err := newGateway(f).SuggestReorder(context.Background(), "ord-2")
	if err != nil || got.Lines == nil || len(got.Lines) != 0 || got.Messages == nil {
		t.Fatalf("suggestion = %+v err = %v", got, err)
	}
}

func TestSuggestReorderFailures(t *testing.T) {
	g := newGateway(newFake())
	if _, err := g.SuggestReorder(context.Background(), "a/b"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatalf("bad id err = %v", err)
	}
	var r *RefusalError
	if _, err := newGateway(newFake().on("GET /orders/ord-1", 404, `{"type":"/problems/not-found","title":"No order"}`)).SuggestReorder(context.Background(), "ord-1"); !errors.As(err, &r) || r.Slug != "not-found" {
		t.Fatalf("unknown order err = %v", err)
	}
	// A catalog that cannot answer is not "unavailable": the caller must not be told
	// that a product is gone when it merely could not be read.
	f := reorderFake().fail("GET /products/p2", context.DeadlineExceeded)
	if _, err := newGateway(f).SuggestReorder(context.Background(), "ord-1"); !errors.Is(err, composition.ErrUpstreamTimeout) {
		t.Fatalf("timeout err = %v", err)
	}
	f = reorderFake().on("GET /products/p1", 500, `{"type":"/problems/boom"}`)
	if _, err := newGateway(f).SuggestReorder(context.Background(), "ord-1"); !errors.As(err, &r) || r.Slug != "boom" {
		t.Fatalf("5xx err = %v", err)
	}
	f = reorderFake().on("GET /products/p1", 200, `{}`)
	if _, err := newGateway(f).SuggestReorder(context.Background(), "ord-1"); !errors.Is(err, composition.ErrUpstreamUnavailable) {
		t.Fatalf("malformed err = %v", err)
	}
}

// The first failing line in order line order wins, whichever read finished first.
func TestSuggestReorderReportsTheFirstFailureInLineOrder(t *testing.T) {
	f := reorderFake().on("GET /products/p1", 500, `{"type":"/problems/first"}`).on("GET /products/p2", 500, `{"type":"/problems/second"}`)
	var r *RefusalError
	if _, err := newGateway(f).SuggestReorder(context.Background(), "ord-1"); !errors.As(err, &r) || r.Slug != "first" {
		t.Fatalf("err = %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
