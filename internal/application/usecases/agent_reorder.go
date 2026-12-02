package usecases

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// SuggestReorder turns the lines of a past order into suggested cart lines
// (suggest_reorder, L2). It reads the order through the same use case behind
// get_order_status (OrderStatus) and every distinct item through the one
// behind get_product (ProductForDestination, with no destination, so no
// estimate is asked), then lets the pure rules in composition decide:
// ReorderLines (merge, cap, limit), UnavailableReason and PriceAdjusted. It
// creates or updates no cart and makes no keyed call; the caller sends the
// lines it wants to update_cart.
//
// A product the catalog no longer knows (404) is an unavailable line, not a
// failure. A catalog that cannot answer (timeout, unavailable, any other
// refusal) fails the whole call: telling the shopper a product is gone when it
// merely could not be read would be a wrong answer. Nothing of the order but
// its lines is read out: no shopper, no destination, no address.
func (g *Gateway) SuggestReorder(ctx context.Context, orderID string) (views.ReorderSuggestion, error) {
	ctx, cancel := g.begin(ctx, composition.Query)
	defer cancel()
	order, err := g.OrderStatus(ctx, orderID, "")
	if err != nil {
		return views.ReorderSuggestion{}, err
	}
	lines := make([]composition.Line, 0, len(order.Lines))
	for _, l := range order.Lines {
		lines = append(lines, composition.Line{CatalogItemID: l.CatalogItemID, Quantity: l.Quantity})
	}
	plan := composition.ReorderLines(lines)
	suggested, err := g.checkReorderLines(ctx, plan.Lines)
	if err != nil {
		return views.ReorderSuggestion{}, err
	}
	return views.ReorderSuggestion{OrderID: order.OrderID, Lines: suggested, Messages: reorderMessages(plan)}, nil
}

// checkReorderLines reads every line's product at the same time (the order is
// bounded by the cart limit and by the query budget) and returns the lines in
// the order they were given. The failure of the first line, in line order,
// wins, whichever read finished first.
func (g *Gateway) checkReorderLines(ctx context.Context, lines []composition.Line) ([]views.ReorderLine, error) {
	out := make([]views.ReorderLine, len(lines))
	errs := make([]error, len(lines))
	var wg sync.WaitGroup
	for i, l := range lines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], errs[i] = g.checkReorderLine(ctx, l)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (g *Gateway) checkReorderLine(ctx context.Context, l composition.Line) (views.ReorderLine, error) {
	detail, err := g.ProductForDestination(ctx, l.CatalogItemID, "")
	var refusal *RefusalError
	if errors.As(err, &refusal) && refusal.Status == http.StatusNotFound {
		return views.ReorderLine{CatalogItemID: l.CatalogItemID, Quantity: l.Quantity, UnavailableReason: composition.ReasonProductNotFound}, nil
	}
	if err != nil {
		return views.ReorderLine{}, err
	}
	p := detail.Product
	reason := composition.UnavailableReason(true, p.InStock, p.Purchasable)
	return views.ReorderLine{
		CatalogItemID: l.CatalogItemID, Title: p.Title, Quantity: l.Quantity,
		Available: reason == "", UnavailableReason: reason,
		CurrentPriceChanged: composition.PriceAdjusted(toPrice(p.EffectivePrice), toPrice(p.ListPrice)),
		EffectivePrice:      p.EffectivePrice, ListPrice: p.ListPrice,
	}, nil
}

func toPrice(m *views.Money) *composition.Price {
	if m == nil {
		return nil
	}
	return &composition.Price{AmountMinor: m.AmountMinor, Currency: m.Currency}
}

// reorderMessages words what the pure rules cut, with fixed texts.
func reorderMessages(plan composition.ReorderPlan) []views.Message {
	out := []views.Message{}
	if len(plan.Capped) > 0 {
		out = append(out, views.Message{Type: composition.MessageWarning, Code: "reorder-quantity-capped",
			Text: fmt.Sprintf("The order held more of at least one item than a cart line allows; those lines are cut to the maximum of %d.", composition.MaxLineQuantity)})
	}
	if plan.Dropped > 0 {
		out = append(out, views.Message{Type: composition.MessageWarning, Code: "reorder-lines-truncated",
			Text: fmt.Sprintf("The order held more distinct items than a cart can; only the first %d are suggested.", composition.MaxCartLines)})
	}
	return out
}
