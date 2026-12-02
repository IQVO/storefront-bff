package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// FindParams are the arguments of the find-products-with-delivery agent skill.
type FindParams struct {
	// Query is the free-text search (required, at most 200 characters).
	Query string
	// PostalCode is the delivery destination (required); only its first three
	// letters or digits are used, like everywhere on the agent surface.
	PostalCode string
	// Limit is how many products to return: 1 to MaxFindLimit, zero means
	// DefaultFindLimit.
	Limit int
}

// The page size of the skill: small on purpose, because every product costs one
// product read and one estimate.
const (
	DefaultFindLimit = 5
	MaxFindLimit     = 10
)

// FindProductsWithDelivery answers "what matches this, and when would it arrive
// there" (the L1 A2A skill find_products_with_delivery). It is built from the
// two use cases behind the MCP tools search_catalog (SearchCatalog) and
// get_product (ProductForDestination, which asks the advisory estimate for one
// unit and degrades it to a message), so the allowlist, budgets and breaker
// are the same code. It changes nothing and makes no keyed call.
//
// The products come in the catalog's own order. A product whose detail or
// estimate cannot be had keeps its search data and carries a
// delivery-estimate-unavailable warning; a cancelled call fails as a whole.
func (g *Gateway) FindProductsWithDelivery(ctx context.Context, p FindParams) (views.ProductsWithDelivery, error) {
	prefix, limit, err := p.validate()
	if err != nil {
		return views.ProductsWithDelivery{}, err
	}
	ctx, cancel := g.begin(ctx, composition.Query)
	defer cancel()
	found, err := g.SearchCatalog(ctx, SearchParams{Query: p.Query, Limit: limit})
	if err != nil {
		return views.ProductsWithDelivery{}, err
	}
	products := make([]views.ProductWithDelivery, len(found.Items))
	errs := make([]error, len(found.Items))
	var wg sync.WaitGroup
	for i, hit := range found.Items {
		wg.Add(1)
		go func() {
			defer wg.Done()
			products[i], errs[i] = g.withDelivery(ctx, hit, p.PostalCode)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return views.ProductsWithDelivery{}, err
		}
	}
	return views.ProductsWithDelivery{DestinationPostalPrefix: prefix, Products: products, Messages: []views.Message{}}, nil
}

// validate checks the arguments and returns the coarse destination and the page size.
func (p FindParams) validate() (prefix string, limit int, err error) {
	if strings.TrimSpace(p.Query) == "" {
		return "", 0, composition.Invalid("query is required")
	}
	prefix, ok := composition.PostalPrefixOf(p.PostalCode)
	if !ok {
		return "", 0, composition.Invalid("postalCode is required and needs at least three letters or digits")
	}
	limit = p.Limit
	if limit == 0 {
		limit = DefaultFindLimit
	}
	if limit < 1 || limit > MaxFindLimit {
		return "", 0, composition.Invalid(fmt.Sprintf("limit must be between 1 and %d", MaxFindLimit))
	}
	return prefix, limit, nil
}

func (g *Gateway) withDelivery(ctx context.Context, hit views.ProductHit, postalCode string) (views.ProductWithDelivery, error) {
	out := views.ProductWithDelivery{
		CatalogItemID: hit.CatalogItemID, Title: hit.Title, CategoryID: hit.CategoryID, EffectivePrice: hit.EffectivePrice,
		InStock: hit.InStock, Purchasable: hit.Purchasable, Messages: []views.Message{},
	}
	detail, err := g.ProductForDestination(ctx, hit.CatalogItemID, postalCode)
	if errors.Is(err, context.Canceled) {
		return out, err
	}
	if err != nil {
		out.Messages = append(out.Messages, views.Message{Type: composition.MessageWarning, Code: "delivery-estimate-unavailable",
			Text: "The delivery estimate for this product is unavailable right now; the search data is still current."})
		return out, nil
	}
	out.Delivery = detail.Delivery
	out.Messages = append(out.Messages, detail.Messages...)
	return out, nil
}
