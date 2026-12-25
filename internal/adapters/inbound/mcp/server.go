// Package mcp is the inbound Model Context Protocol adapter of the storefront
// BFF: it gives an outside shopping agent one shopper-shaped entry point to the
// storefront. It is a second driving adapter over the same composition use
// cases the REST edge calls (internal/application/usecases), served over
// Streamable HTTP only, by its own binary (cmd/mcp).
//
// Per docs/adr/0008-mcp-surface.md the surface is a hand-off, not a purchase:
// it can search, read, build a cart and prepare a checkout, and it returns a
// continue_url into the web storefront where the SHOPPER confirms. There is no
// tool that places an order, no tool that reads or writes a shopper, an
// account or an address, and no card or address field in any input or output
// (governance_test.go fails the build on each). The cart and checkout ids are
// explicit arguments: the sf_state cookie is a browser concern.
//
// This package depends inward on the application layer and the domain only,
// never on an outbound adapter or the REST adapter. The composition root
// (cmd/mcp) wires the gateway into it. There is no auth of any kind (fleet-wide
// revert 2026-09-11): access control is the in-cluster boundary.
package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName and serverVersion identify this server in the MCP initialize
// handshake.
const (
	serverName    = "storefront-bff-mcp"
	serverVersion = "1.0.0"
)

// instructions is what an MCP client is told about this server at initialize.
const instructions = "Shopper-shaped storefront of the retail network. Find products with search_catalog and read one with get_product " +
	"(price and, for a postal code, an advisory delivery estimate). Build a cart with create_cart, then update_cart, which REPLACES the " +
	"whole cart: send every line the cart should hold, the destination postal code and, once a quote exists, the chosen delivery offers. " +
	"Rank the quoted delivery offers with rank_delivery_options: the order is computed by code (earliest delivery day, then lowest charge), " +
	"you only explain it to the shopper. Read a cart with get_cart and an order with get_order_status. To buy a past order again, suggest_reorder turns it into suggested cart lines (with what is available today); " +
	"it changes nothing, you send the lines you want to update_cart. Finish with prepare_checkout, which " +
	"returns a status, messages and a continue_url: give that link to the shopper, who signs in, picks an address and a payment method and " +
	"confirms on the web storefront. You cannot place an order and there is no tool to read or change a shopper, account, address or payment " +
	"method. Cart and order ids are arguments; keep them yourself. Every tool that changes state takes an idempotencyKey: use a new random " +
	"value for each intended action and reuse it only to retry that same action."

// NewServer builds the MCP server of this bounded context with every tool
// registered.
func NewServer(deps Deps) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: instructions},
	)
	server.AddReceivingMiddleware(traceToolCalls)
	deps.registerTools(server)
	return server
}

// Handler returns the Streamable HTTP handler for the MCP server.
func Handler(server *mcp.Server) http.Handler {
	// Stateless (Agentic Standard v2, AS-4): no Mcp-Session-Id is issued, so
	// the server also answers the 2026-07-28 revision's per-request
	// handshake (server/discover) while legacy initialize clients keep
	// working. Nothing here relies on cross-call session state: the cart and
	// order ids travel as tool arguments.
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}
