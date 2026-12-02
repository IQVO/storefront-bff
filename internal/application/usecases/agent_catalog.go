package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// --- search and product ------------------------------------------------------------

// SearchParams are the filters of search_catalog. Zero values mean "not set".
type SearchParams struct {
	Query      string
	CategoryID string
	InStock    *bool
	PriceMin   *int64
	PriceMax   *int64
	Sort       string
	Limit      int
	Cursor     string
}

const (
	maxSearchText   = 200
	maxSearchLimit  = 50
	maxCursorLength = 512
)

// SearchCatalog relays GET /products with the validated filters.
func (g *Gateway) SearchCatalog(ctx context.Context, p SearchParams) (views.SearchResult, error) {
	q, err := p.query()
	if err != nil {
		return views.SearchResult{}, err
	}
	out, err := g.SearchProducts(ctx, q)
	if err != nil {
		return views.SearchResult{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.SearchResult{}, err
	}
	res, err := views.ParseSearch(out.Reply.Body)
	if err != nil {
		return views.SearchResult{}, malformed(composition.ProductDiscovery)
	}
	return res, nil
}

// query validates the filters and builds the upstream query string.
func (p SearchParams) query() (url.Values, error) {
	q := url.Values{}
	for _, f := range []struct {
		k, v string
		max  int
	}{{"q", p.Query, maxSearchText}, {"categoryId", p.CategoryID, 128}, {"sort", p.Sort, 32}, {"cursor", p.Cursor, maxCursorLength}} {
		if f.v == "" {
			continue
		}
		if len(f.v) > f.max || strings.ContainsRune(f.v, 0) {
			return nil, composition.Invalid(f.k + " is too long or malformed")
		}
		q.Set(f.k, f.v)
	}
	if p.InStock != nil {
		q.Set("inStock", strconv.FormatBool(*p.InStock))
	}
	for k, v := range map[string]*int64{"priceMin": p.PriceMin, "priceMax": p.PriceMax} {
		if v == nil {
			continue
		}
		if *v < 0 {
			return nil, composition.Invalid(k + " must not be negative")
		}
		q.Set(k, strconv.FormatInt(*v, 10))
	}
	if p.Limit != 0 {
		if p.Limit < 1 || p.Limit > maxSearchLimit {
			return nil, composition.Invalid(fmt.Sprintf("limit must be between 1 and %d", maxSearchLimit))
		}
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	return q, nil
}

// ProductForDestination reads a product (with its price) and, when a postal
// code is given, the advisory delivery estimate of one unit for that
// destination. The estimate is a query that stores nothing; when it cannot be
// had the product still answers, with a message saying so.
func (g *Gateway) ProductForDestination(ctx context.Context, productID, postalCode string) (views.ProductDetail, error) {
	if !composition.ValidID(productID) {
		return views.ProductDetail{}, composition.Invalid("product id is malformed")
	}
	prefix := ""
	if postalCode != "" {
		var ok bool
		if prefix, ok = composition.PostalPrefixOf(postalCode); !ok {
			return views.ProductDetail{}, composition.Invalid("postalCode needs at least three letters or digits")
		}
	}
	ctx, cancel := g.begin(ctx, composition.Query)
	defer cancel()
	out, err := g.GetProduct(ctx, productID)
	if err != nil {
		return views.ProductDetail{}, err
	}
	if err := mustBeOK(out); err != nil {
		return views.ProductDetail{}, err
	}
	product, err := views.ParseProduct(out.Reply.Body)
	if err != nil {
		return views.ProductDetail{}, malformed(composition.ProductDiscovery)
	}
	detail := views.ProductDetail{Product: product, Messages: []views.Message{}}
	if prefix == "" {
		return detail, nil
	}
	body, err := json.Marshal(deliveryEstimatesRequest{PostalPrefix: prefix, Items: []estimateItem{{CatalogItemID: productID, Quantity: 1}}})
	if err != nil {
		return views.ProductDetail{}, err
	}
	est, err := g.DeliveryEstimates(ctx, body)
	if err != nil && !isSoft(err) {
		return views.ProductDetail{}, err
	}
	if err == nil && est.Reply.OK() {
		if de, perr := views.ParseEstimate(est.Reply.Body); perr == nil {
			detail.Delivery = &de
			return detail, nil
		}
	}
	detail.Messages = append(detail.Messages, views.Message{Type: composition.MessageWarning, Code: "delivery-estimate-unavailable",
		Text: "The delivery estimate for this destination is unavailable right now; the product details are still current."})
	return detail, nil
}

// isSoft reports an upstream failure a composed answer can survive: the
// dependency is down or slow, which is not the caller's mistake. A cancelled
// context is not soft.
func isSoft(err error) bool {
	return errors.Is(err, composition.ErrUpstreamTimeout) || errors.Is(err, composition.ErrUpstreamUnavailable)
}
