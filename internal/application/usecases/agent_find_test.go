package usecases

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const searchTwo = `{"items":[` +
	`{"catalogItemId":"p1","title":"Kettle","categoryId":"cat-1","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true,"costCenter":"hidden"},` +
	`{"catalogItemId":"p2","title":"Mug","effectivePrice":{"amountMinor":500,"currency":"USD"},"inStock":false,"purchasable":true}],"facets":[],"nextCursor":"c-2"}`

func findFake() *fakeUp {
	return newFake().on("GET /products", 200, searchTwo).
		on("GET /products/p1", 200, productJSON).on("GET /products/p2", 200, product2).
		on("POST /delivery-estimates", 200, estimateJSON)
}

func TestFindProductsWithDeliverySearchesThenEstimatesEveryHitForTheCoarseDestination(t *testing.T) {
	f := findFake()
	got, err := newGateway(f).FindProductsWithDelivery(context.Background(), FindParams{Query: "kettle", PostalCode: "78701-1234", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.DestinationPostalPrefix != "787" || len(got.Products) != 2 {
		t.Fatalf("result = %+v", got)
	}
	assertKettle(t, got.Products[0])
	search := f.calls[0]
	if search.Path != "/products" || search.Query.Get("q") != "kettle" || search.Query.Get("limit") != "2" || search.Method != "GET" {
		t.Fatalf("search call = %+v", search)
	}
	for _, c := range f.calls {
		if c.IdempotencyKey != "" || strings.Contains(string(c.Body), "1234") || c.Service == composition.ShoppingCart || c.Service == composition.Checkout {
			t.Fatalf("call %+v carries a key, the fine postal code or reaches a cart/checkout", c)
		}
	}
}

func assertKettle(t *testing.T, p views.ProductWithDelivery) {
	t.Helper()
	if p.CatalogItemID != "p1" || p.Title != "Kettle" || p.CategoryID != "cat-1" || p.EffectivePrice.AmountMinor != 1999 || !p.InStock || !p.Purchasable {
		t.Fatalf("first product = %+v", p)
	}
	if p.Delivery == nil || p.Delivery.DestinationPostalPrefix != "787" || len(p.Delivery.Options) != 1 || p.Delivery.Options[0].Tier != "NEXT_DAY" {
		t.Fatalf("first delivery = %+v", p.Delivery)
	}
}

func TestFindProductsWithDeliveryKeepsTheSearchOrderAndIsDeterministic(t *testing.T) {
	a, errA := newGateway(findFake()).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"})
	b, errB := newGateway(findFake()).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"})
	if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("runs differ: %+v vs %+v (%v %v)", a, b, errA, errB)
	}
	if a.Products[0].CatalogItemID != "p1" || a.Products[1].CatalogItemID != "p2" {
		t.Fatalf("order = %+v", a.Products)
	}
}

func TestFindProductsWithDeliveryDefaultsTheLimit(t *testing.T) {
	f := findFake()
	if _, err := newGateway(f).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"}); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[0].Query.Get("limit"); got != "5" {
		t.Fatalf("default limit = %q, want 5", got)
	}
	f = findFake()
	if _, err := newGateway(f).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787", Limit: MaxFindLimit}); err != nil {
		t.Fatalf("limit %d refused: %v", MaxFindLimit, err)
	}
}

func TestFindProductsWithDeliveryDropsWhatItDoesNotName(t *testing.T) {
	got, err := newGateway(findFake()).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"})
	if err != nil {
		t.Fatal(err)
	}
	if s := mustJSON(t, got); strings.Contains(s, "hidden") || strings.Contains(s, "costCenter") || strings.Contains(s, "internalCost") {
		t.Fatalf("result leaks upstream fields: %s", s)
	}
}

func TestFindProductsWithDeliveryDegradesOneProductsEstimateToAMessage(t *testing.T) {
	for name, f := range map[string]*fakeUp{
		"detail refused":  findFake().on("GET /products/p2", 404, `{"type":"/problems/not-found"}`),
		"detail timeout":  findFake().fail("GET /products/p2", context.DeadlineExceeded),
		"detail down":     findFake().fail("GET /products/p2", errors.New("down")),
		"detail malform":  findFake().on("GET /products/p2", 200, `{}`),
		"estimate failed": findFake().fail("POST /delivery-estimates", context.DeadlineExceeded),
	} {
		got, err := newGateway(f).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"})
		if err != nil || len(got.Products) != 2 {
			t.Errorf("%s: err = %v products = %d", name, err, len(got.Products))
			continue
		}
		last := got.Products[1]
		if last.Delivery != nil || len(last.Messages) != 1 || last.Messages[0].Code != "delivery-estimate-unavailable" || last.Messages[0].Type != composition.MessageWarning {
			t.Errorf("%s: second product = %+v", name, last)
		}
		if last.CatalogItemID != "p2" || last.Title != "Mug" {
			t.Errorf("%s: the search data of the product was lost: %+v", name, last)
		}
	}
}

func TestFindProductsWithDeliveryProductsWithoutProblemsHaveNoMessagesButTheListIsNotNil(t *testing.T) {
	got, err := newGateway(findFake()).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"})
	if err != nil || got.Products[0].Messages == nil || len(got.Products[0].Messages) != 0 || got.Messages == nil {
		t.Fatalf("got = %+v err = %v", got, err)
	}
}

func TestFindProductsWithDeliveryNoHitsIsAnEmptyListNotAnError(t *testing.T) {
	f := newFake().on("GET /products", 200, `{"items":[],"facets":[]}`)
	got, err := newGateway(f).FindProductsWithDelivery(context.Background(), FindParams{Query: "zzz", PostalCode: "787"})
	if err != nil || got.Products == nil || len(got.Products) != 0 || got.DestinationPostalPrefix != "787" {
		t.Fatalf("got = %+v err = %v", got, err)
	}
}

func TestFindProductsWithDeliveryRefusesBadArgumentsBeforeAnyCall(t *testing.T) {
	cases := map[string]FindParams{
		"no query":         {PostalCode: "787"},
		"blank query":      {Query: "   ", PostalCode: "787"},
		"no postal code":   {Query: "k"},
		"short postal":     {Query: "k", PostalCode: "78"},
		"negative limit":   {Query: "k", PostalCode: "787", Limit: -1},
		"limit over max":   {Query: "k", PostalCode: "787", Limit: MaxFindLimit + 1},
		"query too long":   {Query: strings.Repeat("a", 201), PostalCode: "787"},
		"postal with only": {Query: "k", PostalCode: "--- ---"},
	}
	for name, p := range cases {
		f := findFake()
		if _, err := newGateway(f).FindProductsWithDelivery(context.Background(), p); !errors.Is(err, composition.ErrInvalid) || len(f.calls) != 0 {
			t.Errorf("%s: err = %v calls = %v", name, err, f.keys())
		}
	}
}

func TestFindProductsWithDeliveryFailures(t *testing.T) {
	var r *RefusalError
	if _, err := newGateway(findFake().on("GET /products", 422, problem)).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"}); !errors.As(err, &r) || r.Slug != "validation-failed" {
		t.Fatalf("search refusal err = %v", err)
	}
	if _, err := newGateway(findFake().fail("GET /products", context.DeadlineExceeded)).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"}); !errors.Is(err, composition.ErrUpstreamTimeout) {
		t.Fatalf("search timeout err = %v", err)
	}
	if _, err := newGateway(findFake().fail("GET /products/p1", context.Canceled)).FindProductsWithDelivery(context.Background(), FindParams{Query: "k", PostalCode: "787"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
}
