package usecases

import (
	"context"
	"sync"

	"github.com/IQVO/storefront-bff/internal/application/ports"
	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
)

// fakeShop is a scripted AssistantShop that records every call.
type fakeShop struct {
	mu        sync.Mutex
	hits      []views.ProductHit
	products  map[string]views.Product
	cart      views.Cart
	searchErr error
	readErr   error
	calls     []string
	queries   []SearchParams
	postals   []string
}

func usd(minor int64) *views.Money { return &views.Money{AmountMinor: minor, Currency: "USD"} }

func newFakeShop() *fakeShop {
	return &fakeShop{
		hits: []views.ProductHit{
			{CatalogItemID: "p1", Title: "Steel Kettle", EffectivePrice: usd(1999), InStock: true, Purchasable: true},
			{CatalogItemID: "p2", Title: "Glass Kettle", EffectivePrice: usd(2999), InStock: true, Purchasable: true},
			{CatalogItemID: "p3", Title: "Unpriced Kettle"},
		},
		products: map[string]views.Product{
			"p1": {CatalogItemID: "p1", Title: "Steel Kettle", EffectivePrice: usd(1999), InStock: true, Purchasable: true},
			"p9": {CatalogItemID: "p9", Title: "Gone Kettle", EffectivePrice: usd(999), Purchasable: true},
		},
		cart: views.Cart{CartID: "c1", State: "OPEN", Lines: []views.Line{{CatalogItemID: "p1", Quantity: 1}}},
	}
}

func (f *fakeShop) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeShop) SearchCatalog(_ context.Context, p SearchParams) (views.SearchResult, error) {
	f.record("SearchCatalog")
	f.queries = append(f.queries, p)
	if f.searchErr != nil {
		return views.SearchResult{}, f.searchErr
	}
	return views.SearchResult{Items: f.hits}, nil
}

func (f *fakeShop) ProductForDestination(_ context.Context, id, postal string) (views.ProductDetail, error) {
	f.record("ProductForDestination:" + id)
	f.postals = append(f.postals, postal)
	p, ok := f.products[id]
	if !ok {
		return views.ProductDetail{}, &RefusalError{Status: 404, Slug: "not-found", Title: "Not found"}
	}
	return views.ProductDetail{Product: p, Messages: []views.Message{}}, nil
}

func (f *fakeShop) ReadCart(_ context.Context, id string) (views.Cart, error) {
	f.record("ReadCart:" + id)
	return f.cart, f.readErr
}

func (f *fakeShop) OrderStatus(_ context.Context, id, _ string) (views.Order, error) {
	f.record("OrderStatus:" + id)
	return views.Order{OrderID: id, Status: "SHIPPED"}, nil
}

func (f *fakeShop) RankDelivery(_ context.Context, id string) (views.DeliveryRanking, error) {
	f.record("RankDelivery:" + id)
	return views.DeliveryRanking{CartID: id}, nil
}

func (f *fakeShop) SuggestReorder(_ context.Context, id string) (views.ReorderSuggestion, error) {
	f.record("SuggestReorder:" + id)
	return views.ReorderSuggestion{OrderID: id}, nil
}

// toolStep is one tool call a scripted reasoner makes.
type toolStep struct {
	tool string
	args map[string]any
}

// toolResult is what the invoker answered to one step.
type toolResult struct {
	out string
	err error
}

// scriptedReasoner plays a model: it makes the scripted tool calls through the
// turn's invoker, then answers reply (or fails with err, or waits out the
// deadline when hang is set).
type scriptedReasoner struct {
	steps   []toolStep
	reply   string
	err     error
	hang    bool
	brief   reasoning.Brief
	results []toolResult
	// in and out are the tokens every Converse reports (also on failure).
	in, out int64
	calls   int
}

var _ ports.Reasoner = (*scriptedReasoner)(nil)

func (s *scriptedReasoner) Converse(ctx context.Context, b reasoning.Brief, inv ports.ToolInvoker) (reasoning.Reply, error) {
	s.brief = b
	s.calls++
	for _, st := range s.steps {
		out, err := inv.Invoke(ctx, st.tool, st.args)
		s.results = append(s.results, toolResult{out: out, err: err})
	}
	spent := reasoning.Reply{InputTokens: s.in, OutputTokens: s.out}
	if s.hang {
		<-ctx.Done()
		return spent, ctx.Err()
	}
	if s.err != nil {
		return spent, s.err
	}
	spent.Text, spent.Model = s.reply, "scripted"
	return spent, nil
}

func say(texts ...string) []assistant.Message {
	var out []assistant.Message
	for i, t := range texts {
		role := assistant.RoleShopper
		if i%2 == 1 {
			role = assistant.RoleAssistant
		}
		out = append(out, assistant.Message{Role: role, Text: t})
	}
	return out
}

func newTestAssistant(shop AssistantShop, r ports.Reasoner, maxCalls int) *Assistant {
	a := NewAssistant(shop, AssistantConfig{Reasoner: r, Model: "test-model", MaxToolCalls: maxCalls})
	a.newID = func() string { return "turn-1" }
	return a
}
