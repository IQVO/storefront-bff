package a2a

import (
	"fmt"

	"github.com/IQVO/storefront-bff/internal/application/views"
)

// problemBase is the namespace of the RFC 9457 `type` values: the SAME one the
// REST edge uses (internal/adapters/inbound/http/problems.go), so a delegating
// agent reads the identifier a REST caller would for an outcome both share.
const problemBase = "/problems/"

// problem is the RFC 7807-shaped rejection an agent client receives instead of
// a result: domain rejections and request-shape failures are business answers,
// not transport errors, so they travel in the message envelope.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Status int    `json:"status"`
}

// summary renders the one-line form used for the reply's text part.
func (p *problem) summary() string {
	if p.Detail == "" {
		return fmt.Sprintf("%s (%d)", p.Title, p.Status)
	}
	return fmt.Sprintf("%s (%d): %s", p.Title, p.Status, p.Detail)
}

// envelope is the structured payload of every skill answer: exactly one of Data
// (the skill's result) or Problem (why there is no result), plus the skill id
// the answer belongs to.
type envelope struct {
	Skill   string    `json:"skill"`
	Data    *skillDTO `json:"data,omitempty"`
	Problem *problem  `json:"problem,omitempty"`
}

// skillDTO is the union of the skill result DTOs: each skill fills its own
// field. Only the types below ever cross the message boundary.
type skillDTO struct {
	Products *productsDTO `json:"productsWithDelivery,omitempty"`
	Checkout *checkoutDTO `json:"checkoutPreparation,omitempty"`
	summary  string
}

// productDTO is one matching product with its advisory delivery estimate.
type productDTO struct {
	CatalogItemID  string                  `json:"catalogItemId"`
	Title          string                  `json:"title"`
	CategoryID     string                  `json:"categoryId,omitempty"`
	EffectivePrice *views.Money            `json:"effectivePrice,omitempty"`
	InStock        bool                    `json:"inStock"`
	Purchasable    bool                    `json:"purchasable"`
	Delivery       *views.DeliveryEstimate `json:"delivery,omitempty"`
	Messages       []views.Message         `json:"messages"`
}

// productsDTO is the answer of find_products_with_delivery.
type productsDTO struct {
	DestinationPostalPrefix string          `json:"destinationPostalPrefix"`
	Products                []productDTO    `json:"products"`
	Messages                []views.Message `json:"messages"`
}

// checkoutDTO is the answer of prepare_checkout: a status, the messages behind
// it and, for an open cart, the web storefront URL where the SHOPPER continues.
// Nothing here places an order.
type checkoutDTO struct {
	CartID      string          `json:"cartId"`
	Status      string          `json:"status"`
	Messages    []views.Message `json:"messages"`
	ContinueURL string          `json:"continueUrl,omitempty"`
}

func toProductsDTO(v views.ProductsWithDelivery) productsDTO {
	products := make([]productDTO, len(v.Products))
	for i, p := range v.Products {
		products[i] = productDTO{
			CatalogItemID: p.CatalogItemID, Title: p.Title, CategoryID: p.CategoryID, EffectivePrice: p.EffectivePrice,
			InStock: p.InStock, Purchasable: p.Purchasable, Delivery: p.Delivery, Messages: nonNil(p.Messages),
		}
	}
	return productsDTO{DestinationPostalPrefix: v.DestinationPostalPrefix, Products: products, Messages: nonNil(v.Messages)}
}

func toCheckoutDTO(v views.CheckoutPreparation) checkoutDTO {
	return checkoutDTO{CartID: v.CartID, Status: v.Status, Messages: nonNil(v.Messages), ContinueURL: v.ContinueURL}
}

func nonNil(m []views.Message) []views.Message {
	if m == nil {
		return []views.Message{}
	}
	return m
}

// summarizeProducts is the one-line text form of a find_products_with_delivery answer.
func summarizeProducts(p productsDTO) string {
	withEstimate := 0
	for _, x := range p.Products {
		if x.Delivery != nil {
			withEstimate++
		}
	}
	return fmt.Sprintf("%d products for destination %s, %d with a delivery estimate", len(p.Products), p.DestinationPostalPrefix, withEstimate)
}

// summarizeCheckout is the one-line text form of a prepare_checkout answer.
func summarizeCheckout(c checkoutDTO) string {
	if c.ContinueURL == "" {
		return fmt.Sprintf("%s: %s", c.CartID, c.Status)
	}
	return fmt.Sprintf("%s: %s, the shopper continues at %s", c.CartID, c.Status, c.ContinueURL)
}
