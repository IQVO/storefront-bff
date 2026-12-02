// Package views holds the shopper-shaped read models of the agent surface and
// the pure parsers that build them from the upstream answers. A parser names
// every field it keeps, so a field it does not name (a shopper id, a saved
// address, anything a provider adds later) never reaches an agent: the safe
// shape is the default, not a filter run afterwards.
package views

import (
	"encoding/json"
	"errors"
)

// ErrMalformed marks an upstream answer that is not the document its contract
// promises (not JSON, or without its identifying field).
var ErrMalformed = errors.New("upstream answer is malformed")

// Money is an amount in minor units of a currency.
type Money struct {
	AmountMinor int64  `json:"amountMinor"`
	Currency    string `json:"currency"`
}

// Line is one cart line.
type Line struct {
	CatalogItemID string `json:"catalogItemId"`
	Quantity      int    `json:"quantity"`
}

// Message is one deterministic statement: a stable code and a fixed text.
type Message struct {
	Type string `json:"type"`
	Code string `json:"code"`
	Text string `json:"text"`
}

// --- catalog -------------------------------------------------------------------

// ProductHit is one search result.
type ProductHit struct {
	CatalogItemID  string `json:"catalogItemId"`
	Title          string `json:"title"`
	CategoryID     string `json:"categoryId,omitempty"`
	EffectivePrice *Money `json:"effectivePrice,omitempty"`
	InStock        bool   `json:"inStock"`
	Purchasable    bool   `json:"purchasable"`
}

// SearchResult is one page of search results.
type SearchResult struct {
	Items      []ProductHit `json:"items"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

// Product is the product detail an agent may show.
type Product struct {
	CatalogItemID  string   `json:"catalogItemId"`
	Title          string   `json:"title"`
	Description    string   `json:"description,omitempty"`
	Bullets        []string `json:"bullets"`
	CategoryID     string   `json:"categoryId,omitempty"`
	CategoryPath   []string `json:"categoryPath"`
	EffectivePrice *Money   `json:"effectivePrice,omitempty"`
	ListPrice      *Money   `json:"listPrice,omitempty"`
	InStock        bool     `json:"inStock"`
	Purchasable    bool     `json:"purchasable"`
	Hazmat         bool     `json:"hazmat"`
	Fragile        bool     `json:"fragile"`
}

// EstimateOption is one advisory delivery option of a product for a
// destination; an estimate is not an offer and promises nothing.
type EstimateOption struct {
	Tier         string   `json:"tier"`
	WindowStart  string   `json:"windowStart"`
	WindowEnd    string   `json:"windowEnd"`
	TimeZone     string   `json:"timeZone,omitempty"`
	Basis        string   `json:"basis,omitempty"`
	Confidence   *float64 `json:"confidence,omitempty"`
	OrderByAt    string   `json:"orderByAt,omitempty"`
	CapacityBand string   `json:"capacityBand,omitempty"`
}

// EstimateConstraint says why a tier (or the whole item) has no option.
type EstimateConstraint struct {
	Tier string `json:"tier,omitempty"`
	Code string `json:"code"`
}

// DeliveryEstimate is the advisory delivery estimate of one product.
type DeliveryEstimate struct {
	DestinationPostalPrefix string               `json:"destinationPostalPrefix"`
	ComputedAt              string               `json:"computedAt,omitempty"`
	Options                 []EstimateOption     `json:"options"`
	Constraints             []EstimateConstraint `json:"constraints"`
}

// ProductDetail is a product with, when a destination was given, its price
// and an advisory delivery estimate for that destination.
type ProductDetail struct {
	Product  Product           `json:"product"`
	Delivery *DeliveryEstimate `json:"delivery,omitempty"`
	Messages []Message         `json:"messages"`
}

// --- cart ------------------------------------------------------------------------

// Offer is one quoted delivery offer of a shipment group.
type Offer struct {
	OfferID           string `json:"offerId"`
	Tier              string `json:"tier"`
	DeliverByEarliest string `json:"deliverByEarliest"`
	DeliverByLatest   string `json:"deliverByLatest"`
	ExpiresAt         string `json:"expiresAt"`
	CapacityBand      string `json:"capacityBand,omitempty"`
}

// QuoteGroup is one shipment group of a cart's delivery quote.
type QuoteGroup struct {
	GroupNo int     `json:"groupNo"`
	LineNos []int   `json:"lineNos"`
	Offers  []Offer `json:"offers"`
}

// Selection is the offer chosen for a shipment group.
type Selection struct {
	GroupNo int    `json:"groupNo"`
	OfferID string `json:"offerId"`
}

// Estimate is the labelled, non-binding total of a cart.
type Estimate struct {
	Currency         string `json:"currency"`
	ItemsMinor       int64  `json:"itemsMinor"`
	DeliveryMinor    int64  `json:"deliveryMinor"`
	TaxMinor         int64  `json:"taxMinor"`
	TotalMinor       int64  `json:"totalMinor"`
	EstimateComplete bool   `json:"estimateComplete"`
}

// Readiness says whether the cart can go to checkout.
type Readiness struct {
	Ready             bool `json:"ready"`
	AllGroupsSelected bool `json:"allGroupsSelected"`
	NoOfferExpired    bool `json:"noOfferExpired"`
}

// Cart is a cart as an agent sees it: lines, the coarse destination, the
// delivery quote with the selections, the non-binding estimate and readiness.
// The cart's owner (a shopper id) is not part of it.
type Cart struct {
	CartID                  string       `json:"cartId"`
	State                   string       `json:"state"`
	Lines                   []Line       `json:"lines"`
	DestinationPostalPrefix string       `json:"destinationPostalPrefix,omitempty"`
	Selections              []Selection  `json:"selections"`
	DeliveryGroups          []QuoteGroup `json:"deliveryGroups"`
	QuotedAt                string       `json:"quotedAt,omitempty"`
	Estimate                *Estimate    `json:"estimate,omitempty"`
	Readiness               Readiness    `json:"readiness"`
	Version                 int64        `json:"version"`
}

// HasQuote reports whether the cart carries a delivery quote with groups.
func (c Cart) HasQuote() bool { return len(c.DeliveryGroups) > 0 }

type wireCart struct {
	CartID                  string      `json:"cartId"`
	State                   string      `json:"state"`
	Lines                   []Line      `json:"lines"`
	DestinationPostalPrefix *string     `json:"destinationPostalPrefix"`
	Selections              []Selection `json:"selections"`
	DeliveryQuote           *struct {
		QuotedAt string       `json:"quotedAt"`
		Groups   []QuoteGroup `json:"groups"`
	} `json:"deliveryQuote"`
	Estimate          *Estimate `json:"estimate"`
	CheckoutReadiness Readiness `json:"checkoutReadiness"`
	Version           int64     `json:"version"`
}

// ParseCart builds a Cart from the shopping-cart answer.
func ParseCart(body []byte) (Cart, error) {
	var w wireCart
	if err := json.Unmarshal(body, &w); err != nil || w.CartID == "" {
		return Cart{}, ErrMalformed
	}
	c := Cart{
		CartID: w.CartID, State: w.State, Lines: w.Lines, Selections: w.Selections,
		Estimate: w.Estimate, Readiness: w.CheckoutReadiness, Version: w.Version,
	}
	if w.DestinationPostalPrefix != nil {
		c.DestinationPostalPrefix = *w.DestinationPostalPrefix
	}
	if w.DeliveryQuote != nil {
		c.QuotedAt, c.DeliveryGroups = w.DeliveryQuote.QuotedAt, w.DeliveryQuote.Groups
	}
	if c.Lines == nil {
		c.Lines = []Line{}
	}
	if c.Selections == nil {
		c.Selections = []Selection{}
	}
	if c.DeliveryGroups == nil {
		c.DeliveryGroups = []QuoteGroup{}
	}
	for i := range c.DeliveryGroups {
		if c.DeliveryGroups[i].LineNos == nil {
			c.DeliveryGroups[i].LineNos = []int{}
		}
		if c.DeliveryGroups[i].Offers == nil {
			c.DeliveryGroups[i].Offers = []Offer{}
		}
	}
	return c, nil
}

// --- delivery ranking ------------------------------------------------------------

// RankedOffer is an offer with its position and its delivery charge.
type RankedOffer struct {
	Rank              int    `json:"rank"`
	OfferID           string `json:"offerId"`
	Tier              string `json:"tier"`
	DeliverByEarliest string `json:"deliverByEarliest"`
	DeliverByLatest   string `json:"deliverByLatest"`
	ExpiresAt         string `json:"expiresAt"`
	CapacityBand      string `json:"capacityBand,omitempty"`
	Charge            *Money `json:"charge,omitempty"`
	FreeOver          *Money `json:"freeOver,omitempty"`
	Selected          bool   `json:"selected"`
}

// GroupRanking is the ranking of one shipment group's offers.
type GroupRanking struct {
	GroupNo            int           `json:"groupNo"`
	LineNos            []int         `json:"lineNos"`
	Ranked             []RankedOffer `json:"ranked"`
	ExpiredOfferIDs    []string      `json:"expiredOfferIds"`
	RecommendedOfferID string        `json:"recommendedOfferId,omitempty"`
}

// DeliveryRanking is the deterministic ranking of a cart's quoted delivery
// offers. It changes nothing; choosing is update_cart's job.
type DeliveryRanking struct {
	CartID                  string         `json:"cartId"`
	DestinationPostalPrefix string         `json:"destinationPostalPrefix,omitempty"`
	Basis                   string         `json:"basis"`
	Groups                  []GroupRanking `json:"groups"`
	Messages                []Message      `json:"messages"`
}

// --- checkout preparation ---------------------------------------------------------

// CheckoutPreparation is the answer of prepare_checkout: a status, the
// messages behind it and, for an open cart, the web storefront URL where the
// shopper continues. The shopper confirms there; nothing here places an order.
type CheckoutPreparation struct {
	CartID      string    `json:"cartId"`
	Status      string    `json:"status"`
	Messages    []Message `json:"messages"`
	ContinueURL string    `json:"continueUrl,omitempty"`
	Cart        Cart      `json:"cart"`
}

// CartUpdate is the answer of update_cart: the cart after the replacement and
// what could not be done on the way.
type CartUpdate struct {
	Cart     Cart      `json:"cart"`
	Messages []Message `json:"messages"`
}

// --- reorder suggestion -------------------------------------------------------------

// ReorderLine is one suggested cart line of a past order, checked against the
// catalog as it is today. Its CatalogItemID and Quantity are exactly what
// update_cart takes as a line; the flags say whether to send it.
type ReorderLine struct {
	CatalogItemID string `json:"catalogItemId"`
	Title         string `json:"title,omitempty"`
	Quantity      int    `json:"quantity"`
	// Available is true when the product can be put in a cart today: it
	// exists, is purchasable and is in stock.
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailableReason,omitempty"`
	// CurrentPriceChanged is true when the current effective price is not the
	// list price. The order carries no unit price to compare against, so the
	// caller who needs a change since the purchase compares effectivePrice with
	// what the shopper paid.
	CurrentPriceChanged bool   `json:"currentPriceChanged"`
	EffectivePrice      *Money `json:"effectivePrice,omitempty"`
	ListPrice           *Money `json:"listPrice,omitempty"`
}

// ReorderSuggestion is the answer of suggest_reorder: the lines of one past
// order as suggested cart lines. It changes nothing: no cart is created or
// updated; the caller sends the lines it wants to update_cart.
type ReorderSuggestion struct {
	OrderID  string        `json:"orderId"`
	Lines    []ReorderLine `json:"lines"`
	Messages []Message     `json:"messages"`
}

// --- products with delivery -------------------------------------------------------------

// ProductWithDelivery is one search hit with the advisory delivery estimate
// of one unit for the destination. A product whose estimate could not be had
// still answers, with a message and no delivery.
type ProductWithDelivery struct {
	CatalogItemID  string            `json:"catalogItemId"`
	Title          string            `json:"title"`
	CategoryID     string            `json:"categoryId,omitempty"`
	EffectivePrice *Money            `json:"effectivePrice,omitempty"`
	InStock        bool              `json:"inStock"`
	Purchasable    bool              `json:"purchasable"`
	Delivery       *DeliveryEstimate `json:"delivery,omitempty"`
	Messages       []Message         `json:"messages"`
}

// ProductsWithDelivery is the answer of the find-products-with-delivery agent
// skill: the matching products in the catalog's own order, each with its
// delivery estimate for the coarse destination (a postal prefix).
type ProductsWithDelivery struct {
	DestinationPostalPrefix string                `json:"destinationPostalPrefix"`
	Products                []ProductWithDelivery `json:"products"`
	Messages                []Message             `json:"messages"`
}
