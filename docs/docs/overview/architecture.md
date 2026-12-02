---
id: architecture
title: Architecture
sidebar_label: Architecture
sidebar_position: 2
description: "Hexagonal layout of the stateless Storefront BFF: layers, the single cmd/api binary, container diagram, absence of data stores and the fitness tests that police it."
---

# Architecture

`storefront-bff` follows the fleet's hexagonal (ports and adapters) layout in its
smallest form: dependencies point inward, the domain imports nothing from the
rest of the module, and only `cmd/api` wires the layers together. It is
**stateless**: no database, no Kafka, no cache and no session store. Everything
on this page is on `develop`.

## Layout

| Layer | Path | Role |
| --- | --- | --- |
| Domain | `internal/domain/composition` | Pure rules, no I/O: `Service` (the six upstreams), `Call` and `Reply`, the closed route allowlist (`Allowed`, `AllowedRoutes`), `Budgets` and `Class` (`Query`, `Command`, `Confirm`), `MintKey`, `State` with `Encode`/`DecodeState` and `ValidID`, the card guard (`IsCardFieldName`, `LooksLikeCardNumber`), and the edge errors (`ErrInvalid`, `ErrNoSession`, `ErrUpstreamTimeout`, `ErrUpstreamUnavailable`, `ErrRouteNotAllowed`). |
| Application | `internal/application/ports` | One OUT port, `Upstream.Do(ctx, Call) (Reply, error)`: a reply for any HTTP status, an error only when no answer arrived. `ports` holds only interfaces. |
| Application | `internal/application/usecases` | `Gateway` and its composition use cases, one method per route (see [Use cases](/docs/ddd/use-cases)): catalog, carts, checkout, orders, shoppers, plus `dates.go` (the delivery-dates composition). |
| Inbound adapter | `internal/adapters/inbound/http` | chi router: route table (`routes_catalog.go`, `routes_cart.go`, `routes_checkout.go`, `routes_account.go`), the `sf_state` cookie, RFC 9457 problem mapping (`problems.go`), `rejectNUL` body and query guard with the 1 MiB cap, `recoverPanic`, `/healthz` and `/readyz`, and the optional `/api/storefront` prefix strip. No auth middleware. |
| Inbound adapter | `internal/adapters/inbound/requestlog` | The body-free structured access log (`http request`). |
| Outbound adapter | `internal/adapters/outbound/rest` | `Client` implements `Upstream` over `net/http` with `otelhttp`: one base URL per service, no redirects, no client timeout, 4 MiB reply cap. |
| Outbound adapter | `internal/adapters/outbound/telemetry` | OTel setup (OTLP/gRPC traces and metrics, runtime metrics) and the trace-aware slog handler. |
| Config | `internal/config` | `Load(getenv)` parses and validates the environment; every problem is reported together and refuses the boot. |
| Composition root | `cmd/api` | `main.go` (`run`: config, telemetry, client, gateway, server, graceful shutdown) and `telemetry.go`. |
| Scaffold leftovers | `internal/adapters/outbound/kafka`, `internal/adapters/kafka/cloudevents` | Fleet-template Kafka writer and CloudEvents envelope. **Not imported by `cmd/api`**: the BFF produces and consumes nothing. Kept only so the template's fitness sensors have something to check. |
| Fitness tests | `internal/architecture` | arch-go and source-scanning tests; see below. |

The one port is the whole outbound contract of the application layer:

```go
// internal/application/ports/upstream.go
type Upstream interface {
    Do(ctx context.Context, call composition.Call) (composition.Reply, error)
}
```

Because a non-2xx answer is a `Reply` and not an error, a problem+json from an
upstream travels to the browser unchanged; only "no answer" (connection failure,
oversize reply, expired budget) becomes an edge problem.

## Binaries and ports

| Binary | Role | Port | Probes |
| --- | --- | --- | --- |
| `cmd/api` | The storefront edge: REST under `/api/storefront` (prefix optional), composition over six upstream REST services, no workers or consumers. | `PORT`, default `8080` (all interfaces) | `GET /healthz`, `GET /readyz`: both static `200 {"status":"ok"}`; readiness does **not** probe the upstreams |
| `cmd/mcp` | The shopper-shaped MCP server ([ADR 0008](/docs/adr/0008-mcp-surface)): 9 tools over the same composition use cases, Streamable HTTP, stateless, unauthenticated. No cookie, no state, no purchase tool. Deployed behind `mcp.enabled` (default off). | `MCP_ADDR`, default `:8090` | `GET /healthz`, `GET /readyz`: static `200` |
| `cmd/a2a` | The storefront's A2A agent ([ADR 0009](/docs/adr/0009-a2a-agent), [A2A agent](/docs/a2a/agent)): one agent card, two skills (`find_products_with_delivery` L1, `prepare_checkout` L3) over the same composition use cases, JSON-RPC over HTTP, unauthenticated. No cookie, no state, no database, no purchase skill, no sibling call. Deployed behind `a2a.enabled` (default off). | `A2A_ADDR`, default `:8093` | `GET /healthz`, `GET /readyz`: static `200`; card at `/.well-known/agent-card.json` |

`cmd/api`, `cmd/mcp` and `cmd/a2a` are the three directories under `cmd/`. All wire the
same gateway (`usecases.NewGateway` over the outbound REST client): the MCP and A2A adapters
(`internal/adapters/inbound/mcp`, `internal/adapters/inbound/a2a`) are additive and never
import the REST adapter or each other, the A2A agent makes no call to a sibling agent, and the
application and domain layers know no protocol SDK. Every variable is in
[Configuration](/docs/operations/configuration); how it deploys and stops is in
the [Runbook](/docs/operations/runbook).

## Container diagram

```mermaid
flowchart TB
    WEB["storefront-web<br/>browser, through Kong :8000 /api/storefront"]
    subgraph bff["cmd/api (one stateless process)"]
        direction TB
        http["inbound/http<br/>chi router, sf_state cookie,<br/>problem+json, NUL and size guard"]
        rlog["inbound/requestlog<br/>body-free access log"]
        uc["application/usecases<br/>Gateway: catalog, carts,<br/>checkout, orders, shoppers"]
        port["ports.Upstream"]
        dom["domain/composition<br/>allowlist, budgets, MintKey,<br/>State, card guard"]
        rest["outbound/rest<br/>net/http + otelhttp client"]
        tel["outbound/telemetry<br/>OTLP traces and metrics"]
    end
    PD["product-discovery<br/>REST"]
    DP["delivery-promise<br/>REST"]
    PR["pricing<br/>REST"]
    SC["shopping-cart<br/>REST"]
    CK["checkout<br/>REST"]
    CO["customer-ordering<br/>REST"]
    OC["OTel Collector<br/>OTLP/gRPC"]
    WEB --> http
    http --> rlog
    http --> uc
    uc --> dom
    uc --> port
    rest -. implements .-> port
    rest --> PD
    rest --> DP
    rest --> PR
    rest --> SC
    rest --> CK
    rest --> CO
    tel --> OC
```

Source: `cmd/api/main.go` (wiring order: `config.Load`, `startTelemetry`,
`rest.New`, `usecases.NewGateway`, `inbound.NewServer`),
`internal/adapters/inbound/http/server.go` (`router`, middleware order),
`internal/application/ports/upstream.go`,
`internal/domain/composition/call.go` (the six `Service` constants) and
`internal/architecture/architecture_test.go`.

The middleware order is the fleet observability standard
([ADR 0003](/docs/adr/0003-fleet-observability-standard)): request id, the
`otelchi` server span, the request-duration histogram, the request logger,
`recoverPanic`, then `rejectNUL`.

## Data stores

None. The BFF reads no database and writes no file. The only state it keeps is
the `sf_state` cookie in the browser (`c` cart, `s` shopper, `k` last checkout
session, all opaque ids, 30 days, `HttpOnly`, `SameSite=Lax`, `Path=/api/storefront`)
and a few in-flight request values. Everything durable lives in the upstream
services, so a restart loses nothing and any number of replicas behave alike
([ADR 0002](/docs/adr/0002-storefront-bff-assumptions), A8). The chart still
carries an optional HPA, Ingress and Gateway API route; see the
[Runbook](/docs/operations/runbook).

## Rules enforced by `internal/architecture`

The tests run on every PR (`arch-test` job, `make arch-test`); 35 top-level
tests in all. The ones that define this service:

| Test | Rule |
| --- | --- |
| `TestHexagonalArchitecture` (6 subtests) | `**.internal.domain.**` depends only on domain; `**.internal.application.**` only on domain and application; inbound and outbound adapters do not depend on each other; nothing under `internal/` imports `cmd`; `internal/application/ports` holds only interfaces. |
| `TestNoInOrgNetworkRoute`, `TestAllowlistHoldsNoRestrictedRoute` | The BFF names no restricted retail-network route (ship-to, promise create/confirm/cancel, inventory feeds, policy) and the allowlist holds none. |
| `TestBFFNeverLogsBodies` | No log call receives a request or response body. |
| `TestNoCardDataAnywhere` | No raw card handling outside the guard; card data is rejected, never stored or logged. |
| `TestRuntimeBinaryHasNoInMemoryAdapters` | No non-test file under `cmd/**` imports an in-memory adapter. |
| `TestNoGoFilesAtRepoRoot` | The module root holds no Go file. |
| `TestNoAuthMiddlewareReintroduced` | No bearer or JWT code in the inbound adapters: REST is unauthenticated fleet-wide. |
| `TestMCPAdapterDependencyRule`, `TestMCPOptionalToolInputsCarryOmitempty` | The MCP adapter depends only on the application and domain layers and nothing depends on it; optional tool inputs are published optional. |
| `TestMCPToolsDeclareAuthority`, `TestMCPSurfaceHasNoShopperAddressCardOrPurchaseField`, `TestMCPAdapterImportsNeitherRESTNorOutbound`, `TestApplicationAndDomainStayFreeOfTheMCPSDK` | ADR 0008: every tool declares L1, L2 or L3; no shopper, address, card field or order-completing tool; the adapter never imports the REST adapter, an outbound adapter or `cmd`. |
| `TestA2AAdapterDependencyRule`, `TestNoOutboundA2AClient`, `TestA2ASkillsDeclareAuthority`, `TestA2AAgentIsAnAllowlistedSliceOfTheStorefront`, `TestA2ASurfaceHasNoShopperAddressCardOrPurchaseField` | ADR 0009: the A2A adapter depends only on the application and domain layers and nothing depends on it; no outbound A2A client; every skill declares one authority tag; the `Shop` seam is the two use cases of the two skills, with no database, Kafka, REST or MCP adapter import; no shopper, address, card field or order-completing skill id. |
| Kafka writer, outbox, CloudEvents and DLQ sensors | Fleet-template guards for features this service does not have (Kafka, outbox, CloudEvents) |

Each source-scanning sensor has a `...SensorBites` companion proving it can fail.
Commands and counts are on [Testing](/docs/development/testing).
