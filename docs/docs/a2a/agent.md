---
id: agent
title: A2A agent
sidebar_label: A2A agent
sidebar_position: 1
description: "The storefront-bff Agent2Agent agent: the Agent Card, the find_products_with_delivery skill at authority L1 and the prepare_checkout skill at L3, the hand-off to the web storefront and the in-band problems."
---

# A2A agent

`cmd/a2a` serves the storefront's [Agent2Agent](https://a2a-protocol.org) agent over JSON-RPC 2.0
([ADR 0009](/docs/adr/0009-a2a-agent)). A2A is the delegation channel between agents: the agent answers through the same
use cases as the REST edge and the [MCP tools](/docs/mcp/tools), and facts travel nowhere (this service has no events). It is
a hand-off, not a purchase: the agent finds products and prepares a cart, and the **shopper** confirms on the web storefront.

| | |
| --- | --- |
| Listen address | `A2A_ADDR`, default `:8093` |
| JSON-RPC endpoint | `/` and `/a2a` (`SendMessage`) |
| Agent Card | `GET /.well-known/agent-card.json`, advertising `A2A_AGENT_URL` (required, absolute http(s) URL) |
| Probes | `GET /healthz`, `GET /readyz` return `200 {"status":"ok"}` |
| Needs | the six upstream base URLs, `STOREFRONT_WEB_URL` and `A2A_AGENT_URL` (both required, absolute); no database, no Kafka, no sibling agent, no auth |
| Deployed by | the chart behind `a2a.enabled` (default off), Service `<release>-a2a:8093`; `A2A_AGENT_URL` defaults to that Service's DNS name |
| Gateway | `/api/a2a/storefront-bff` on the Agent Router (Envoy Gateway, no Kong annotation), rewritten to `/` (`a2a.route.enabled`, default off); set `a2a.agentUrl` to the gateway URL for callers outside the cluster |

## Skills

A request is the first message part, as a data part (or a text part holding the same JSON):
`{"skill": "<id>", "arguments": {...}}`. Unknown argument names are refused, never ignored, and so is trailing data.

| Skill | Tags | Arguments | Answer `data` |
| --- | --- | --- | --- |
| `find_products_with_delivery` | `catalog`, `delivery`, `search`, `read`, `authority:L1` | `query` (required, at most 200 characters), `postalCode` (required; only its first three letters or digits are used), `limit` (optional, 1 to 10, default 5) | `productsWithDelivery`: `destinationPostalPrefix`, `products` (`catalogItemId`, `title`, `categoryId`, `effectivePrice`, `inStock`, `purchasable`, `delivery` with its `options` per tier and `constraints`, `messages`), `messages` |
| `prepare_checkout` | `checkout`, `cart`, `hand-off`, `write`, `authority:L3` | `cartId` (required), `idempotencyKey` (required, 1 to 124 visible ASCII characters) | `checkoutPreparation`: `cartId`, `status`, `messages`, `continueUrl` |

`find_products_with_delivery` composes the use cases behind the MCP tools `search_catalog` and `get_product`: the products come
in the catalog's order, each with an advisory delivery estimate of one unit (an estimate is not an offer). A product whose
estimate cannot be had is still listed, with a `delivery-estimate-unavailable` warning.

`prepare_checkout` is the MCP `prepare_checkout` use case: it refreshes the delivery quote when the cart has none or one
expired (a keyed upstream write, which is why it is L3) and answers `status` (`requires_escalation`: ready, the shopper
continues on the web storefront; `incomplete`: the `messages` say what is missing; `not_open`), the `messages` and the
`continueUrl` (`STOREFRONT_WEB_URL` + `/checkout?cartId=...` when ready, `/cart?cartId=...` while incomplete, none for a cart
that is not open). Call it only for a cart whose shopper agreed. **Carts are built with the MCP tools** (`create_cart`,
`update_cart`); there is no skill that completes a checkout, and none that reads or writes a shopper, an account, an address or
a card. The `idempotencyKey` is namespaced `a2a.` before it reaches the upstream, so the same key on the MCP surface is another
request; a retry with the same key replays the stored answer.

Every answer is ONE agent message with a data part (the envelope `{"skill", "data" | "problem"}`) and a text part (a one-line
summary), bound to the caller's contextId. Rejections are answered in-band as RFC 7807-shaped problems whose `type` is
`/problems/<slug>`, with the REST slugs and statuses: `validation-failed` 422, the upstream's own refusal (`not-found` 404,
`idempotency-key-reused` 409, ...), `gateway-timeout` 504, `upstream-unavailable` 503, `route-not-allowed` 500,
`client-closed-request` 499 and `internal-error` 500 (the cause only in the log), plus `invalid-argument`, `unknown-skill` and
`malformed-skill-request` (400). Each skill run is an `a2a.skill <id>` span; `prepare_checkout` carries `initiated_by.via=a2a`.

Source: `cmd/a2a/`, `internal/adapters/inbound/a2a/` (`server.go`, `card.go`, `skills.go`, `skill_find.go`, `skill_prepare.go`,
`mapping.go`, `problems.go`); the composite read is `Gateway.FindProductsWithDelivery`
(`internal/application/usecases/agent_find.go`). The card is pinned by `testdata/agent_card.golden.json`
(`TestAgentCardMatchesTheGolden`). Tests: the real JSON-RPC wire over a scripted shop
(`internal/adapters/inbound/a2a/*_test.go`), `cmd/a2a/main_test.go` (boot config, router, card, both skills end to end), the
BDD scenario "agent finds products, prepares checkout, receives continue_url" (`features/a2a_agent.feature`);
`TestA2AAdapterDependencyRule`, `TestNoOutboundA2AClient`, `TestA2ASkillsDeclareAuthority`,
`TestA2AAgentIsAnAllowlistedSliceOfTheStorefront` and `TestA2ASurfaceHasNoShopperAddressCardOrPurchaseField` guard the shape.
