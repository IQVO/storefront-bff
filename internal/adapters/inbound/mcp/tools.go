package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// Shop is the narrow port of this adapter: EXACTLY the agent use cases of the
// application layer (internal/application/usecases/agent.go), each built from
// the route use cases the REST edge calls. *usecases.Gateway implements it.
// There is no method to complete a checkout, to read or write a shopper, or to
// handle an address, so the adapter cannot offer one (docs/adr/0008).
type Shop interface {
	SearchCatalog(ctx context.Context, p usecases.SearchParams) (views.SearchResult, error)
	ProductForDestination(ctx context.Context, productID, postalCode string) (views.ProductDetail, error)
	ReadCart(ctx context.Context, cartID string) (views.Cart, error)
	OrderStatus(ctx context.Context, orderID, checkoutID string) (views.Order, error)
	RankDelivery(ctx context.Context, cartID string) (views.DeliveryRanking, error)
	OpenAnonymousCart(ctx context.Context, a usecases.Actor) (views.Cart, error)
	ReplaceCart(ctx context.Context, a usecases.Actor, cartID string, spec usecases.CartSpec) (views.CartUpdate, error)
	PrepareCheckout(ctx context.Context, a usecases.Actor, cartID, webBase string) (views.CheckoutPreparation, error)
	SuggestReorder(ctx context.Context, orderID string) (views.ReorderSuggestion, error)
}

// Deps is everything the MCP tools need, injected by the composition root.
type Deps struct {
	Shop Shop
	// WebURL is the absolute URL of the web storefront: the base of the
	// continue_url prepare_checkout returns.
	WebURL string
}

// --- inputs -------------------------------------------------------------------

type searchInput struct {
	Query      string `json:"query,omitempty" jsonschema:"optional free-text search, at most 200 characters"`
	CategoryID string `json:"categoryId,omitempty" jsonschema:"optional category id to restrict the search to, as returned in a result"`
	InStock    *bool  `json:"inStock,omitempty" jsonschema:"optional: true keeps only products that are in stock"`
	PriceMin   *int64 `json:"priceMin,omitempty" jsonschema:"optional lowest price in minor currency units (cents)"`
	PriceMax   *int64 `json:"priceMax,omitempty" jsonschema:"optional highest price in minor currency units (cents)"`
	Sort       string `json:"sort,omitempty" jsonschema:"optional sort order as the catalog names it; omitted means relevance"`
	Limit      int    `json:"limit,omitempty" jsonschema:"optional page size, 1 to 50; omitted means the catalog default"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"optional nextCursor of the previous page, passed back unchanged"`
}

type productInput struct {
	ProductID  string `json:"productId" jsonschema:"the catalog item id of the product, e.g. sku-9001"`
	PostalCode string `json:"postalCode,omitempty" jsonschema:"optional postal or ZIP code of the delivery destination; only its first three letters or digits are used. Omitted means no delivery estimate"`
}

type cartIDInput struct {
	CartID string `json:"cartId" jsonschema:"the cart id returned by create_cart, e.g. cart-7701"`
}

type orderInput struct {
	OrderID    string `json:"orderId" jsonschema:"the order id the shopper was given, e.g. ord-5001"`
	CheckoutID string `json:"checkoutId,omitempty" jsonschema:"optional checkout id that placed the order; when it did, the binding totals are included"`
}

type reorderInput struct {
	OrderID string `json:"orderId" jsonschema:"the id of the past order to suggest cart lines from, e.g. ord-5001"`
}

type createCartInput struct {
	IdempotencyKey string `json:"idempotencyKey" jsonschema:"a new random value (1 to 128 visible ASCII characters) for this one intended cart; reuse it only to retry the same call"`
}

type lineInput struct {
	CatalogItemID string `json:"catalogItemId" jsonschema:"the catalog item id of the product"`
	Quantity      int    `json:"quantity" jsonschema:"how many units, 1 to 99"`
}

type selectionInput struct {
	GroupNo int    `json:"groupNo" jsonschema:"the shipment group number of the quote, 1 or more"`
	OfferID string `json:"offerId" jsonschema:"the offerId chosen for that group, from the cart's deliveryGroups or rank_delivery_options"`
}

type updateCartInput struct {
	CartID             string           `json:"cartId" jsonschema:"the cart id returned by create_cart"`
	IdempotencyKey     string           `json:"idempotencyKey" jsonschema:"a new random value (1 to 128 visible ASCII characters) for this one intended update; reuse it only to retry the same call"`
	Lines              []lineInput      `json:"lines" jsonschema:"EVERY line the cart should hold, at most 50, each product once; lines not listed are removed and an empty list empties the cart"`
	PostalCode         string           `json:"postalCode,omitempty" jsonschema:"optional postal or ZIP code of the delivery destination; only its first three letters or digits are used. Omitted keeps the destination the cart has"`
	DeliverySelections []selectionInput `json:"deliverySelections,omitempty" jsonschema:"optional delivery offers to choose, one per shipment group, taken from an existing quote. Omitted keeps the current choices"`
}

type prepareInput struct {
	CartID         string `json:"cartId" jsonschema:"the cart id to prepare for the shopper"`
	IdempotencyKey string `json:"idempotencyKey" jsonschema:"a new random value (1 to 128 visible ASCII characters) for this one intended preparation; reuse it only to retry the same call"`
}

// --- registry -----------------------------------------------------------------

// registerTools adds the nine tools. The annotation literals are inlined per
// tool so a reader and the fleet's static authority sensor can see each one:
// read tools are read-only, idempotent and closed-world; write tools declare
// L3 and are not read-only. TestToolSurface pins the set and fails the build on
// any tool that could complete a purchase or touch a shopper or address.
func (d Deps) registerTools(server *mcp.Server) {
	d.registerReadTools(server)
	d.registerWriteTools(server)
}

// registerReadTools adds the L1 and L2 tools: they change nothing.
func (d Deps) registerReadTools(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "search_catalog",
		Description: "Search the storefront catalog. Returns one page of products with id, title, category, effective price (minor units), " +
			"inStock and purchasable, and nextCursor when there are more. Filter by free text, category, stock and a price range. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.searchCatalog)

	addTool(server, &mcp.Tool{
		Name: "get_product",
		Description: "Read one product: title, description, bullets, effective and list price (minor units), stock and purchasable flags. With a " +
			"postalCode it also returns an advisory delivery estimate for one unit (options per tier with their window, and why a tier has none); " +
			"an estimate is not an offer and promises nothing. If the estimate cannot be had the product still answers, with a message. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getProduct)

	addTool(server, &mcp.Tool{
		Name: "get_cart",
		Description: "Read a cart by id: state, lines, the coarse destination (a postal prefix), the delivery quote with its offers, the chosen " +
			"offers, the labelled non-binding estimate and whether the cart is ready for checkout. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getCart)

	addTool(server, &mcp.Tool{
		Name: "get_order_status",
		Description: "Read the status of an order by id: state, lines, each shipment group with its promised delivery window and tracking numbers, " +
			"and, when checkoutId names the checkout that placed it, the binding total. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getOrderStatus)

	addTool(server, &mcp.Tool{
		Name: "rank_delivery_options",
		Description: "Rank the quoted delivery offers of a cart, per shipment group. The order is computed by code, not by a model: " + composition.RankingBasis +
			". Rank 1 is the recommendation (recommendedOfferId); expired offers are listed apart and never recommended; each offer shows its delivery charge. " +
			"It changes nothing: choose with update_cart (deliverySelections). A cart with no quote returns a message saying to request one with update_cart.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.rankDeliveryOptions)

	addTool(server, &mcp.Tool{
		Name: "suggest_reorder",
		Description: "Suggest cart lines from a past order, for a shopper who wants it again. Reads the order and, for every distinct item, the product as it is today, and returns " +
			"suggested lines in the order's own order: catalogItemId and quantity (what update_cart takes), whether the item is available now (exists, purchasable, in stock; otherwise " +
			"unavailableReason), and currentPriceChanged (true when the effective price is not the list price; the order records no unit price, so compare effectivePrice with what the shopper paid). " +
			"Quantities of an item that appears on several order lines are summed and capped at 99; at most 50 items. Computed by code, deterministic. " +
			"It creates and updates NO cart: send the lines you want to update_cart, which replaces the whole cart. No shopper or address is read or returned. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.suggestReorder)

}

// registerWriteTools adds the L3 tools: they change the cart and take an idempotencyKey.
func (d Deps) registerWriteTools(server *mcp.Server) {
	closedWorld := false
	notDestructive := false
	destructive := true

	addTool(server, &mcp.Tool{
		Name: "create_cart",
		Description: "Create an empty cart that no shopper owns and return it (with its cartId). Changes state; the caller must hold the shopper's go-ahead. " +
			"Requires an idempotencyKey: retrying with the same key returns the same cart.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &notDestructive, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.createCart)

	addTool(server, &mcp.Tool{
		Name: "update_cart",
		Description: "REPLACE the whole cart: it ends up holding exactly the given lines (others are removed, quantities set, new ones added). With a " +
			"postalCode it sets the destination; when the lines or destination changed (or no quote exists) it requests a fresh delivery quote, and a quote that " +
			"cannot be had is reported as a message, not as a failure. With deliverySelections it chooses delivery offers from the quote. Send every line each " +
			"time. Changes state; the caller must hold the shopper's go-ahead. Requires an idempotencyKey: use a new one for each intended update; retrying the same " +
			"update with the same key is safe and continues where a failed call stopped, and a key reused for a different change to the same line is refused (idempotency-key-reused).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.updateCart)

	addTool(server, &mcp.Tool{
		Name: "prepare_checkout",
		Description: "Prepare a cart for the shopper to review and pay for on the web storefront. Requests a fresh delivery quote when the cart has none or one expired, " +
			"then returns a status (requires_escalation = ready, the shopper continues on the web; incomplete = see the messages for what to fix with update_cart; " +
			"not_open), the messages, and a continueUrl to give to the shopper. It does NOT place an order and nothing here can: the shopper signs in, chooses an " +
			"address and a payment method and confirms on the web page. Changes state; requires an idempotencyKey.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.prepareCheckout)
}

// addTool registers one tool. A handler error is mapped to the tool error the
// model sees (mapError), which the SDK turns into an isError tool result
// (never a transport/protocol failure).
func addTool[In, Out any](
	server *mcp.Server,
	tool *mcp.Tool,
	handle func(context.Context, In) (Out, error),
) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := handle(ctx, in)
		if err != nil {
			var zero Out
			return nil, zero, mapError(ctx, err)
		}
		return nil, out, nil
	})
}

// --- handlers -----------------------------------------------------------------

func (d Deps) searchCatalog(ctx context.Context, in searchInput) (views.SearchResult, error) {
	return d.Shop.SearchCatalog(ctx, usecases.SearchParams{
		Query: in.Query, CategoryID: in.CategoryID, InStock: in.InStock, PriceMin: in.PriceMin, PriceMax: in.PriceMax,
		Sort: in.Sort, Limit: in.Limit, Cursor: in.Cursor,
	})
}

func (d Deps) getProduct(ctx context.Context, in productInput) (views.ProductDetail, error) {
	return d.Shop.ProductForDestination(ctx, in.ProductID, in.PostalCode)
}

func (d Deps) getCart(ctx context.Context, in cartIDInput) (views.Cart, error) {
	return d.Shop.ReadCart(ctx, in.CartID)
}

func (d Deps) getOrderStatus(ctx context.Context, in orderInput) (views.Order, error) {
	return d.Shop.OrderStatus(ctx, in.OrderID, in.CheckoutID)
}

func (d Deps) rankDeliveryOptions(ctx context.Context, in cartIDInput) (views.DeliveryRanking, error) {
	return d.Shop.RankDelivery(ctx, in.CartID)
}

func (d Deps) suggestReorder(ctx context.Context, in reorderInput) (views.ReorderSuggestion, error) {
	return d.Shop.SuggestReorder(ctx, in.OrderID)
}

func (d Deps) createCart(ctx context.Context, in createCartInput) (views.Cart, error) {
	return d.Shop.OpenAnonymousCart(ctx, usecases.Actor{IdempotencyKey: in.IdempotencyKey})
}

func (d Deps) updateCart(ctx context.Context, in updateCartInput) (views.CartUpdate, error) {
	spec := usecases.CartSpec{PostalCode: in.PostalCode}
	for _, l := range in.Lines {
		spec.Lines = append(spec.Lines, composition.Line{CatalogItemID: l.CatalogItemID, Quantity: l.Quantity})
	}
	for _, s := range in.DeliverySelections {
		spec.Selections = append(spec.Selections, usecases.Selection{GroupNo: s.GroupNo, OfferID: s.OfferID})
	}
	return d.Shop.ReplaceCart(ctx, usecases.Actor{IdempotencyKey: in.IdempotencyKey}, in.CartID, spec)
}

func (d Deps) prepareCheckout(ctx context.Context, in prepareInput) (views.CheckoutPreparation, error) {
	return d.Shop.PrepareCheckout(ctx, usecases.Actor{IdempotencyKey: in.IdempotencyKey}, in.CartID, d.WebURL)
}
