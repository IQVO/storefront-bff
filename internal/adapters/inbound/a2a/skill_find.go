package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
)

// findProductsArgs are the arguments of find_products_with_delivery. The names are
// the MCP names (query, postalCode, limit); there is no field for a shopper or an
// address, and the strict decoder refuses one.
type findProductsArgs struct {
	Query      string `json:"query"`
	PostalCode string `json:"postalCode"`
	Limit      int    `json:"limit"`
}

// findProducts is the L1 read skill: it runs the SAME use cases as the MCP tools
// search_catalog and get_product (usecases.Gateway.FindProductsWithDelivery composes
// them), so the allowlist, the budgets and the breaker are the same code, and it
// changes nothing.
func (d Deps) findProducts(ctx context.Context, rawArgs json.RawMessage) (skillDTO, *problem) {
	var args findProductsArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return skillDTO{}, problemInvalidArgument(fmt.Sprintf("arguments: %v", err))
	}
	if strings.TrimSpace(args.Query) == "" {
		return skillDTO{}, problemInvalidArgument("query is required")
	}
	if strings.TrimSpace(args.PostalCode) == "" {
		return skillDTO{}, problemInvalidArgument("postalCode is required: the delivery destination, of which only the first three letters or digits are used")
	}
	found, err := d.Shop.FindProductsWithDelivery(ctx, usecases.FindParams{Query: args.Query, PostalCode: args.PostalCode, Limit: args.Limit})
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	dto := toProductsDTO(found)
	return skillDTO{Products: &dto, summary: summarizeProducts(dto)}, nil
}
