package usecases

import (
	"context"
	"errors"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// The handlers of the offered tools. Each one runs the same agent use case as
// the MCP tool of the same name; the cart and order ids come from the shopper,
// never from the model alone.

// maxAssistantSearch bounds one search_catalog page of the assistant.
const maxAssistantSearch = 10

type assistantSearchArgs struct {
	Query      string `json:"query"`
	CategoryID string `json:"categoryId"`
	InStock    *bool  `json:"inStock"`
	PriceMin   *int64 `json:"priceMin"`
	PriceMax   *int64 `json:"priceMax"`
	Sort       string `json:"sort"`
	Limit      int    `json:"limit"`
}

func (t *turnInvoker) searchCatalog(ctx context.Context, args map[string]any) (any, error) {
	var in assistantSearchArgs
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if in.Limit == 0 {
		in.Limit = assistant.MaxProducts
	}
	if in.Limit < 1 || in.Limit > maxAssistantSearch {
		return nil, composition.Invalid("limit must be between 1 and 10")
	}
	res, err := t.shop.SearchCatalog(ctx, SearchParams{Query: in.Query, CategoryID: in.CategoryID, InStock: in.InStock,
		PriceMin: in.PriceMin, PriceMax: in.PriceMax, Sort: in.Sort, Limit: in.Limit})
	if err != nil {
		return nil, err
	}
	for _, hit := range res.Items {
		t.showHit(hit)
	}
	return res, nil
}

type assistantProductArgs struct {
	ProductID  string `json:"productId"`
	PostalCode string `json:"postalCode"`
}

func (t *turnInvoker) getProduct(ctx context.Context, args map[string]any) (any, error) {
	var in assistantProductArgs
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	if in.PostalCode == "" {
		in.PostalCode = t.in.PostalPrefix
	}
	detail, err := t.shop.ProductForDestination(ctx, in.ProductID, in.PostalCode)
	if err != nil {
		return nil, err
	}
	p := detail.Product
	t.showHit(views.ProductHit{CatalogItemID: p.CatalogItemID, Title: p.Title, EffectivePrice: p.EffectivePrice,
		InStock: p.InStock, Purchasable: p.Purchasable})
	return detail, nil
}

type assistantCartArgs struct {
	CartID string `json:"cartId"`
}

// noCart is the answer of a cart tool when the shopper has no cart yet.
type noCart struct {
	Message string `json:"message"`
}

// noCartAnswer answers a cart tool that has no cart to read: the refusal, or
// a message that the shopper has none yet.
func noCartAnswer(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return noCart{Message: "The shopper has no cart yet."}, nil
}

// shoppersCart is the cart a cart tool may read: the one in the shopper's
// cookie. A different id from the model is refused.
func (t *turnInvoker) shoppersCart(args map[string]any) (string, error) {
	var in assistantCartArgs
	if err := decodeArgs(args, &in); err != nil {
		return "", err
	}
	if in.CartID != "" && in.CartID != t.in.State.CartID {
		return "", composition.Invalid("only the shopper's own cart can be read; omit cartId")
	}
	return t.in.State.CartID, nil
}

func (t *turnInvoker) getCart(ctx context.Context, args map[string]any) (any, error) {
	cartID, err := t.shoppersCart(args)
	if err != nil || cartID == "" {
		return noCartAnswer(err)
	}
	cart, err := t.shop.ReadCart(ctx, cartID)
	if err != nil {
		return nil, err
	}
	t.cartReady = cart.State == stateOpen && len(cart.Lines) > 0 && cart.Readiness.Ready
	return cart, nil
}

func (t *turnInvoker) rankDeliveryOptions(ctx context.Context, args map[string]any) (any, error) {
	cartID, err := t.shoppersCart(args)
	if err != nil || cartID == "" {
		return noCartAnswer(err)
	}
	return t.shop.RankDelivery(ctx, cartID)
}

type assistantOrderArgs struct {
	OrderID string `json:"orderId"`
}

// shoppersOrder is an order id the shopper typed in the conversation.
func (t *turnInvoker) shoppersOrder(args map[string]any) (string, error) {
	var in assistantOrderArgs
	if err := decodeArgs(args, &in); err != nil {
		return "", err
	}
	if !assistant.ShopperMentioned(t.in.Messages, in.OrderID) {
		return "", composition.Invalid("orderId must be an order id the shopper wrote in this conversation; ask the shopper for it")
	}
	return in.OrderID, nil
}

func (t *turnInvoker) getOrderStatus(ctx context.Context, args map[string]any) (any, error) {
	orderID, err := t.shoppersOrder(args)
	if err != nil {
		return nil, err
	}
	return t.shop.OrderStatus(ctx, orderID, "")
}

func (t *turnInvoker) suggestReorder(ctx context.Context, args map[string]any) (any, error) {
	orderID, err := t.shoppersOrder(args)
	if err != nil {
		return nil, err
	}
	return t.shop.SuggestReorder(ctx, orderID)
}

type assistantProposeArgs struct {
	ProductID string `json:"productId"`
	Quantity  int    `json:"quantity"`
	Reason    string `json:"reason"`
}

// proposedLine is the answer of propose_cart_line.
type proposedLine struct {
	ProductID string `json:"productId"`
	Quantity  int    `json:"quantity"`
	Note      string `json:"note"`
}

// proposeCartLine checks the product can be bought and records a proposal.
// It changes no cart: the shopper confirms it on the page.
func (t *turnInvoker) proposeCartLine(ctx context.Context, args map[string]any) (any, error) {
	var in assistantProposeArgs
	if err := decodeArgs(args, &in); err != nil {
		return nil, err
	}
	detail, err := t.shop.ProductForDestination(ctx, in.ProductID, "")
	if err != nil {
		return nil, err
	}
	p := detail.Product
	if !p.Purchasable || !p.InStock || p.EffectivePrice == nil {
		return nil, composition.Invalid("this product cannot be bought right now; do not propose it")
	}
	hit := views.ProductHit{CatalogItemID: p.CatalogItemID, Title: p.Title, EffectivePrice: p.EffectivePrice, InStock: true, Purchasable: true}
	var invalid *assistant.InvalidError
	if err := t.basket.Propose(assistant.Proposal{ProductID: p.CatalogItemID, Title: p.Title, Quantity: in.Quantity, Reason: in.Reason}); err != nil {
		if errors.As(err, &invalid) {
			return nil, composition.Invalid(invalid.Detail)
		}
		return nil, err
	}
	t.showHit(hit)
	return proposedLine{ProductID: p.CatalogItemID, Quantity: in.Quantity,
		Note: "Proposed to the shopper, who adds it with a click. Nothing was added to the cart."}, nil
}

// showHit keeps a priced product for the turn's answer.
func (t *turnInvoker) showHit(hit views.ProductHit) {
	if p, ok := productOfHit(hit); ok {
		t.basket.AddProduct(p)
	}
}

// productOfHit is the product a turn shows; a product without a price is not
// shown (the answer always states a price).
func productOfHit(hit views.ProductHit) (assistant.Product, bool) {
	if hit.EffectivePrice == nil || hit.CatalogItemID == "" {
		return assistant.Product{}, false
	}
	return assistant.Product{ID: hit.CatalogItemID, Title: hit.Title, PriceMinor: hit.EffectivePrice.AmountMinor,
		Currency: hit.EffectivePrice.Currency, InStock: hit.InStock, Purchasable: hit.Purchasable}, true
}
