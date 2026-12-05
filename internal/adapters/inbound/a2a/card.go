package a2a

import (
	"github.com/a2aproject/a2a-go/v2/a2a"
)

// Card builds this agent's Agent Card (ADR 0009): the storefront's one agent card,
// with two curated, goal-shaped skills that front the MCP tools of ADR 0008 and
// never widen them. find_products_with_delivery is L1 (search_catalog + get_product);
// prepare_checkout is L3 (the same use case as the MCP prepare_checkout, which
// changes the cart's delivery quote and nothing else). Every skill carries the tag
// authority:Ln (Agentic Standard v2). The card declares no security schemes on
// purpose: this surface is unauthenticated by the same fleet-wide decision as REST
// and MCP; schemes are added here, not in a redesign, if that decision is reversed.
func Card(cfg Config) *a2a.AgentCard {
	return &a2a.AgentCard{
		Name: "storefront-bff",
		Description: "Storefront agent of the retail network: one entry point for an outside shopping agent. It finds products for a destination " +
			"with their advisory delivery estimate, and prepares a cart for checkout by handing the shopper a link into the web storefront. " +
			"It can NOT place an order: the shopper signs in, chooses an address and a payment method and confirms on the web page. " +
			"It has no shopper, account, address or payment tool, and carries none of that data. Carts are built with the MCP surface (create_cart, update_cart).",
		Version: cfg.Version,
		// The provider URL is the agent's own: TestNoInOrgNetworkRoute forbids a hard-coded
		// http(s) URL in production code, and an address the deployment gave us is one we can dial.
		Provider: &a2a.AgentProvider{Org: "IQVO", URL: cfg.AgentURL},
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(cfg.AgentURL, a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{contentTypeJSON, "text/plain"},
		DefaultOutputModes: []string{contentTypeJSON, "text/plain"},
		Capabilities:       a2a.AgentCapabilities{Streaming: false},
		Skills: []a2a.AgentSkill{
			{
				ID:   skillFindProducts,
				Name: "Find products with their delivery estimate",
				Description: "Search the catalog for a text and answer the matching products, each with its effective price in minor units, whether it is in stock and purchasable, " +
					"and an advisory delivery estimate of one unit for the destination (options per tier with their window; an estimate is not an offer and promises nothing). " +
					"Arguments: query (required, at most 200 characters), postalCode (required: the delivery destination; only its first three letters or digits are used) " +
					"and limit (optional, 1 to 10, default 5). A product whose estimate cannot be had is still listed, with a message. Answers a 422 validation-failed problem " +
					"for a bad argument. Read-only: it creates nothing.",
				Tags:       []string{"catalog", "delivery", "search", "read", "authority:L1"},
				InputModes: []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"find_products_with_delivery","arguments":{"query":"kettle","postalCode":"78701"}}`,
					`{"skill":"find_products_with_delivery","arguments":{"query":"kettle","postalCode":"78701","limit":3}}`,
				},
			},
			{
				ID:   skillPrepareCheckout,
				Name: "Prepare a cart for the shopper to check out",
				Description: "Prepare an existing cart for checkout (the same use case as the MCP tool prepare_checkout): refresh the delivery quote when the cart has none or one expired, " +
					"then answer a status, the messages behind it and a continueUrl to give to the shopper. status is requires_escalation (the cart is ready: the shopper continues on the web " +
					"storefront), incomplete (the messages say what is missing) or not_open. It does NOT place an order and nothing here can: the shopper confirms on the web page. " +
					"Arguments: cartId (required, from create_cart) and idempotencyKey (required: a new random value, 1 to 124 visible ASCII characters, for each intended preparation; reuse it only to retry that one). " +
					"Changes state (the delivery quote of the cart), so the caller must hold the shopper's go-ahead.",
				Tags:       []string{"checkout", "cart", "hand-off", "write", "authority:L3"},
				InputModes: []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"prepare_checkout","arguments":{"cartId":"cart-7701","idempotencyKey":"7f3c1e0a-5b52-4a3b-9d1e-0c2a6f4b8e11"}}`,
				},
			},
		},
	}
}
