---
id: tools
title: MCP tools
sidebar_label: MCP tools
sidebar_position: 1
description: "The nine shopper-shaped MCP tools of storefront-bff with their authority levels, the hand-off to the web storefront and what the surface refuses to do, from the pinned tool registry."
---

# MCP tools

`cmd/mcp` serves a shopper-shaped [Model Context Protocol](https://modelcontextprotocol.io) server over **Streamable HTTP
only**, stateless ([ADR 0008](/docs/adr/0008-mcp-surface)). It is unauthenticated like the rest of the fleet: the network is
the access control.

| | |
| --- | --- |
| Listen address | `MCP_ADDR`, default `:8090` |
| Endpoint | `/mcp` (also mounted at `/`) |
| Probes | `GET /healthz`, `GET /readyz` return `200 {"status":"ok"}` |
| Needs | the six upstream base URLs and `STOREFRONT_WEB_URL` (absolute, required); no database, no Kafka, no cookie |
| Gateway | `/api/mcp/storefront-bff` on the Agent Router (Envoy Gateway), prefix rewritten to `/mcp`; never on Kong |
| Deployed by | the chart behind `mcp.enabled` (default off, switched on in `warehouse-infra`) |

Source: `cmd/mcp/main.go`, `cmd/mcp/router.go`, `internal/adapters/inbound/mcp/{server,tools,errors,authority}.go`; the use
cases are in `internal/application/usecases/agent.go`.

**How this page was produced.** The table comes from the pinned tool registry
`internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`, which `TestToolRegistryGolden` compares with the server's
`tools/list` on every test run; it was not captured from a running server.

## Tools

| Tool | Authority | Arguments | Effect |
| --- | --- | --- | --- |
| `search_catalog` | L1 | `categoryId` (optional), `cursor` (optional), `inStock` (optional), `limit` (optional), `priceMax` (optional), `priceMin` (optional), `query` (optional), `sort` (optional) | read-only |
| `get_product` | L1 | `productId`, `postalCode` (optional) | read-only |
| `get_cart` | L1 | `cartId` | read-only |
| `get_order_status` | L1 | `orderId`, `checkoutId` (optional) | read-only |
| `rank_delivery_options` | L2 | `cartId` | read-only |
| `suggest_reorder` | L2 | `orderId` | read-only |
| `create_cart` | L3 | `idempotencyKey` | writes |
| `update_cart` | L3 | `cartId`, `idempotencyKey`, `lines`, `deliverySelections` (optional), `postalCode` (optional) | destructive |
| `prepare_checkout` | L3 | `cartId`, `idempotencyKey` | writes |

L1 reads facts, L2 recommends and changes nothing, L3 changes the cart and expects the **caller** to hold the shopper's
go-ahead (`_meta` key `com.warehouse/authority`). There is no L4.

## The flow of an agent

1. `search_catalog`, then `get_product` with a `postalCode` for the price and an advisory delivery estimate.
2. `create_cart` (a new `idempotencyKey`), then `update_cart` with **every** line the cart should hold and the `postalCode`:
   the cart is replaced, a delivery quote is requested.
3. `rank_delivery_options`: the order is computed by code (earliest delivery day, then lowest charge, then latest day, then
   faster tier, then offer id); the model explains it. Choose with `update_cart` and `deliverySelections`.
4. To buy a past order again, `suggest_reorder` with the `orderId` first (see below), then `update_cart` with the lines you keep.
5. `prepare_checkout`: returns `status`, `messages` and `continueUrl`. Give the link to the shopper.

`status` is `requires_escalation` (ready: the shopper continues on the web storefront), `incomplete` (the messages say what
to fix: `cart-empty`, `destination-required`, `delivery-quote-required`, `delivery-selection-required`,
`delivery-offer-expired`, `checkout-not-ready`) or `not_open`. `continueUrl` is `STOREFRONT_WEB_URL` + `/checkout?cartId=...`
when ready, `/cart?cartId=...` while incomplete.

## Reorder suggestion

`suggest_reorder` (L2, [ADR 0009](/docs/adr/0009-a2a-agent)) reads one order through the use case behind `get_order_status` and
every distinct item through the one behind `get_product`, and answers suggested cart lines in the order's own order:

| Field | Meaning |
| --- | --- |
| `catalogItemId`, `quantity` | exactly a line of `update_cart`; an item on several order lines is summed and capped at 99; at most 50 items |
| `available`, `unavailableReason` | `true` when the product exists, is purchasable and in stock; else `product-not-found`, `not-purchasable` or `out-of-stock` |
| `currentPriceChanged` | `true` when the current effective price is not the list price. The order records no unit price, so a change since the purchase is for the caller to judge from `effectivePrice` |
| `effectivePrice`, `listPrice` | the prices today, in minor units |

It is deterministic code (`composition.ReorderLines`, `UnavailableReason`, `PriceAdjusted`), it creates and updates **no cart**
and takes no `idempotencyKey`. A catalog that cannot answer fails the call instead of marking a product unavailable. No
shopper, destination or address is read out of the order.

## What is not here, on purpose

- **No tool places an order.** There is no `complete_checkout`: the shopper signs in, chooses an address and a payment method
  and confirms on the web page, so the approval is the shopper's own click.
- **No shopper, `me`, account, session or address tool, and no such field in any input or output.** The destination is a
  postal code, reduced to the network's three-character prefix. A cart is created with no owner.
- **No state in the connection.** Cart, order and checkout ids are arguments; the `sf_state` cookie is a browser concern.

`TestNoShopperAddressCardOrCompleteToolOrField` (over the schemas a client sees) and
`TestMCPSurfaceHasNoShopperAddressCardOrPurchaseField` (over the sources) fail the build on any of them.

## Idempotency and errors

Every L3 tool takes a required `idempotencyKey`: use a new random value (1 to 128 visible ASCII characters) for each intended
action and reuse it only to retry that action. It becomes the upstream `Idempotency-Key` through `composition.MintKey`, like the
page's key on the REST edge, so a retry replays and a key reused for a different change to the same line is refused
(`idempotency-key-reused`).

A failed call is an `isError` tool result whose text starts with a slug: `validation-failed`, `gateway-timeout`,
`upstream-unavailable`, `route-not-allowed`, `internal-error`, or the upstream problem's own slug (`not-found`,
`idempotency-key-reused`, ...). Budgets are the REST edge's: query 2 s, command 5 s, no retries, a circuit breaker per upstream
host. Bodies and arguments are never logged.
