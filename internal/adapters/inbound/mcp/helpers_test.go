package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/IQVO/storefront-bff/internal/adapters/inbound/mcp"
	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
)

const webURL = "https://shop.example"

// fakeShop is a scripted Shop: it records the arguments each use case got and
// answers with the configured view or error.
type fakeShop struct {
	search              usecases.SearchParams
	productID, postal   string
	cartID              string
	orderID, checkoutID string
	actor               usecases.Actor
	spec                usecases.CartSpec
	webBase             string
	calls               []string

	err error

	searchOut  views.SearchResult
	productOut views.ProductDetail
	cartOut    views.Cart
	orderOut   views.Order
	rankOut    views.DeliveryRanking
	updateOut  views.CartUpdate
	prepareOut views.CheckoutPreparation
	reorderOut views.ReorderSuggestion
}

func (f *fakeShop) SearchCatalog(_ context.Context, p usecases.SearchParams) (views.SearchResult, error) {
	f.calls, f.search = append(f.calls, "SearchCatalog"), p
	return f.searchOut, f.err
}

func (f *fakeShop) ProductForDestination(_ context.Context, id, postal string) (views.ProductDetail, error) {
	f.calls, f.productID, f.postal = append(f.calls, "ProductForDestination"), id, postal
	return f.productOut, f.err
}

func (f *fakeShop) ReadCart(_ context.Context, id string) (views.Cart, error) {
	f.calls, f.cartID = append(f.calls, "ReadCart"), id
	return f.cartOut, f.err
}

func (f *fakeShop) OrderStatus(_ context.Context, id, checkout string) (views.Order, error) {
	f.calls, f.orderID, f.checkoutID = append(f.calls, "OrderStatus"), id, checkout
	return f.orderOut, f.err
}

func (f *fakeShop) RankDelivery(_ context.Context, id string) (views.DeliveryRanking, error) {
	f.calls, f.cartID = append(f.calls, "RankDelivery"), id
	return f.rankOut, f.err
}

func (f *fakeShop) OpenAnonymousCart(_ context.Context, a usecases.Actor) (views.Cart, error) {
	f.calls, f.actor = append(f.calls, "OpenAnonymousCart"), a
	return f.cartOut, f.err
}

func (f *fakeShop) ReplaceCart(_ context.Context, a usecases.Actor, id string, spec usecases.CartSpec) (views.CartUpdate, error) {
	f.calls, f.actor, f.cartID, f.spec = append(f.calls, "ReplaceCart"), a, id, spec
	return f.updateOut, f.err
}

func (f *fakeShop) PrepareCheckout(_ context.Context, a usecases.Actor, id, base string) (views.CheckoutPreparation, error) {
	f.calls, f.actor, f.cartID, f.webBase = append(f.calls, "PrepareCheckout"), a, id, base
	return f.prepareOut, f.err
}

func (f *fakeShop) SuggestReorder(_ context.Context, id string) (views.ReorderSuggestion, error) {
	f.calls, f.orderID = append(f.calls, "SuggestReorder"), id
	return f.reorderOut, f.err
}

// connect returns a connected in-memory MCP client over the real server.
func connect(t *testing.T, shop inboundmcp.Shop) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	serverSession, err := inboundmcp.NewServer(inboundmcp.Deps{Shop: shop, WebURL: webURL}).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: transport/protocol error (want a tool result): %v", name, err)
	}
	return res
}

// ok calls a tool, requires success, and returns its structured content.
func ok(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res := call(t, session, name, args)
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", name, text(res))
	}
	sc, isMap := res.StructuredContent.(map[string]any)
	if !isMap {
		t.Fatalf("%s: structured content = %#v, want an object", name, res.StructuredContent)
	}
	// go-sdk 1.9 decodes the structured content with json.Number; the tests
	// compare numbers as float64, like any JSON client of the wire format
	out := map[string]any{}
	raw, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("%s: re-marshal structured content: %v", name, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: re-decode structured content: %v", name, err)
	}
	return out
}

func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, isText := c.(*sdk.TextContent); isText {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func callParams(name string, args map[string]any) *sdk.CallToolParams {
	return &sdk.CallToolParams{Name: name, Arguments: args}
}
