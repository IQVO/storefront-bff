// Package a2a is the inbound Agent2Agent adapter of the storefront BFF: it gives
// the storefront ONE agent card with two goal-shaped skills, as a third driving
// adapter over the same composition use cases the REST edge and the MCP server call
// (internal/application/usecases). It is built on the official A2A Go SDK
// (a2aproject/a2a-go/v2), speaks JSON-RPC 2.0 over HTTP, and is served by its own
// binary (cmd/a2a).
//
// Per docs/adr/0009-a2a-agent.md, A2A is the DELEGATION channel: a client sends a
// goal-shaped skill request as a structured message part and this agent answers
// through the same use cases the MCP tools of ADR 0008 run. The surface is a hand-off,
// not a purchase: find_products_with_delivery (L1) reads; prepare_checkout (L3)
// refreshes the delivery quote of a cart and returns a continue_url into the web
// storefront where the SHOPPER confirms. There is no skill that places an order,
// and no shopper, `me`, address or card field anywhere on the card or in an answer
// (the fitness tests fail the build on each).
//
// This service has no database, no events and no peer agent: the package makes no
// outbound A2A call, and holds no state between requests. It depends inward on the
// application layer and the domain only, never on an outbound adapter, the REST or
// the MCP adapter. The composition root (cmd/a2a) wires the gateway into it.
package a2a

import (
	"context"
	"iter"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/IQVO/storefront-bff/internal/application/usecases"
	"github.com/IQVO/storefront-bff/internal/application/views"
)

// Config carries the deployment-specific identity of this agent: the absolute URL
// clients use to reach its JSON-RPC endpoint (advertised on the Agent Card) and the
// card version. It is supplied by the composition root from A2A_AGENT_URL; the card
// MUST advertise a URL agent clients can actually dial (in-cluster:
// http://<release>-a2a.<ns>.svc.cluster.local:8093/).
type Config struct {
	AgentURL string
	Version  string
}

// Shop is the narrow port of this adapter: EXACTLY the two use cases the skills
// need, both also behind the MCP tools; *usecases.Gateway implements it. There is
// no method to complete a checkout, to read or write a shopper, an account or an
// address, or to write a cart line, so the adapter cannot offer one (docs/adr/0009).
type Shop interface {
	FindProductsWithDelivery(ctx context.Context, p usecases.FindParams) (views.ProductsWithDelivery, error)
	PrepareCheckout(ctx context.Context, a usecases.Actor, cartID, webBase string) (views.CheckoutPreparation, error)
}

// Deps is everything the A2A skills need, injected by the composition root.
type Deps struct {
	Shop Shop
	// WebURL is the absolute URL of the web storefront: the base of the continue_url
	// prepare_checkout returns.
	WebURL string
}

// NewExecutor returns the AgentExecutor that maps an incoming message to a skill
// and answers with a single agent Message (a message-only agent in A2A terms): both
// skills are transactional request/response calls, so there is no long-running Task
// lifecycle to track. The response carries the caller's contextId (and taskId when
// the client referenced one).
func NewExecutor(deps Deps) a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			yield(answer(ctx, deps, ec), nil)
		}
	})
}

// Handler wires the executor into the transport-agnostic A2A request handler and
// wraps it in the JSON-RPC 2.0 HTTP handler, the only transport this agent ships.
func Handler(executor a2asrv.AgentExecutor) http.Handler {
	return a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor))
}
