package usecases

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// runModel answers one turn with a scripted model and returns the turn and
// what the invoker answered to each scripted call.
func runModel(t *testing.T, shop *fakeShop, in AssistantTurnInput, maxCalls int, steps ...toolStep) (views.AssistantTurn, []toolResult) {
	t.Helper()
	r := &scriptedReasoner{steps: steps, reply: "Here is what I found."}
	turn, err := newTestAssistant(shop, r, maxCalls).TakeAssistantTurn(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return turn, r.results
}

func step(tool string, kv ...any) toolStep {
	args := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		args[kv[i].(string)] = kv[i+1]
	}
	return toolStep{tool: tool, args: args}
}

func expectRefused(t *testing.T, res toolResult, slug string) {
	t.Helper()
	if res.err == nil || !strings.HasPrefix(res.err.Error(), slug+": ") {
		t.Fatalf("result = %+v, want a %s refusal", res, slug)
	}
}

func TestModelTurnDispatchesToolsAndCollectsProposals(t *testing.T) {
	shop := newFakeShop()
	turn, res := runModel(t, shop, AssistantTurnInput{Messages: say("a kettle please")}, 0,
		step("search_catalog", "query", "kettle", "inStock", true, "priceMax", 5000.0),
		step("propose_cart_line", "productId", "p1", "quantity", 2.0, "reason", "Steel lasts."))
	expectNoErrors(t, res)
	expectSearch(t, shop.queries[0])
	if !strings.Contains(res[0].out, `"catalogItemId":"p1"`) || !strings.Contains(res[1].out, "Nothing was added to the cart") {
		t.Fatalf("tool outputs = %+v", res)
	}
	want := []views.CartProposal{{Kind: "add_to_cart", ProductID: "p1", Title: "Steel Kettle", Quantity: 2, Reason: "Steel lasts."}}
	if turn.Source != views.SourceModel || turn.Reply != "Here is what I found." || !reflect.DeepEqual(turn.Proposals, want) {
		t.Fatalf("turn = %+v", turn)
	}
	if len(turn.Products) != 2 || turn.Handoff == nil || turn.Handoff.Kind != "view_cart" {
		t.Fatalf("turn = %+v", turn)
	}
}

func expectNoErrors(t *testing.T, res []toolResult) {
	t.Helper()
	for i, r := range res {
		if r.err != nil {
			t.Fatalf("call %d: %v", i, r.err)
		}
	}
}

func expectSearch(t *testing.T, q SearchParams) {
	t.Helper()
	if q.Query != "kettle" || q.Limit != 6 || q.InStock == nil || !*q.InStock || q.PriceMax == nil || *q.PriceMax != 5000 {
		t.Fatalf("search = %+v", q)
	}
}

func TestModelCannotCallAnL3Tool(t *testing.T) {
	shop := newFakeShop()
	turn, res := runModel(t, shop, AssistantTurnInput{Messages: say("buy it"), State: composition.State{CartID: "c1"}}, 0,
		step("update_cart", "cartId", "c1", "lines", []any{}), step("create_cart"), step("prepare_checkout", "cartId", "c1"))
	for _, r := range res {
		expectRefused(t, r, "tool-not-offered")
	}
	if len(shop.calls) != 0 || turn.Source != views.SourceModel {
		t.Fatalf("calls %v turn %+v", shop.calls, turn)
	}
}

func TestToolBudgetIsEnforced(t *testing.T) {
	shop := newFakeShop()
	_, res := runModel(t, shop, AssistantTurnInput{Messages: say("kettle")}, 2,
		step("search_catalog", "query", "a"), step("search_catalog", "query", "b"), step("search_catalog", "query", "c"))
	if res[0].err != nil || res[1].err != nil {
		t.Fatalf("results %+v", res)
	}
	expectRefused(t, res[2], "tool-budget-exhausted")
	if len(shop.queries) != 2 {
		t.Fatalf("searches = %d", len(shop.queries))
	}
}

func TestRepeatedCallIsRefused(t *testing.T) {
	shop := newFakeShop()
	_, res := runModel(t, shop, AssistantTurnInput{Messages: say("kettle")}, 0,
		step("get_product", "productId", "p1"), step("get_product", "productId", "p1"))
	expectRefused(t, res[1], "repeated-tool-call")
	if len(shop.calls) != 1 {
		t.Fatalf("calls = %v", shop.calls)
	}
}

func TestCartToolsReadOnlyTheShoppersCart(t *testing.T) {
	shop := newFakeShop()
	_, res := runModel(t, shop, AssistantTurnInput{Messages: say("my cart?")}, 0, step("get_cart"), step("rank_delivery_options"))
	if res[0].out != `{"message":"The shopper has no cart yet."}` || res[1].out != res[0].out || len(shop.calls) != 0 {
		t.Fatalf("no cookie cart: %+v, calls %v", res, shop.calls)
	}
	in := AssistantTurnInput{Messages: say("my cart?"), State: composition.State{CartID: "c1"}}
	_, res = runModel(t, shop, in, 0, step("get_cart", "cartId", "c2"), step("get_cart", "cartId", "c1"), step("rank_delivery_options"))
	expectRefused(t, res[0], "validation-failed")
	if res[1].err != nil || res[2].err != nil || !reflect.DeepEqual(shop.calls, []string{"ReadCart:c1", "RankDelivery:c1"}) {
		t.Fatalf("results %+v calls %v", res, shop.calls)
	}
}

func TestAReadyCartHandsOffToCheckout(t *testing.T) {
	shop := newFakeShop()
	shop.cart.Readiness.Ready = true
	turn, _ := runModel(t, shop, AssistantTurnInput{Messages: say("ready?"), State: composition.State{CartID: "c1"}}, 0, step("get_cart"))
	if turn.Handoff == nil || *turn.Handoff != (views.AssistantHandoff{Kind: "checkout", Path: "/checkout"}) {
		t.Fatalf("handoff = %+v", turn.Handoff)
	}
	shop.cart.Lines = nil
	turn, _ = runModel(t, shop, AssistantTurnInput{Messages: say("ready?"), State: composition.State{CartID: "c1"}}, 0, step("get_cart"))
	if turn.Handoff != nil {
		t.Fatalf("an empty cart is not ready: %+v", turn.Handoff)
	}
}

func TestOrderToolsTakeOnlyAnIDTheShopperWrote(t *testing.T) {
	shop := newFakeShop()
	in := AssistantTurnInput{Messages: say("Where is ord-5001?")}
	_, res := runModel(t, shop, in, 0, step("get_order_status", "orderId", "ord-5001"), step("suggest_reorder", "orderId", "ord-5001"),
		step("get_order_status", "orderId", "ord-7"), step("suggest_reorder", "orderId", "ord-7"))
	if res[0].err != nil || res[1].err != nil || !strings.Contains(res[0].out, `"status":"SHIPPED"`) {
		t.Fatalf("results %+v", res)
	}
	expectRefused(t, res[2], "validation-failed")
	expectRefused(t, res[3], "validation-failed")
	if !reflect.DeepEqual(shop.calls, []string{"OrderStatus:ord-5001", "SuggestReorder:ord-5001"}) {
		t.Fatalf("calls = %v", shop.calls)
	}
}

func TestProposeCartLineRefusals(t *testing.T) {
	shop := newFakeShop()
	turn, res := runModel(t, shop, AssistantTurnInput{Messages: say("kettle")}, 0,
		step("propose_cart_line", "productId", "p9", "quantity", 1.0, "reason", "r"),
		step("propose_cart_line", "productId", "p1", "quantity", 100.0, "reason", "r"),
		step("propose_cart_line", "productId", "nope", "quantity", 1.0, "reason", "r"),
		step("propose_cart_line", "productId", "p1", "quantity", "two", "reason", "r"))
	expectRefused(t, res[0], "validation-failed")
	expectRefused(t, res[1], "validation-failed")
	expectRefused(t, res[2], "not-found")
	expectRefused(t, res[3], "validation-failed")
	if len(turn.Proposals) != 0 || turn.Handoff != nil {
		t.Fatalf("turn = %+v", turn)
	}
}

func TestSearchAndProductArguments(t *testing.T) {
	shop := newFakeShop()
	_, res := runModel(t, shop, AssistantTurnInput{Messages: say("kettle"), PostalPrefix: "787"}, 0,
		step("search_catalog", "query", "kettle", "limit", 11.0), step("search_catalog", "shopperId", "s1"),
		step("get_product", "productId", "p1"), step("get_product", "productId", "p1", "postalCode", "10001"))
	expectRefused(t, res[0], "validation-failed")
	expectRefused(t, res[1], "validation-failed")
	if res[2].err != nil || res[3].err != nil || !reflect.DeepEqual(shop.postals, []string{"787", "10001"}) {
		t.Fatalf("results %+v postals %v", res, shop.postals)
	}
}

func TestToolFailuresUseTheEdgeSlugs(t *testing.T) {
	for err, want := range map[error]string{
		composition.UpstreamError(composition.ErrUpstreamTimeout, composition.ShoppingCart):     "gateway-timeout: ",
		composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ShoppingCart): "upstream-unavailable: ",
		context.Canceled: "internal-error: ",
	} {
		shop := newFakeShop()
		shop.readErr = err
		_, res := runModel(t, shop, AssistantTurnInput{Messages: say("cart"), State: composition.State{CartID: "c1"}}, 0, step("get_cart"))
		if res[0].err == nil || !strings.HasPrefix(res[0].err.Error(), want) {
			t.Errorf("%v -> %v, want %q", err, res[0].err, want)
		}
	}
}

func TestMalformedArgumentsAndFailingReads(t *testing.T) {
	shop := newFakeShop()
	shop.searchErr = composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ProductDiscovery)
	in := AssistantTurnInput{Messages: say("ord-1 please"), State: composition.State{CartID: "c1"}}
	_, res := runModel(t, shop, in, 0, step("search_catalog", "query", "x"), step("get_product", "productId", "nope"),
		step("get_cart", "cartId", 7.0), step("get_order_status", "orderId", true), step("propose_cart_line", "productId", "nope", "quantity", 1.0, "reason", "r"),
		step("get_product", "productId", "p1", "extra", 1.0), step("not_a_tool", "x", func() {}))
	for i, want := range []string{"upstream-unavailable", "not-found", "validation-failed", "validation-failed", "not-found", "validation-failed", "tool-not-offered"} {
		expectRefused(t, res[i], want)
	}
}

func TestALongReplyIsCut(t *testing.T) {
	r := &scriptedReasoner{reply: strings.Repeat("é", maxReplyRunes+10)}
	turn, err := newTestAssistant(newFakeShop(), r, 0).TakeAssistantTurn(context.Background(), AssistantTurnInput{Messages: say("x")})
	if err != nil || len([]rune(turn.Reply)) != maxReplyRunes {
		t.Fatalf("reply has %d runes, err %v", len([]rune(turn.Reply)), err)
	}
}
