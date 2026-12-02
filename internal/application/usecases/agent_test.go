package usecases

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

const (
	cartOpenEmpty = `{"cartId":"c1","shopperId":"shopper-secret","state":"OPEN","lines":[],"destinationPostalPrefix":null,"selections":[],"estimate":{"currency":"USD","itemsMinor":0,"deliveryMinor":0,"taxMinor":0,"totalMinor":0,"estimateComplete":false},"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":1}`
	cartWithLines = `{"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1},{"catalogItemId":"p2","quantity":2}],"destinationPostalPrefix":"787","selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":3}`
	cartQuoted    = `{"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":2}],"destinationPostalPrefix":"787","selections":[],` +
		`"deliveryQuote":{"quotedAt":"2026-12-02T10:00:00Z","unavailableTiers":[],"unavailable":[],"groups":[{"groupNo":1,"lineNos":[1],"offers":[` +
		`{"offerId":"of-std","groupNo":1,"tier":"STANDARD","deliverByEarliest":"2026-12-05","deliverByLatest":"2026-12-07","expiresAt":"2026-12-02T18:00:00Z"},` +
		`{"offerId":"of-nd","groupNo":1,"tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"2026-12-02T18:00:00Z","capacityBand":"TIGHT"},` +
		`{"offerId":"of-old","groupNo":1,"tier":"SAME_DAY","deliverByEarliest":"2026-12-02","deliverByLatest":"2026-12-02","expiresAt":"2026-12-02T09:00:00Z"}]}]},` +
		`"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":false},"version":5}`
	cartReady = `{"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":2}],"destinationPostalPrefix":"787","selections":[{"groupNo":1,"offerId":"of-nd"}],` +
		`"deliveryQuote":{"quotedAt":"2026-12-02T10:00:00Z","groups":[{"groupNo":1,"lineNos":[1],"offers":[{"offerId":"of-nd","groupNo":1,"tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"2026-12-02T18:00:00Z"}]}]},` +
		`"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true},"version":7}`
	schedule = `{"tiers":[{"tier":"NEXT_DAY","charge":{"amountMinor":599,"currency":"USD"}},{"tier":"STANDARD","charge":{"amountMinor":0,"currency":"USD"},"freeOver":{"amountMinor":3500,"currency":"USD"}}]}`
	problem  = `{"type":"/problems/validation-failed","title":"Validation failed","status":422,"detail":"quantity must be between 1 and 99"}`
)

var key = Actor{IdempotencyKey: "agent-key-1"}

func gatewayAt(f *fakeUp, now string) *Gateway {
	g := newGateway(f)
	t, _ := time.Parse(time.RFC3339, now)
	g.now = func() time.Time { return t }
	return g
}

func TestRefusalOf(t *testing.T) {
	cases := []struct {
		name string
		body string
		want RefusalError
	}{
		{"problem document", problem, RefusalError{Status: 422, Slug: "validation-failed", Title: "Validation failed", Detail: "quantity must be between 1 and 99"}},
		{"not a problem", `<html>oops</html>`, RefusalError{Status: 422, Slug: "upstream-422"}},
		{"slug with spaces", `{"type":"not a slug"}`, RefusalError{Status: 422, Slug: "upstream-422"}},
		{"slug with a scheme", `{"type":"https://x.example/problems/stock-out","title":"Out"}`, RefusalError{Status: 422, Slug: "stock-out", Title: "Out"}},
		{"long detail is cut and lines joined", `{"type":"/p/x","detail":"` + strings.Repeat("a", 300) + `\nsecond"}`, RefusalError{Status: 422, Slug: "x", Detail: strings.Repeat("a", 200)}},
		{"bare type", `{"type":"conflict"}`, RefusalError{Status: 422, Slug: "conflict"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := refusalOf(composition.Reply{Status: 422, Body: []byte(c.body)})
			if *got != c.want {
				t.Fatalf("got %+v, want %+v", *got, c.want)
			}
		})
	}
	if got := refusalOf(composition.Reply{Status: 409, Body: []byte(`{"type":"/problems/a-very-long-slug-that-goes-on-and-on-and-on-and-on-and-on-and-on-and-on-and-on"}`)}); got.Slug != "upstream-409" {
		t.Fatalf("slug = %q", got.Slug)
	}
	if (&RefusalError{Slug: "s", Title: "T"}).Error() != "s: T" || (&RefusalError{Slug: "s", Title: "T", Detail: "D"}).Error() != "s: D" {
		t.Fatal("Refusal.Error")
	}
}

func TestSearchCatalogRelaysFiltersAndProjects(t *testing.T) {
	f := newFake().on("GET /products", 200, `{"items":[{"catalogItemId":"p1","title":"Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true,"sellerId":"secret"}],"facets":[],"nextCursor":"c-2"}`)
	inStock, pmin, pmax := true, int64(100), int64(5000)
	res, err := newGateway(f).SearchCatalog(context.Background(), SearchParams{Query: "kettle", CategoryID: "cat-1", InStock: &inStock, PriceMin: &pmin, PriceMax: &pmax, Sort: "price", Limit: 10, Cursor: "c-1"})
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"q": {"kettle"}, "categoryId": {"cat-1"}, "inStock": {"true"}, "priceMin": {"100"}, "priceMax": {"5000"}, "sort": {"price"}, "limit": {"10"}, "cursor": {"c-1"}}
	if got := f.last().Query; !reflect.DeepEqual(got, want) {
		t.Fatalf("query = %v, want %v", got, want)
	}
	if len(res.Items) != 1 || res.Items[0].CatalogItemID != "p1" || res.Items[0].EffectivePrice.AmountMinor != 1999 || res.NextCursor != "c-2" {
		t.Fatalf("result = %+v", res)
	}
}

func TestSearchCatalogRefusesBadInputBeforeAnyCall(t *testing.T) {
	neg := int64(-1)
	cases := map[string]SearchParams{
		"long query":     {Query: strings.Repeat("a", 201)},
		"nul in query":   {Query: "a\x00b"},
		"limit too big":  {Limit: 51},
		"limit negative": {Limit: -1},
		"negative price": {PriceMin: &neg},
		"negative max":   {PriceMax: &neg},
		"long category":  {CategoryID: strings.Repeat("c", 129)},
		"long sort":      {Sort: strings.Repeat("s", 33)},
		"long cursor":    {Cursor: strings.Repeat("c", 513)},
	}
	for name, p := range cases {
		f := newFake()
		_, err := newGateway(f).SearchCatalog(context.Background(), p)
		if !errors.Is(err, composition.ErrInvalid) || len(f.calls) != 0 {
			t.Errorf("%s: err = %v, calls = %d", name, err, len(f.calls))
		}
	}
}

func TestSearchCatalogFailures(t *testing.T) {
	f := newFake().on("GET /products", 400, `{"type":"/problems/unknown-query-parameter","title":"Unknown"}`)
	_, err := newGateway(f).SearchCatalog(context.Background(), SearchParams{})
	var r *RefusalError
	if !errors.As(err, &r) || r.Slug != "unknown-query-parameter" {
		t.Fatalf("err = %v", err)
	}
	f = newFake().on("GET /products", 200, `not json`)
	if _, err := newGateway(f).SearchCatalog(context.Background(), SearchParams{}); !errors.Is(err, composition.ErrUpstreamUnavailable) {
		t.Fatalf("malformed err = %v", err)
	}
	f = newFake().fail("GET /products", context.DeadlineExceeded)
	if _, err := newGateway(f).SearchCatalog(context.Background(), SearchParams{}); !errors.Is(err, composition.ErrUpstreamTimeout) {
		t.Fatalf("timeout err = %v", err)
	}
}

const productJSON = `{"catalogItemId":"p1","title":"Kettle","hazmat":false,"fragile":true,"inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"},"listPrice":{"amountMinor":2499,"currency":"USD"},"internalCost":5}`
const estimateJSON = `{"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"},"basis":"SCHEDULED","confidence":0.94,"capacityBand":"TIGHT"}],"constraints":[{"tier":"SAME_DAY","code":"PAST_ORDER_DEADLINE"}]}]}`

func TestProductForDestination(t *testing.T) {
	f := newFake().on("GET /products/p1", 200, productJSON).on("POST /delivery-estimates", 200, estimateJSON)
	d, err := newGateway(f).ProductForDestination(context.Background(), "p1", "78701-1234")
	if err != nil {
		t.Fatal(err)
	}
	if d.Product.EffectivePrice.AmountMinor != 1999 || d.Product.ListPrice.AmountMinor != 2499 || !d.Product.Fragile {
		t.Fatalf("product = %+v", d.Product)
	}
	if d.Delivery == nil || d.Delivery.DestinationPostalPrefix != "787" || len(d.Delivery.Options) != 1 || d.Delivery.Options[0].WindowStart != "2026-12-03T14:00:00Z" ||
		d.Delivery.Options[0].CapacityBand != "TIGHT" || len(d.Delivery.Constraints) != 1 || len(d.Messages) != 0 {
		t.Fatalf("delivery = %+v messages = %+v", d.Delivery, d.Messages)
	}
}

// The estimate is a query: no key, only the three-character prefix, one unit.
func TestProductForDestinationAsksAnAdvisoryEstimateForTheCoarseDestination(t *testing.T) {
	f := newFake().on("GET /products/p1", 200, productJSON).on("POST /delivery-estimates", 200, estimateJSON)
	if _, err := newGateway(f).ProductForDestination(context.Background(), "p1", "78701-1234"); err != nil {
		t.Fatal(err)
	}
	est := f.last()
	if est.Path != "/delivery-estimates" || est.IdempotencyKey != "" {
		t.Fatalf("estimate call = %+v", est)
	}
	if !strings.Contains(string(est.Body), `"destinationPostalPrefix":"787"`) || !strings.Contains(string(est.Body), `"quantity":1`) || strings.Contains(string(est.Body), "1234") {
		t.Fatalf("estimate body = %s", est.Body)
	}
}

func TestProductForDestinationWithoutDestinationAsksNoEstimate(t *testing.T) {
	f := newFake().on("GET /products/p1", 200, productJSON)
	d, err := newGateway(f).ProductForDestination(context.Background(), "p1", "")
	if err != nil || d.Delivery != nil || len(f.calls) != 1 || d.Messages == nil {
		t.Fatalf("d = %+v err = %v calls = %v", d, err, f.keys())
	}
}

func TestProductForDestinationSurvivesAnEstimateFailure(t *testing.T) {
	cases := map[string]*fakeUp{
		"refused":   newFake().on("GET /products/p1", 200, productJSON).on("POST /delivery-estimates", 422, problem),
		"timeout":   newFake().on("GET /products/p1", 200, productJSON).fail("POST /delivery-estimates", context.DeadlineExceeded),
		"transport": newFake().on("GET /products/p1", 200, productJSON).fail("POST /delivery-estimates", errors.New("refused")),
		"malformed": newFake().on("GET /products/p1", 200, productJSON).on("POST /delivery-estimates", 200, `{"estimates":[]}`),
	}
	for name, f := range cases {
		d, err := newGateway(f).ProductForDestination(context.Background(), "p1", "787")
		if err != nil || d.Delivery != nil || len(d.Messages) != 1 || d.Messages[0].Code != "delivery-estimate-unavailable" || d.Messages[0].Type != composition.MessageWarning {
			t.Errorf("%s: d = %+v err = %v", name, d, err)
		}
		if d.Product.CatalogItemID != "p1" {
			t.Errorf("%s: product lost", name)
		}
	}
	f := newFake().on("GET /products/p1", 200, productJSON).fail("POST /delivery-estimates", context.Canceled)
	if _, err := newGateway(f).ProductForDestination(context.Background(), "p1", "787"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
}

func TestProductForDestinationFailures(t *testing.T) {
	g := newGateway(newFake())
	for name, args := range map[string][2]string{"bad id": {"a/b", "787"}, "short code": {"p1", "78"}} {
		if _, err := g.ProductForDestination(context.Background(), args[0], args[1]); !errors.Is(err, composition.ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	f := newFake().on("GET /products/p1", 404, `{"type":"/problems/not-found","title":"No"}`)
	var r *RefusalError
	if _, err := newGateway(f).ProductForDestination(context.Background(), "p1", "787"); !errors.As(err, &r) || r.Slug != "not-found" {
		t.Fatalf("404 err = %v", err)
	}
	f = newFake().on("GET /products/p1", 200, `{}`)
	if _, err := newGateway(f).ProductForDestination(context.Background(), "p1", ""); !errors.Is(err, composition.ErrUpstreamUnavailable) {
		t.Fatalf("malformed err = %v", err)
	}
	f = newFake().fail("GET /products/p1", errors.New("down"))
	if _, err := newGateway(f).ProductForDestination(context.Background(), "p1", ""); !errors.Is(err, composition.ErrUpstreamUnavailable) {
		t.Fatalf("transport err = %v", err)
	}
}

func TestReadCartDropsTheShopper(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartOpenEmpty)
	c, err := newGateway(f).ReadCart(context.Background(), "c1")
	if err != nil || c.CartID != "c1" || c.State != "OPEN" || c.Lines == nil || c.Selections == nil || c.DeliveryGroups == nil || c.DestinationPostalPrefix != "" {
		t.Fatalf("cart = %+v err = %v", c, err)
	}
	for _, bad := range []struct {
		id, body string
		status   int
	}{{"c1", `{"state":"OPEN"}`, 200}, {"c1", `nope`, 200}} {
		f = newFake().on("GET /carts/"+bad.id, bad.status, bad.body)
		if _, err := newGateway(f).ReadCart(context.Background(), bad.id); !errors.Is(err, composition.ErrUpstreamUnavailable) {
			t.Errorf("malformed %q: %v", bad.body, err)
		}
	}
	if _, err := newGateway(newFake()).ReadCart(context.Background(), "../x"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("bad id accepted")
	}
	f = newFake().on("GET /carts/c1", 404, `{"type":"/problems/not-found"}`)
	var r *RefusalError
	if _, err := newGateway(f).ReadCart(context.Background(), "c1"); !errors.As(err, &r) || r.Status != 404 {
		t.Fatalf("404 err = %v", err)
	}
}

func TestOpenAnonymousCart(t *testing.T) {
	f := newFake().on("POST /carts", 201, cartOpenEmpty)
	// a shopper in the actor state must never own an agent cart
	a := Actor{IdempotencyKey: "agent-key-1", State: composition.State{ShopperID: "s1", CartID: "other"}}
	c, err := newGateway(f).OpenAnonymousCart(context.Background(), a)
	if err != nil || c.CartID != "c1" {
		t.Fatalf("cart = %+v err = %v", c, err)
	}
	call := f.last()
	if string(call.Body) != `{}` || call.IdempotencyKey != composition.MintKey("POST /carts", "anonymous", "agent-key-1") {
		t.Fatalf("call = %+v", call)
	}
	if _, err := newGateway(newFake()).OpenAnonymousCart(context.Background(), Actor{}); !errors.Is(err, composition.ErrInvalid) {
		t.Fatalf("no key: %v", err)
	}
	f = newFake().on("POST /carts", 409, `{"type":"/problems/idempotency-key-reused"}`)
	var r *RefusalError
	if _, err := newGateway(f).OpenAnonymousCart(context.Background(), key); !errors.As(err, &r) || r.Slug != "idempotency-key-reused" {
		t.Fatalf("409 err = %v", err)
	}
	f = newFake().on("POST /carts", 201, `{}`)
	if _, err := newGateway(f).OpenAnonymousCart(context.Background(), key); !errors.Is(err, composition.ErrUpstreamUnavailable) {
		t.Fatalf("malformed err = %v", err)
	}
	f = newFake().fail("POST /carts", context.DeadlineExceeded)
	if _, err := newGateway(f).OpenAnonymousCart(context.Background(), key); !errors.Is(err, composition.ErrUpstreamTimeout) {
		t.Fatalf("timeout err = %v", err)
	}
}

func TestReplaceCartAppliesTheDiffThenDestinationThenQuote(t *testing.T) {
	f := newFake().
		then("GET /carts/c1", 200, cartWithLines). // p1 x1, p2 x2, destination 787
		then("GET /carts/c1", 200, cartQuoted).
		on("DELETE /carts/c1/lines/p2", 200, `{}`).
		on("PUT /carts/c1/lines/p1", 200, `{}`).
		on("POST /carts/c1/lines", 200, `{}`).
		on("PUT /carts/c1/destination", 200, `{}`).
		on("POST /carts/c1/delivery-quotes", 200, `{}`)
	spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 2}, {CatalogItemID: "p3", Quantity: 1}}, PostalCode: "10001"}
	u, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /carts/c1", "DELETE /carts/c1/lines/p2", "PUT /carts/c1/lines/p1", "POST /carts/c1/lines", "PUT /carts/c1/destination", "POST /carts/c1/delivery-quotes", "GET /carts/c1"}
	if got := f.keys(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v\nwant   %v", got, want)
	}
	if u.Cart.Version != 5 || len(u.Messages) != 0 {
		t.Fatalf("update = %+v", u)
	}
	byRoute := map[string]composition.Call{}
	for _, c := range f.calls {
		byRoute[c.Method+" "+c.Path] = c
	}
	if string(byRoute["PUT /carts/c1/lines/p1"].Body) != `{"quantity":2}` ||
		string(byRoute["POST /carts/c1/lines"].Body) != `{"catalogItemId":"p3","quantity":1}` ||
		string(byRoute["PUT /carts/c1/destination"].Body) != `{"destinationPostalPrefix":"100"}` {
		t.Fatalf("bodies: %+v", byRoute)
	}
	for route, c := range byRoute {
		if strings.HasPrefix(route, "GET") {
			if c.IdempotencyKey != "" {
				t.Errorf("%s carries a key", route)
			}
			continue
		}
		clientKey := "agent-key-1"
		if route == "POST /carts/c1/lines" {
			clientKey = "agent-key-1/add/p3" // every added line is its own intent under the caller's key
		}
		if c.IdempotencyKey != composition.MintKey(route, "c1", clientKey) {
			t.Errorf("%s key = %q, want the minted one", route, c.IdempotencyKey)
		}
	}
}

func TestReplaceCartLeavesAnUnchangedCartAlone(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartQuoted)
	spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 2}}, PostalCode: "787"}
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec); err != nil {
		t.Fatal(err)
	}
	if got := f.keys(); !reflect.DeepEqual(got, []string{"GET /carts/c1", "GET /carts/c1"}) {
		t.Fatalf("calls = %v: an unchanged cart with a quote needs no write", got)
	}
}

func TestReplaceCartQuotesAnUnquotedCartEvenWithoutChanges(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, `{"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":2}`).
		on("POST /carts/c1/delivery-quotes", 200, `{}`)
	spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 1}}}
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec); err != nil {
		t.Fatal(err)
	}
	if got := f.keys(); !reflect.DeepEqual(got, []string{"GET /carts/c1", "POST /carts/c1/delivery-quotes", "GET /carts/c1"}) {
		t.Fatalf("calls = %v", got)
	}
}

func TestReplaceCartWithoutLinesOrDestinationAsksNoQuote(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartWithLines).on("DELETE /carts/c1/lines/p1", 200, `{}`).on("DELETE /carts/c1/lines/p2", 200, `{}`)
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{Lines: nil}); err != nil {
		t.Fatal(err)
	}
	for _, k := range f.keys() {
		if strings.Contains(k, "delivery-quotes") {
			t.Fatalf("an emptied cart was quoted: %v", f.keys())
		}
	}
	f = newFake().on("GET /carts/c1", 200, cartOpenEmpty).on("POST /carts/c1/lines", 200, `{}`)
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	for _, k := range f.keys() {
		if strings.Contains(k, "delivery-quotes") || strings.Contains(k, "destination") {
			t.Fatalf("a cart without a destination was quoted: %v", f.keys())
		}
	}
}

func TestReplaceCartAppliesSelections(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartQuoted).on("PUT /carts/c1/delivery-selection", 200, `{}`)
	spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 2}}, Selections: []Selection{{GroupNo: 1, OfferID: "of-nd"}}}
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec); err != nil {
		t.Fatal(err)
	}
	var sel composition.Call
	for _, c := range f.calls {
		if c.Path == "/carts/c1/delivery-selection" {
			sel = c
		}
	}
	if string(sel.Body) != `{"groupNo":1,"offerId":"of-nd"}` || sel.IdempotencyKey != composition.MintKey("PUT /carts/c1/delivery-selection", "c1", "agent-key-1/select/1") {
		t.Fatalf("selection call = %+v", sel)
	}
}

func TestReplaceCartReportsAFailedQuoteAsAMessage(t *testing.T) {
	for name, f := range map[string]*fakeUp{
		"refused":   newFake().on("POST /carts/c1/delivery-quotes", 422, problem),
		"timeout":   newFake().fail("POST /carts/c1/delivery-quotes", context.DeadlineExceeded),
		"transport": newFake().fail("POST /carts/c1/delivery-quotes", errors.New("down")),
	} {
		f.on("GET /carts/c1", 200, cartOpenEmpty).on("POST /carts/c1/lines", 200, `{}`).on("PUT /carts/c1/destination", 200, `{}`)
		spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 1}}, PostalCode: "787"}
		u, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec)
		if err != nil || len(u.Messages) != 1 || u.Messages[0].Code != "delivery-quote-failed" || u.Messages[0].Type != composition.MessageWarning {
			t.Errorf("%s: update = %+v err = %v", name, u, err)
		}
	}
	f := newFake().on("GET /carts/c1", 200, cartOpenEmpty).on("POST /carts/c1/lines", 200, `{}`).on("PUT /carts/c1/destination", 200, `{}`).on("POST /carts/c1/delivery-quotes", 422, problem)
	u, _ := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 1}}, PostalCode: "787"})
	if !strings.Contains(u.Messages[0].Text, "validation-failed") {
		t.Fatalf("message = %q", u.Messages[0].Text)
	}
	f = newFake().on("GET /carts/c1", 200, cartOpenEmpty).on("POST /carts/c1/lines", 200, `{}`).on("PUT /carts/c1/destination", 200, `{}`).fail("POST /carts/c1/delivery-quotes", context.DeadlineExceeded)
	u, _ = newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 1}}, PostalCode: "787"})
	if !strings.Contains(u.Messages[0].Text, "gateway-timeout") {
		t.Fatalf("message = %q", u.Messages[0].Text)
	}
}

func TestReplaceCartStopsOnTheFirstFailure(t *testing.T) {
	steps := map[string]*fakeUp{
		"remove": newFake().on("GET /carts/c1", 200, cartWithLines).on("DELETE /carts/c1/lines/p2", 409, `{"type":"/problems/cart-not-open"}`),
		"set":    newFake().on("GET /carts/c1", 200, cartWithLines).on("DELETE /carts/c1/lines/p2", 200, `{}`).on("PUT /carts/c1/lines/p1", 422, problem),
		"add":    newFake().on("GET /carts/c1", 200, cartWithLines).on("DELETE /carts/c1/lines/p2", 200, `{}`).on("PUT /carts/c1/lines/p1", 200, `{}`).fail("POST /carts/c1/lines", errors.New("down")),
		"dest":   newFake().on("GET /carts/c1", 200, cartOpenEmpty).on("PUT /carts/c1/destination", 422, problem),
		"select": newFake().on("GET /carts/c1", 200, cartQuoted).on("PUT /carts/c1/delivery-selection", 422, problem),
	}
	spec := CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 5}, {CatalogItemID: "p3", Quantity: 1}}, PostalCode: "787"}
	for name, f := range steps {
		s := spec
		if name == "select" {
			s = CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 2}}, Selections: []Selection{{1, "of-nd"}}}
		}
		if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", s); err == nil {
			t.Errorf("%s: no error", name)
		}
		if ks := f.keys(); len(ks) > 1 && ks[len(ks)-1] == "GET /carts/c1" {
			t.Errorf("%s: read the cart back after a failed step: %v", name, ks)
		}
	}
}

func TestReplaceCartRefusesBeforeAnyCall(t *testing.T) {
	ok := []composition.Line{{CatalogItemID: "p1", Quantity: 1}}
	cases := map[string]struct {
		a    Actor
		id   string
		spec CartSpec
	}{
		"bad cart id":    {key, "a/b", CartSpec{Lines: ok}},
		"no key":         {Actor{}, "c1", CartSpec{Lines: ok}},
		"key with space": {Actor{IdempotencyKey: "a b"}, "c1", CartSpec{Lines: ok}},
		"bad lines":      {key, "c1", CartSpec{Lines: []composition.Line{{CatalogItemID: "p1", Quantity: 0}}}},
		"short postal":   {key, "c1", CartSpec{Lines: ok, PostalCode: "78"}},
		"bad group":      {key, "c1", CartSpec{Lines: ok, Selections: []Selection{{GroupNo: 0, OfferID: "o"}}}},
		"bad offer":      {key, "c1", CartSpec{Lines: ok, Selections: []Selection{{GroupNo: 1, OfferID: "a/b"}}}},
	}
	for name, c := range cases {
		f := newFake()
		if _, err := newGateway(f).ReplaceCart(context.Background(), c.a, c.id, c.spec); !errors.Is(err, composition.ErrInvalid) || len(f.calls) != 0 {
			t.Errorf("%s: err = %v calls = %v", name, err, f.keys())
		}
	}
}

func TestReplaceCartRefusesAClosedCart(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, `{"cartId":"c1","state":"CHECKED_OUT","lines":[],"destinationPostalPrefix":"787","selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":9}`)
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{}); !errors.Is(err, composition.ErrInvalid) || len(f.calls) != 1 {
		t.Fatalf("err = %v calls = %v", err, f.keys())
	}
}

func TestReplaceCartReadFailures(t *testing.T) {
	f := newFake().on("GET /carts/c1", 404, `{"type":"/problems/not-found"}`)
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{}); err == nil {
		t.Fatal("missing cart accepted")
	}
	f = newFake().then("GET /carts/c1", 200, cartOpenEmpty).then("GET /carts/c1", 500, `{"type":"/problems/internal-error"}`)
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", CartSpec{}); err == nil {
		t.Fatal("failing final read accepted")
	}
}

func rankedQuotedCart(t *testing.T) (views.DeliveryRanking, *fakeUp) {
	t.Helper()
	f := newFake().on("GET /carts/c1", 200, cartQuoted).on("GET /delivery-charge-schedules/current", 200, schedule)
	r, err := gatewayAt(f, "2026-12-02T10:30:00Z").RankDelivery(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	return r, f
}

func TestRankDeliveryRanksAndExcludesExpired(t *testing.T) {
	r, _ := rankedQuotedCart(t)
	if r.CartID != "c1" || r.DestinationPostalPrefix != "787" || r.Basis != composition.RankingBasis || len(r.Messages) != 0 || len(r.Groups) != 1 {
		t.Fatalf("ranking = %+v", r)
	}
	g := r.Groups[0]
	if g.GroupNo != 1 || g.RecommendedOfferID != "of-nd" || !reflect.DeepEqual(g.ExpiredOfferIDs, []string{"of-old"}) || len(g.Ranked) != 2 {
		t.Fatalf("group = %+v", g)
	}
}

func TestRankDeliveryJoinsTheChargesAndCapacityBand(t *testing.T) {
	r, _ := rankedQuotedCart(t)
	first, second := r.Groups[0].Ranked[0], r.Groups[0].Ranked[1]
	if first.Rank != 1 || first.OfferID != "of-nd" || first.Charge == nil || first.Charge.AmountMinor != 599 || first.CapacityBand != "TIGHT" {
		t.Fatalf("first = %+v", first)
	}
	if second.Rank != 2 || second.OfferID != "of-std" || second.Charge.AmountMinor != 0 || second.FreeOver == nil || second.FreeOver.AmountMinor != 3500 {
		t.Fatalf("second = %+v", second)
	}
}

func TestRankDeliveryIsReadOnly(t *testing.T) {
	_, f := rankedQuotedCart(t)
	for _, c := range f.calls {
		if c.Method != "GET" {
			t.Fatalf("a read-only ranking made a %s call", c.Method)
		}
	}
}

func TestRankDeliveryMarksTheSelectedOffer(t *testing.T) {
	cart := strings.Replace(cartQuoted, `"selections":[]`, `"selections":[{"groupNo":1,"offerId":"of-std"}]`, 1)
	f := newFake().on("GET /carts/c1", 200, cart).on("GET /delivery-charge-schedules/current", 200, schedule)
	r, err := gatewayAt(f, "2026-12-02T10:30:00Z").RankDelivery(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Groups[0].Ranked[0].Selected || !r.Groups[0].Ranked[1].Selected {
		t.Fatalf("selected flags = %+v", r.Groups[0].Ranked)
	}
}

func TestRankDeliveryWithoutChargesOrQuote(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartQuoted).on("GET /delivery-charge-schedules/current", 503, `{}`)
	r, err := gatewayAt(f, "2026-12-02T10:30:00Z").RankDelivery(context.Background(), "c1")
	if err != nil || len(r.Messages) != 1 || r.Messages[0].Code != "delivery-charges-unavailable" || r.Groups[0].Ranked[0].Charge != nil || r.Groups[0].RecommendedOfferID != "of-nd" {
		t.Fatalf("ranking = %+v err = %v", r, err)
	}
	f = newFake().on("GET /carts/c1", 200, cartWithLines)
	r, err = gatewayAt(f, "2026-12-02T10:30:00Z").RankDelivery(context.Background(), "c1")
	if err != nil || len(r.Groups) != 0 || len(r.Messages) != 1 || r.Messages[0].Code != "delivery-quote-required" {
		t.Fatalf("no-quote ranking = %+v err = %v", r, err)
	}
	if _, err := newGateway(newFake()).RankDelivery(context.Background(), "a/b"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("bad id accepted")
	}
	f = newFake().on("GET /carts/c1", 404, `{"type":"/problems/not-found"}`)
	if _, err := newGateway(f).RankDelivery(context.Background(), "c1"); err == nil {
		t.Fatal("missing cart accepted")
	}
}

func TestRankDeliveryNeverRecommendsAnExpiredOrUnreadableOffer(t *testing.T) {
	cart := `{"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[],"deliveryQuote":{"quotedAt":"x","groups":[{"groupNo":1,"lineNos":[1],"offers":[` +
		`{"offerId":"a","tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"2026-12-02T10:30:00Z"},` +
		`{"offerId":"b","tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"soon"}]}]},"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":false},"version":1}`
	f := newFake().on("GET /carts/c1", 200, cart).on("GET /delivery-charge-schedules/current", 200, schedule)
	r, err := gatewayAt(f, "2026-12-02T10:30:00Z").RankDelivery(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	g := r.Groups[0]
	if g.RecommendedOfferID != "" || len(g.Ranked) != 0 || !reflect.DeepEqual(g.ExpiredOfferIDs, []string{"a", "b"}) {
		t.Fatalf("group = %+v: an offer expiring exactly now or with an unreadable expiry must be excluded", g)
	}
}

func TestDayKeepsTheCalendarDay(t *testing.T) {
	if day("2026-12-03") != "2026-12-03" || day("2026-12-03T14:00:00Z") != "2026-12-03" || day("x") != "x" {
		t.Fatal("day")
	}
	if money(nil) != nil || money([]byte(`{"amountMinor":1}`)) != nil || money([]byte(`nope`)) != nil || money([]byte(`{"amountMinor":1,"currency":"USD"}`)).AmountMinor != 1 {
		t.Fatal("money")
	}
}

func TestPrepareCheckoutReadyCartHandsOffToTheWebCheckout(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartReady)
	p, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example")
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != composition.StatusRequiresEscalation || p.ContinueURL != "https://shop.example/checkout?cartId=c1" || p.CartID != "c1" ||
		len(p.Messages) != 1 || p.Messages[0].Code != "shopper-confirms-on-web" || p.Cart.Version != 7 {
		t.Fatalf("preparation = %+v", p)
	}
	for _, c := range f.calls {
		if c.Method != "GET" || c.Service == composition.Checkout {
			t.Fatalf("a ready cart needs only a read, got %s %s %s", c.Service, c.Method, c.Path)
		}
	}
}

func TestPrepareCheckoutRefreshesAMissingOrExpiredQuote(t *testing.T) {
	for name, first := range map[string]string{"no quote": cartWithLines, "expired offer": cartQuoted} {
		f := newFake().then("GET /carts/c1", 200, first).then("GET /carts/c1", 200, cartQuoted).on("POST /carts/c1/delivery-quotes", 200, `{}`)
		cartID := "c1"
		p, err := newGateway(f).PrepareCheckout(context.Background(), key, cartID, "https://shop.example")
		if err != nil {
			t.Fatal(err)
		}
		if got := f.keys(); !reflect.DeepEqual(got, []string{"GET /carts/c1", "POST /carts/c1/delivery-quotes", "GET /carts/c1"}) {
			t.Fatalf("%s: calls = %v", name, got)
		}
		if f.calls[1].IdempotencyKey != composition.MintKey("POST /carts/c1/delivery-quotes", "c1", "agent-key-1") {
			t.Fatalf("%s: quote key = %q", name, f.calls[1].IdempotencyKey)
		}
		if p.Status != composition.StatusIncomplete || p.ContinueURL != "https://shop.example/cart?cartId=c1" {
			t.Fatalf("%s: preparation = %+v", name, p)
		}
	}
}

func TestPrepareCheckoutIncompleteCases(t *testing.T) {
	cases := []struct {
		name  string
		cart  string
		codes []string
	}{
		{"empty and no destination", cartOpenEmpty, []string{"cart-empty", "destination-required"}},
		{"quoted but nothing selected", strings.Replace(cartQuoted, `"noOfferExpired":false`, `"noOfferExpired":true`, 1), []string{"delivery-selection-required"}},
	}
	for _, c := range cases {
		f := newFake().on("GET /carts/c1", 200, c.cart)
		p, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example")
		if err != nil || p.Status != composition.StatusIncomplete {
			t.Fatalf("%s: p = %+v err = %v", c.name, p, err)
		}
		var got []string
		for _, m := range p.Messages {
			got = append(got, m.Code)
		}
		if !reflect.DeepEqual(got, c.codes) {
			t.Fatalf("%s: codes = %v, want %v", c.name, got, c.codes)
		}
		if len(f.calls) != 1 {
			t.Fatalf("%s: a cart that cannot be quoted made %v", c.name, f.keys())
		}
	}
}

func TestPrepareCheckoutNotOpenHasNoContinueURL(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, `{"cartId":"c1","state":"CHECKED_OUT","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":false},"version":1}`)
	p, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example")
	if err != nil || p.Status != composition.StatusNotOpen || p.ContinueURL != "" || len(f.calls) != 1 {
		t.Fatalf("p = %+v err = %v calls = %v", p, err, f.keys())
	}
}

func TestPrepareCheckoutQuoteFailureIsAMessage(t *testing.T) {
	f := newFake().then("GET /carts/c1", 200, cartWithLines).then("GET /carts/c1", 200, cartWithLines).on("POST /carts/c1/delivery-quotes", 422, problem)
	p, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example")
	if err != nil || p.Status != composition.StatusIncomplete {
		t.Fatalf("p = %+v err = %v", p, err)
	}
	last := p.Messages[len(p.Messages)-1]
	if last.Code != "delivery-quote-failed" || last.Type != composition.MessageWarning {
		t.Fatalf("messages = %+v", p.Messages)
	}
}

func TestPrepareCheckoutFailures(t *testing.T) {
	if _, err := newGateway(newFake()).PrepareCheckout(context.Background(), key, "a/b", "https://shop.example"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("bad id accepted")
	}
	if _, err := newGateway(newFake()).PrepareCheckout(context.Background(), Actor{}, "c1", "https://shop.example"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("missing key accepted")
	}
	f := newFake().on("GET /carts/c1", 404, `{"type":"/problems/not-found"}`)
	if _, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example"); err == nil {
		t.Fatal("missing cart accepted")
	}
	f = newFake().then("GET /carts/c1", 200, cartWithLines).then("GET /carts/c1", 500, `{}`).on("POST /carts/c1/delivery-quotes", 200, `{}`)
	if _, err := newGateway(f).PrepareCheckout(context.Background(), key, "c1", "https://shop.example"); err == nil {
		t.Fatal("failing re-read accepted")
	}
}

const orderJSON = `{"orderId":"ord-1","shopperId":"shopper-secret","status":"SHIPPED","destinationPostalPrefix":"787","placedAt":"2026-11-14T09:30:00Z","shipTo":{"line1":"1 Main St"},"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2}],` +
	`"groups":[{"groupNo":1,"promiseId":"pr-1","tier":"NEXT_DAY","shipBy":"2026-11-15T12:00:00Z","deliverByEarliest":"2026-11-16T14:00:00Z","deliverByLatest":"2026-11-17T02:00:00Z","timeZone":"America/Chicago","lineNos":[1],"status":"SHIPPED"}]}`
const trackingJSON = `{"orderId":"ord-1","status":"SHIPPED","groups":[{"groupNo":1,"status":"SHIPPED","promiseVerdict":"KEPT","shippedAt":"2026-11-15T10:00:00Z","packages":[{"trackingNumber":"1Z999","destinationKind":"SHIP_TO"}]}]}`
const checkoutJSON = `{"sessionId":"s-1","orderId":"ord-1","currency":"USD","totalMinor":2758,"groups":[{"groupNo":1}]}`

func TestOrderStatusJoinsTrackingAndNamedCheckoutTotals(t *testing.T) {
	f := newFake().on("GET /orders/ord-1", 200, orderJSON).on("GET /orders/ord-1/tracking", 200, trackingJSON).on("GET /checkout-sessions/s-1", 200, checkoutJSON)
	o, err := newGateway(f).OrderStatus(context.Background(), "ord-1", "s-1")
	if err != nil {
		t.Fatal(err)
	}
	if o.OrderID != "ord-1" || o.Status != "SHIPPED" || o.DestinationPostalPrefix != "787" || len(o.Lines) != 1 || len(o.Groups) != 1 {
		t.Fatalf("order = %+v", o)
	}
	g := o.Groups[0]
	if g.Tier != "NEXT_DAY" || g.PromiseVerdict != "KEPT" || !reflect.DeepEqual(g.TrackingNumbers, []string{"1Z999"}) || g.TimeZone != "America/Chicago" {
		t.Fatalf("group = %+v", g)
	}
	if o.Totals == nil || o.Totals.CheckoutID != "s-1" || o.Totals.TotalMinor != 2758 {
		t.Fatalf("totals = %+v", o.Totals)
	}
}

func TestOrderStatusWithoutACheckoutHasNoTotals(t *testing.T) {
	f := newFake().on("GET /orders/ord-1", 200, orderJSON).on("GET /orders/ord-1/tracking", 404, `{}`)
	o, err := newGateway(f).OrderStatus(context.Background(), "ord-1", "")
	if err != nil || o.Totals != nil || len(o.Groups[0].TrackingNumbers) != 0 || o.Groups[0].TrackingNumbers == nil {
		t.Fatalf("order = %+v err = %v", o, err)
	}
	for _, k := range f.keys() {
		if strings.Contains(k, "checkout") {
			t.Fatalf("a checkout session was read without an id: %v", f.keys())
		}
	}
}

func TestOrderStatusFailures(t *testing.T) {
	if _, err := newGateway(newFake()).OrderStatus(context.Background(), "ord-1", "a/b"); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("bad checkout id accepted")
	}
	if _, err := newGateway(newFake()).OrderStatus(context.Background(), "a/b", ""); !errors.Is(err, composition.ErrInvalid) {
		t.Fatal("bad order id accepted")
	}
	f := newFake().on("GET /orders/ord-1", 404, `{"type":"/problems/not-found","title":"No order"}`)
	var r *RefusalError
	if _, err := newGateway(f).OrderStatus(context.Background(), "ord-1", ""); !errors.As(err, &r) || r.Slug != "not-found" {
		t.Fatalf("404 err = %v", err)
	}
	f = newFake().on("GET /orders/ord-1", 200, `{"status":"X"}`)
	if _, err := newGateway(f).OrderStatus(context.Background(), "ord-1", ""); err == nil {
		t.Fatal("order without an id accepted")
	}
	f = newFake().fail("GET /orders/ord-1", context.DeadlineExceeded)
	if _, err := newGateway(f).OrderStatus(context.Background(), "ord-1", ""); !errors.Is(err, composition.ErrUpstreamTimeout) {
		t.Fatalf("timeout err = %v", err)
	}
}

// Two lines added in one update share a route; they must not share a key, or
// the provider would refuse the second as idempotency-key-reused.
func TestReplaceCartGivesEachAddedLineAndSelectionItsOwnKey(t *testing.T) {
	f := newFake().on("GET /carts/c1", 200, cartQuoted).on("DELETE /carts/c1/lines/p1", 200, `{}`).on("POST /carts/c1/lines", 200, `{}`).on("PUT /carts/c1/delivery-selection", 200, `{}`)
	spec := CartSpec{
		Lines:      []composition.Line{{CatalogItemID: "p7", Quantity: 1}, {CatalogItemID: "p8", Quantity: 1}},
		Selections: []Selection{{GroupNo: 1, OfferID: "of-nd"}, {GroupNo: 2, OfferID: "of-x"}},
	}
	if _, err := newGateway(f).ReplaceCart(context.Background(), key, "c1", spec); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, c := range f.calls {
		if c.Method == "GET" || c.Method == "DELETE" || c.Path == "/carts/c1/delivery-quotes" {
			continue
		}
		route := c.Method + " " + c.Path
		if prev, dup := seen[c.IdempotencyKey]; dup {
			t.Fatalf("%s and %s share the key %q", prev, route+" "+string(c.Body), c.IdempotencyKey)
		}
		seen[c.IdempotencyKey] = route + " " + string(c.Body)
	}
	if len(seen) != 4 {
		t.Fatalf("keyed writes = %v, want two adds and two selections", seen)
	}
}
