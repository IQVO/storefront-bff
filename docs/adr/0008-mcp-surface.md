# ADR 0008: A shopper-shaped MCP surface that hands the purchase to the shopper

## Status

Accepted (2026-12-02). Adds a second inbound adapter and a second binary; refines nothing in ADRs 0001 to 0007. The REST edge, the closed upstream allowlist, the budgets and the idempotency rule are unchanged.

## Context

Outside shopping agents (assistants, comparison engines, "buy it for me" products) want one entry point per storefront, not one per bounded context. `storefront-bff` is already the single storefront edge: it composes six contexts, owns no data and keeps no state. The per-context MCP servers of the fleet stay what they are, operator surfaces; this one has to be shopper-shaped.

The market evidence (agentic gap research, B2 and B6) converges on a small tool vocabulary (`search_catalog`, `get_product`, cart tools, a checkout step) and on one rule for the last step: the agent prepares, the human confirms. UCP, Shopify, ChatGPT checkout and Walmart all gate completion; the protocols express the gate as a `requires_escalation` status plus a `continue_url` that sends the buyer to the merchant's own page. All of them also assume authenticated buyers, which this estate does not have (fleet rule: no auth, see below).

Constraints that were read from the repository, not assumed:

- The BFF has no domain model, no database, no events and no authentication. What it owns is composition and edge rules (`internal/domain/composition`), a **closed** upstream allowlist (`TestAllowlistHoldsNoRestrictedRoute`, `TestNoInOrgNetworkRoute`) and three time budgets (query 2 s, command 5 s, confirm 15 s) with a circuit breaker per upstream host.
- Its state is the `sf_state` cookie (cart id, shopper id, last checkout id). A cookie is a browser concern: an agent has no cookie jar worth trusting.
- Checkout's `OpenSession` needs a signed-in shopper and a saved ship-to address id. Both are PII owned by customer-ordering, and the estate keeps PII out of agent inputs (BigCommerce's search context "must not contain PII"; Google sends only city, state and ZIP).
- Every write the edge relays carries an upstream Idempotency-Key minted by `composition.MintKey(route, subject, pageKey)`.
- The fleet agent rules (`.claude/rules/fleet/agent-authority.md`, `no-auth-and-mcp.md`) require an authority level on every tool, an additive adapter in its own `cmd/mcp`, Streamable HTTP only, and no auth middleware.

Alternatives weighed:

- **A `complete_checkout` tool** (UCP, ACP and Shopify have one). Rejected, see decision 2.
- **Mirror every REST route as a tool** (the commercetools shape: `read_carts`, `update_orders`, ...). Rejected: it would expose shopper, account and address routes, which are PII and need a signed-in shopper the estate cannot verify, and a model gets two dozen near-identical tools instead of 8 goal-shaped ones.
- **Call the REST edge from the MCP server over HTTP.** Rejected: a second hop, a second budget, and the adapter would depend on the REST contract instead of the use cases. The additive-adapter rule is the opposite (same use cases, no hop).
- **Share the REST adapter's handlers.** Rejected (`TestMCPAdapterDependencyRule` forbids the adapter to import it): the HTTP adapter owns cookies and problem+json, which a tool call has neither of.
- **Put the MCP server inside `cmd/api`.** Rejected by the fleet rule (separate binary): the MCP surface can be scaled, exposed on another gateway and switched off without touching the storefront edge.

## Decision

### 1. Eight shopper-shaped tools, bound to the existing use cases

`cmd/mcp` serves MCP over Streamable HTTP (stateless, `MCP_ADDR` default `:8090`, `/mcp` and `/`). The adapter is `internal/adapters/inbound/mcp`, built on the official Go SDK like seller-inbound's.

| Tool | Authority | What it does | Built from |
| --- | --- | --- | --- |
| `search_catalog` | L1 | One page of products (id, title, category, effective price in minor units, stock, purchasable), filtered by text, category, stock and price range. | `SearchProducts` |
| `get_product` | L1 | One product with effective and list price and, for a `postalCode`, an advisory delivery estimate for one unit. A failed estimate degrades to a message, the product still answers. | `GetProduct`, `DeliveryEstimates` |
| `get_cart` | L1 | A cart by id: lines, the coarse destination, the delivery quote and chosen offers, the non-binding estimate, readiness. | `GetCart` |
| `get_order_status` | L1 | An order by id with groups, promised windows and tracking numbers; with `checkoutId`, the binding total. | `GetOrder` |
| `rank_delivery_options` | L2 | The quoted delivery offers of a cart, per shipment group, ranked by **code**: earliest delivery day, then lowest delivery charge, then latest day, then faster tier, then offer id (`composition.RankOffers`, a pure total order). Expired offers are listed apart and never recommended. The model only words the result. | `GetCart`, charge schedule |
| `create_cart` | L3 | An empty cart that no shopper owns. | `CreateCart` |
| `update_cart` | L3 | **Replace-all**: the cart ends up holding exactly the given lines, the destination when a postal code is given, a fresh delivery quote when something changed, and the chosen delivery offers. | `GetCart`, `RemoveLine`, `SetLineQuantity`, `AddLine`, `SetDestination`, `QuoteDelivery`, `SelectDelivery` |
| `prepare_checkout` | L3 | Refreshes the delivery quote when the cart has none or one expired, reads the cart's readiness and returns `status`, `messages` and `continueUrl`. | `GetCart`, `QuoteDelivery` |

Authority is declared on every tool as `_meta` `com.warehouse/authority` (`L1`, `L2`, `L3`; there is no L4 here and an ADR of this context would have to grant one). The L3 level documents the gating the **caller** applies: an unauthenticated endpoint cannot verify a human, so the confirmation lives in the client.

The composite tools (`update_cart`, `prepare_checkout`, `rank_delivery_options`, `get_product`) are new use cases in `internal/application/usecases/agent.go`, written over the same route use cases the REST edge calls, so the allowlist, the budgets, the breaker and `MintKey` are the same code. Their pure rules live in `internal/domain/composition` (`RankOffers`, `AssessCheckout`, `DiffLines`, `PostalPrefixOf`, `ContinueURL`) where the mutation gate covers them. The adapter reaches them through the narrow `mcp.Shop` interface (8 methods) and never imports `internal/adapters/inbound/http`.

What a tool returns is a typed view (`internal/application/views`), never a relayed body. Every parser names the fields it keeps, so a field it does not name (a shopper id, a ship-to address, whatever a provider adds later) cannot reach an agent.

### 2. Hand-off, not purchase: `prepare_checkout` and the `continue_url`

There is **no `complete_checkout` tool, and no tool that opens a checkout session, confirms one or cancels an order.** `prepare_checkout` returns:

- `status`: `requires_escalation` (the cart is ready and the shopper continues on the web storefront), `incomplete` (see `messages`: `cart-empty`, `destination-required`, `delivery-quote-required`, `delivery-selection-required`, `delivery-offer-expired`, `checkout-not-ready`) or `not_open`;
- `messages`: stable codes with fixed texts, decided by `composition.AssessCheckout`;
- `continueUrl`: `STOREFRONT_WEB_URL` + `/checkout?cartId=<id>` when ready, `/cart?cartId=<id>` while incomplete (so the shopper can fix what is missing), none for a cart that is not open. The cart id is the only state the link carries.

Why the hand-off and no completion tool:

1. Placing an order needs a shopper, a saved ship-to address and a payment method token. Giving an agent a tool for any of them means giving it a shopper, an address and a card. The estate has none of the controls those need (no authentication, no mandate or spend limits, PII confined to customer-ordering and shipping).
2. Every protocol read gates completion on a human; the `continue_url` is the standard way to do that. The approval is the shopper's own click on a page the shopper can read, not a token an agent could hold.
3. `ConfirmCheckout` already refuses card data at the edge (`TestNoCardDataAnywhere`); an MCP completion tool would be a second place to keep that true. With none, there is nothing to keep true.
4. The decision is reversible only by a new ADR of this context: `TestMCPSurfaceHasNoShopperAddressCardOrPurchaseField` (architecture), `TestNoShopperAddressCardOrCompleteToolOrField` (adapter, over the schemas a client sees) and the BDD scenario "the agent can never complete the purchase" fail the build on a tool named after completing, placing, paying for, confirming or cancelling.

`prepare_checkout` does not open the upstream checkout session either: that needs the shopper and the address id the agent must not hold, and the web page opens it when the shopper picks an address. It is L3 because it can change the cart (a keyed quote refresh), not because it buys anything.

**Dependency on the web storefront (follow-up, not in this PR).** `storefront-web` today reads its cart from `localStorage` (`sf.cartId`) and ignores query parameters, so the link lands the shopper on their own cart until the web app adopts a `cartId` query parameter (validate it, remember it, then behave as today). That change is in a different repository and is listed in the PR; the contract this ADR fixes is the URL shape.

### 3. State travels as arguments; no shopper, `me` or address tool

Cart and order ids are explicit arguments; so is `checkoutId` on `get_order_status` (the REST edge reads it from the cookie to join the binding total). Nothing is read from the connection: the server is stateless (`Stateless: true`, no `Mcp-Session-Id`) and answers the 2026-07-28 per-request handshake as well as legacy `initialize`.

There is no shopper, `me`, session, account or address tool, and no input or output carries a shopper id, an address, an e-mail, a phone number or any card field. The destination is a **postal code** (`postalCode`), reduced to the network's 3-character prefix before it leaves the process (`composition.PostalPrefixOf`, the rule `storefront-web` applies), never an address. `create_cart` makes a cart no shopper owns. Order status is read by order id without joining a shopper: by the repository's own rule an order id is an opaque stand-in, since nothing here authenticates.

### 4. Unauthenticated, by repository rule

The MCP endpoint is unauthenticated like every REST and MCP endpoint of the fleet (the static-bearer rollout was reverted on 2026-09-11; `TestNoAuthMiddlewareReintroduced` stays green and nothing here adds a bearer, JWT or API-key check). Access control is the network: the chart's Service is ClusterIP and the route is on the Agent Router, which infra decides to expose. The consequence is stated plainly: **anyone who can reach the endpoint can build carts and read any order whose id they hold.** That is why the surface carries no shopper data, cannot buy, and returns order status without a name or address. Agent identity (Web Bot Auth, signed requests) can be described but not enforced until a fresh auth-model decision is recorded.

### 5. Idempotency, budgets, logging

- Every L3 tool takes a required `idempotencyKey` (1 to 128 visible ASCII characters, a new random value per intended action, reused only to retry it). It is the same value the page's `Idempotency-Key` header is on the REST edge: it becomes `Actor.IdempotencyKey` and `Gateway.call` mints the upstream key with `composition.MintKey(route, subject, key)`, the subject being the cart id (an anonymous owner for `create_cart`). The provider keeps answering replays and 409 `idempotency-key-reused`, which the adapter reports as a tool error with that slug. The BFF still stores nothing.
- A composite call makes several writes. Writes that share a route (every added line is a `POST /carts/{id}/lines`, every selection a `PUT .../delivery-selection`) get a step-scoped client key (`<key>/add/<item>`, `<key>/select/<group>`), so one valid update never trips the provider's reuse check against itself, while a retry of the same update replays exactly the steps that were done and continues with the rest. A key reused for a different change to the same line is refused by the provider.
- Budgets are unchanged: each use case runs under the class budget of its REST counterpart (query 2 s; a composite write under the command budget 5 s as a whole), the breaker below the REST client applies, nothing is retried. `update_cart` and `prepare_checkout` report a delivery quote that cannot be had as a `delivery-quote-failed` message instead of hiding the edits already made.
- Bodies are never logged and no tool argument is logged. The router uses the shared `requestlog` middleware (method, route pattern, status, duration). An unexpected error is logged as its sanitised text only and reaches the model as `internal-error`.
- Tool errors use the REST slugs: `validation-failed`, `gateway-timeout`, `upstream-unavailable`, `route-not-allowed`, `client-closed-request`, `internal-error`, and an upstream problem keeps its own slug (`not-found`, `idempotency-key-reused`, ...) with a title and a detail bounded to 200 characters.

### 6. Deployment

- `cmd/mcp` is a second binary in the same image (`/app/mcp`, the Dockerfile builds every `cmd/*`). It needs the six upstream URLs and the budgets exactly as `cmd/api` does, plus **`STOREFRONT_WEB_URL`**, required, an absolute `http(s)` URL without user info, query or fragment: the process refuses to boot without it. `MCP_ADDR` (default `:8090`), `LOG_LEVEL` and the telemetry variables as in `cmd/api`; no `PORT`, no `COOKIE_SECURE`, no database, no broker.
- The chart renders the mcp Deployment, Service and route behind `mcp.enabled` (default **off**; infra turns it on) and refuses to render without `mcp.storefrontWebUrl`. The route is on the **Agent Router** (Envoy Gateway), not Kong: no `konghq.com` annotation, `parentRefs` from the platform anchor (`warehouse-infra` `helm-values/_platform.yaml`, `mcp.route.parentRefs`) with no fallback to `gatewayApi.parentRefs`, path `/api/mcp/storefront-bff` rewritten to `/mcp`, request timeout `0s` for Streamable HTTP.
- `tools/list` is pinned byte for byte by `testdata/tool_registry.golden.json` (names, descriptions, annotations, authority, input and output schemas); a change to what a client sees is a reviewed golden diff.

## Consequences

- An outside agent can search, price, build a cart, choose a delivery option and hand a ready checkout to the shopper through one endpoint, and the shopper's confirmation is still the web page's.
- The allowlist is unchanged: the MCP use cases call routes the REST edge already calls (`TestAllowlistHoldsNoRestrictedRoute` and `TestNoInOrgNetworkRoute` stay green). The BFF still owns no data; the MCP server holds no state between calls.
- A cart is only as private as its id. A bad actor with a cart id can edit that cart. Cart ids are unguessable upstream ids and a cart holds no PII; an order id reads status and tracking, no name, no address.
- `update_cart` is last-writer-wins by design (replace-all). Two agents editing one cart overwrite each other; the shopper sees the result in the cart page.
- `prepare_checkout` may refresh a quote and so drop an earlier delivery selection when an offer had expired. The messages say what to redo.
- The link works end to end only after `storefront-web` accepts `cartId` on `/cart` and `/checkout` (a follow-up in that repository). Until then the link is correct and the page opens the visitor's own cart.
- The surface adds a pod when infra enables it; `mcp.enabled` defaults off in the chart.
- Not built here, by decision: an A2A agent card and skills (ADR 0009, a later change), reorder from order history (`suggest_reorder`, L2), and any tool that reads or writes a shopper, address, payment method or checkout session.
