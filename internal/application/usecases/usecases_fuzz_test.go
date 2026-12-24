package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// classified reports whether err is one of the failures the edge, the MCP surface and the A2A surface map to a
// stable answer: an upstream refusal, a refused request, an unreachable or slow upstream, or a cancellation.
// Anything else would surface as an internal error.
func classified(err error) bool {
	var refusal *RefusalError
	return err == nil || errors.As(err, &refusal) || errors.Is(err, composition.ErrInvalid) || errors.Is(err, composition.ErrUpstreamUnavailable) ||
		errors.Is(err, composition.ErrUpstreamTimeout) || errors.Is(err, composition.ErrRouteNotAllowed) || errors.Is(err, composition.ErrNoSession) ||
		errors.Is(err, context.Canceled)
}

var orderSeeds = [][3]string{
	{`{"orderId":"o1","status":"PLACED","lines":[],"groups":[]}`, `{"groups":[]}`, `{"sessionId":"ck1","orderId":"o1","currency":"USD","totalMinor":5}`},
	{`null`, `{"groups":[]}`, `{}`},
	{`[]`, `null`, `null`},
	{`{"orderId":"o1"}`, `not json`, `{"orderId":"o1","groups":null}`},
	{`{"orderId":"o1","tracking":1,"totals":2}`, `{"groups":[{"groupNo":1,"packages":[{"trackingNumber":"t"}]}]}`, `{"orderId":"o1","totalMinor":1e999}`},
}

// FuzzGetOrderComposesAnyUpstreamAnswers: the order, its tracking and the checkout totals are three upstream
// answers the BFF joins into one document. Whatever bytes each of them is, GetOrder neither panics nor fails
// with an unclassified error, and a 200 it composes is one JSON object (the order document) the agent parser
// either reads or refuses as malformed.
func FuzzGetOrderComposesAnyUpstreamAnswers(f *testing.F) {
	for _, s := range orderSeeds {
		f.Add([]byte(s[0]), []byte(s[1]), []byte(s[2]))
	}
	f.Fuzz(func(t *testing.T, order, tracking, checkout []byte) {
		up := newFake().on("GET /orders/o1", 200, string(order)).on("GET /orders/o1/tracking", 200, string(tracking)).on("GET /checkout-sessions/ck1", 200, string(checkout))
		g := newGateway(up)
		out, err := g.GetOrder(context.Background(), Actor{State: composition.State{CheckoutID: "ck1"}}, "o1")
		if !classified(err) {
			t.Fatalf("GetOrder failed with the unclassified error %v", err)
		}
		if err != nil {
			return
		}
		if !json.Valid(out.Reply.Body) {
			t.Fatalf("GetOrder composed invalid JSON %q", out.Reply.Body)
		}
		if _, perr := g.OrderStatus(context.Background(), "o1", "ck1"); !classified(perr) {
			t.Fatalf("OrderStatus failed with the unclassified error %v", perr)
		}
	})
}

// FuzzAgentUseCasesOverAnyUpstreamAnswer: every agent read (cart, search, product with its estimate, delivery
// ranking, reorder suggestion, checkout preparation) is built from upstream answers it does not control. For any
// two bodies served on every route it needs, each use case returns a view that marshals to JSON or a classified
// failure, never a panic.
func FuzzAgentUseCasesOverAnyUpstreamAnswer(f *testing.F) {
	f.Add([]byte(cartQuoted), []byte(schedule), uint8(0))
	f.Add([]byte(cartReady), []byte(`{"tiers":null}`), uint8(0b101))
	f.Add([]byte(`null`), []byte(`[]`), uint8(0xff))
	f.Add([]byte(`{"cartId":"c1","state":"OPEN","deliveryQuote":{"groups":[{"offers":[{"expiresAt":"x"}]}]}}`), []byte(`{"tiers":[{"tier":"A","charge":null}]}`), uint8(7))
	f.Add([]byte(`{"catalogItemId":"p1","orderId":"o1","items":[{}],"estimates":[{"options":[{}]}],"lines":[{"catalogItemId":"p1","quantity":1e9}]}`), []byte(`{}`), uint8(3))
	f.Fuzz(func(t *testing.T, a, b []byte, mix uint8) {
		pick := func(bit uint8) string {
			if mix&(1<<bit) != 0 {
				return string(b)
			}
			return string(a)
		}
		up := newFake().
			on("GET /products", 200, pick(0)).on("GET /products/p1", 200, pick(1)).on("POST /delivery-estimates", 200, pick(2)).
			on("GET /carts/c1", 200, pick(3)).on("POST /carts/c1/delivery-quotes", 200, pick(4)).
			on("GET /orders/o1", 200, pick(5)).on("GET /orders/o1/tracking", 200, pick(6)).on("GET /delivery-charge-schedules/current", 200, pick(7))
		g := gatewayAt(up, "2026-12-02T12:00:00Z")
		ctx := context.Background()
		results := map[string]func() (any, error){
			"search":  func() (any, error) { return g.SearchCatalog(ctx, SearchParams{Query: "k"}) },
			"product": func() (any, error) { return g.ProductForDestination(ctx, "p1", "787") },
			"cart":    func() (any, error) { return g.ReadCart(ctx, "c1") },
			"rank":    func() (any, error) { return g.RankDelivery(ctx, "c1") },
			"order":   func() (any, error) { return g.OrderStatus(ctx, "o1", "") },
			"reorder": func() (any, error) { return g.SuggestReorder(ctx, "o1") },
			"prepare": func() (any, error) { return g.PrepareCheckout(ctx, keyed, "c1", "https://shop.example") },
			"dates":   func() (any, error) { return g.DeliveryDates(ctx, keyed, "p1", []byte(`{"postalPrefix":"787"}`)) },
			"estimate": func() (any, error) {
				return g.DeliveryEstimates(ctx, []byte(`{"postalPrefix":"787","items":[{"catalogItemId":"p1","quantity":1}]}`))
			},
		}
		for name, run := range results {
			v, err := run()
			if !classified(err) {
				t.Fatalf("%s failed with the unclassified error %v", name, err)
			}
			if err == nil {
				if _, merr := json.Marshal(v); merr != nil {
					t.Fatalf("%s: the view does not marshal: %v", name, merr)
				}
			}
		}
	})
}

// FuzzRefusalOf: any upstream error body becomes a bounded, single-line refusal: a slug of at most 64
// characters without spaces or colons, never empty, and a title and detail cut to 200 characters on one line.
func FuzzRefusalOf(f *testing.F) {
	for _, s := range []string{problem, ``, `null`, `{"type":1}`, `{"type":"/a/b/","title":"x"}`, `{"type":"a\nb","detail":"` + "\u0085\u2028" + `"}`, "\xff", `{"title":"é"}`} {
		f.Add([]byte(s), 422)
	}
	f.Fuzz(func(t *testing.T, body []byte, status int) {
		r := refusalOf(composition.Reply{Status: status, Body: body})
		if r.Slug == "" || len(r.Slug) > 64 || containsAny(r.Slug, " \t\r\n:") || r.Status != status {
			t.Fatalf("refusalOf(%q, %d) = %+v", body, status, r)
		}
		for _, s := range []string{r.Title, r.Detail} {
			if len([]rune(s)) > maxProblemText || s != cleanText(s) {
				t.Fatalf("text %q is not bounded and on one line", s)
			}
		}
		_ = r.Error()
	})
}

func containsAny(s, chars string) bool {
	for _, c := range chars {
		for _, r := range s {
			if r == c {
				return true
			}
		}
	}
	return false
}

// FuzzDecodeToolArguments: the arguments of a model's tool call are arbitrary JSON. The strict decoder either
// fills the typed struct or refuses with a validation error that never echoes the arguments, and an
// accepted call never carries a name the struct does not declare.
func FuzzDecodeToolArguments(f *testing.F) {
	for _, s := range []string{`{}`, `{"query":"k","limit":3}`, `{"query":1}`, `{"unknown":true}`, `{"inStock":null,"priceMin":-1}`, `[]`, `null`, `{"limit":1e30}`, `{"query":"secret-text","extra":"secret-text"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var args map[string]any
		if json.Unmarshal(raw, &args) != nil {
			return
		}
		var in assistantSearchArgs
		if err := decodeArgs(args, &in); err != nil {
			checkRefusalDoesNotEcho(t, err, args)
			return
		}
		// encoding/json matches member names case-insensitively even with DisallowUnknownFields.
		known := map[string]bool{"query": true, "categoryid": true, "instock": true, "pricemin": true, "pricemax": true, "sort": true, "limit": true}
		for k := range args {
			if !known[strings.ToLower(k)] {
				t.Fatalf("accepted the undeclared argument %q", k)
			}
		}
	})
}

func checkRefusalDoesNotEcho(t *testing.T, err error, args map[string]any) {
	if !errors.Is(err, composition.ErrInvalid) {
		t.Fatalf("decodeArgs error %v is not a validation error", err)
	}
	for _, v := range args {
		if s, ok := v.(string); ok && len(s) > 4 && containsSub(err.Error(), s) {
			t.Fatalf("the error echoes an argument value: %v", err)
		}
	}
}

func containsSub(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
