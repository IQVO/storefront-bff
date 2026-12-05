package usecases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/IQVO/storefront-bff/internal/application/reasoning"
	"github.com/IQVO/storefront-bff/internal/application/views"
	"github.com/IQVO/storefront-bff/internal/domain/assistant"
	"github.com/IQVO/storefront-bff/internal/domain/composition"
)

// deterministic is the arbiter when no model answers: one catalog search for
// the words of the shopper's last message, the products it found, and a
// proposal only when exactly one product that can be bought matched.
func (a *Assistant) deterministic(ctx context.Context, turnID string, in AssistantTurnInput) (views.AssistantTurn, error) {
	query := assistant.SearchQuery(assistant.LastShopperText(in.Messages))
	b := &assistant.Basket{}
	if query != "" {
		res, err := a.shop.SearchCatalog(ctx, SearchParams{Query: query, Limit: assistant.MaxProducts})
		if err != nil {
			return views.AssistantTurn{}, edgeFailure(err)
		}
		for _, hit := range res.Items {
			if p, ok := productOfHit(hit); ok {
				b.AddProduct(p)
			}
		}
		if p, ok := assistant.DeterministicProposal(b.Products()); ok {
			_ = b.Propose(p)
		}
	}
	reply := assistant.DeterministicReply(query, len(b.Products()))
	return turnOf(turnID, reply, b, false, views.SourceDeterministic), nil
}

// edgeFailure keeps the edge failures (504, 503, 499) and turns an upstream
// refusal of the search into 503: the shopper's words are not an upstream
// request the page could correct.
func edgeFailure(err error) error {
	var refusal *RefusalError
	if errors.As(err, &refusal) {
		return composition.UpstreamError(composition.ErrUpstreamUnavailable, composition.ProductDiscovery)
	}
	return err
}

// brief is what the model is told about this turn besides its own prompt.
func (a *Assistant) brief(turnID string, in AssistantTurnInput) reasoning.Brief {
	facts := []string{fmt.Sprintf("You may make at most %d tool calls in this turn.", a.cfg.MaxToolCalls)}
	if in.PostalPrefix != "" {
		facts = append(facts, "The shopper's delivery destination postal prefix is "+in.PostalPrefix+".")
	} else {
		facts = append(facts, "The shopper has not given a delivery destination.")
	}
	if in.State.CartID != "" {
		facts = append(facts, "The shopper has a cart: get_cart reads it (no cartId needed).")
	} else {
		facts = append(facts, "The shopper has no cart yet.")
	}
	return reasoning.Brief{TurnID: turnID, Messages: in.Messages, Facts: facts, Tools: AssistantToolSpecs()}
}

// AssistantToolSpecs are the tools the model is offered, in catalogue order:
// the L1/L2 tools of the MCP surface under the same names, plus
// propose_cart_line. The fitness test compares the set with the MCP golden.
func AssistantToolSpecs() []reasoning.ToolSpec {
	var out []reasoning.ToolSpec
	for _, t := range assistant.Catalogue() {
		d := toolDocs[t.Name]
		out = append(out, reasoning.ToolSpec{Name: t.Name, Description: d.Description, Authority: t.Authority, InputSchema: d.schema()})
	}
	return out
}

// toolDoc is what the model reads about one tool: its description and the
// JSON schema of its arguments (always a closed object).
type toolDoc struct {
	Description string         `json:"description"`
	Properties  map[string]any `json:"properties"`
	Required    []string       `json:"required"`
}

// schema builds a fresh copy of the tool's argument schema.
func (d toolDoc) schema() map[string]any {
	s := map[string]any{"type": "object", "properties": d.Properties, "additionalProperties": false}
	if len(d.Required) > 0 {
		s["required"] = d.Required
	}
	return s
}

var toolDocs = decodeToolDocs(toolDocsJSON)

func decodeToolDocs(raw string) map[string]toolDoc {
	docs := map[string]toolDoc{}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil {
		panic("assistant tool docs: " + err.Error())
	}
	return docs
}

// toolDocsJSON describes the offered tools in the vocabulary of the MCP
// surface. Only the shopper's own cart and orders the shopper named are read.
const toolDocsJSON = `{
 "search_catalog": {"description": "Search the store's catalog. Returns products with id (catalogItemId), title, effective price in minor units, inStock and purchasable. Read-only.",
  "properties": {"query": {"type": "string", "description": "free-text search words, at most 200 characters"},
   "categoryId": {"type": "string", "description": "optional category id from a result"},
   "inStock": {"type": "boolean", "description": "true keeps only products in stock"},
   "priceMin": {"type": "integer", "description": "optional lowest price in minor units"},
   "priceMax": {"type": "integer", "description": "optional highest price in minor units"},
   "sort": {"type": "string", "enum": ["relevance", "price-asc", "price-desc", "title"]},
   "limit": {"type": "integer", "minimum": 1, "maximum": 10, "description": "optional page size (default 6)"}}},
 "get_product": {"description": "Read one product: description, bullets, effective and list price (minor units), stock, and an advisory delivery estimate for the shopper's destination. An estimate is not a promise. Read-only.",
  "properties": {"productId": {"type": "string", "description": "the catalogItemId of the product"},
   "postalCode": {"type": "string", "description": "optional destination; defaults to the shopper's"}},
  "required": ["productId"]},
 "get_cart": {"description": "Read the shopper's cart: lines, destination prefix, delivery quote and choices, the non-binding estimate and whether it is ready for checkout. Read-only.",
  "properties": {"cartId": {"type": "string", "description": "optional; only the shopper's own cart can be read, so omit it"}}},
 "get_order_status": {"description": "Read an order's status, shipment groups, promised windows and tracking numbers, by an order id the shopper wrote in this conversation. Read-only.",
  "properties": {"orderId": {"type": "string", "description": "an order id the shopper wrote, e.g. ord-5001"}},
  "required": ["orderId"]},
 "rank_delivery_options": {"description": "Rank the quoted delivery offers of the shopper's cart per shipment group; the order is computed by code: ` + composition.RankingBasis + `. Changes nothing.",
  "properties": {"cartId": {"type": "string", "description": "optional; only the shopper's own cart can be read, so omit it"}}},
 "suggest_reorder": {"description": "Suggest the lines of a past order (an order id the shopper wrote) as cart lines, checked against today's catalog. Changes nothing.",
  "properties": {"orderId": {"type": "string", "description": "an order id the shopper wrote"}},
  "required": ["orderId"]},
 "propose_cart_line": {"description": "Propose a product for the shopper's cart. It checks the product can be bought and shows the shopper an add-to-cart button; it changes NO cart. At most 4 products per turn.",
  "properties": {"productId": {"type": "string", "description": "the catalogItemId to propose"},
   "quantity": {"type": "integer", "minimum": 1, "maximum": 99},
   "reason": {"type": "string", "description": "one short sentence telling the shopper why, at most 200 characters"}},
  "required": ["productId", "quantity", "reason"]}
}`
