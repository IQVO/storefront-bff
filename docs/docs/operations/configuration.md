---
id: configuration
title: Configuration
sidebar_label: Configuration
sidebar_position: 1
---

# Configuration

`storefront-bff` has **three binaries**, `cmd/api` (the REST edge), `cmd/mcp` (the MCP server, [ADR 0008](/docs/adr/0008-mcp-surface)) and `cmd/a2a` (the A2A agent, [ADR 0009](/docs/adr/0009-a2a-agent)), and they are configured only through
environment variables. There is no config file, no flag and no secret-manager
integration. REST is unauthenticated fleet-wide, so there is no token to
configure; the one cookie the service sets is state, not authentication. The
only secret is the model API key of the shopping assistant, needed only when
`ASSISTANT_REASONER=llm` ([ADR 0010](/docs/adr/0010-conversational-shopping-assistant)).

The service has no database, no Kafka and no in-memory mode
([ADR 0002](/docs/adr/0002-storefront-bff-assumptions)): its whole runtime is
the six upstream REST services it composes. The six base URLs are therefore
mandatory, and a missing or malformed one is a boot error that names it, raised
before the listener binds.

Two packages read the environment: `internal/config` (listen address, upstream
URLs, budgets, cookie, the shopping assistant) and `cmd/api` (log level and telemetry; the telemetry
adapter reads `ENVIRONMENT` itself). Test-only variables do not exist.

## `cmd/api`

| Variable | Default | Required? | Meaning | Source |
| --- | --- | --- | --- | --- |
| `PORT` | `8080` | no | TCP port of the HTTP listener (`":" + PORT`, all interfaces). Serves the storefront edge, `/healthz` and `/readyz`. The Helm chart keeps it equal to `service.targetPort`. | `internal/config/config.go` (`Load`) |
| `PRODUCT_DISCOVERY_URL` | none | **yes** | Base URL of the product-discovery service (catalogue and search reads). Must be an absolute `http(s)` URL; a path prefix is kept and the call path is appended. | `internal/config/config.go` (`UpstreamEnv`), `internal/adapters/outbound/rest/client.go` (`New`) |
| `DELIVERY_PROMISE_URL` | none | **yes** | Base URL of delivery-promise (delivery-date quotes). | same |
| `SHOPPING_CART_URL` | none | **yes** | Base URL of shopping-cart (cart reads and commands). | same |
| `CHECKOUT_URL` | none | **yes** | Base URL of checkout (checkout sessions, confirm, payment). | same |
| `CUSTOMER_ORDERING_URL` | none | **yes** | Base URL of customer-ordering (shoppers, addresses, orders). | same |
| `PRICING_URL` | none | **yes** | Base URL of pricing (price reads). | same |
| `BUDGET_QUERY_MS` | `2000` | no | Whole-request time budget of a *query* route, in whole milliseconds. Non-integer or `<= 0` is a boot error `BUDGET_QUERY_MS must be a positive number of milliseconds`. Empty = default. | `internal/config/config.go`, `internal/domain/composition/budget.go` |
| `BUDGET_COMMAND_MS` | `5000` | no | Budget of a *command* route (one write through one upstream). Same validation. | same |
| `BUDGET_CONFIRM_MS` | `15000` | no | Budget of the checkout *confirm* step (authorize payment and place the order). Same validation. | same |
| `COOKIE_SECURE` | `true` | no | `Secure` attribute of the state cookie. Parsed with `strconv.ParseBool` (`true`, `false`, `1`, `0`, ...); anything else is a boot error `COOKIE_SECURE must be a boolean`. Set `false` only for plain-HTTP local runs; the Helm chart renders `false` by default because the kind cluster serves plain HTTP. | `internal/config/config.go`, `internal/adapters/inbound/http/server.go` (`cookie`) |
| `LOG_LEVEL` | `info` | no | `debug`, `info`, `warn` (or `warning`), `error`, case-insensitive. Any other value silently falls back to `info`. Logs are JSON on stdout. | `cmd/api/main.go` (`newLogger`) |
| `OTEL_SERVICE_NAME` | `storefront-bff` | no | `service.name` of every span and metric, also the server span and request-duration metric name prefix. | `cmd/api/telemetry.go` (`loadTelemetryEnv`) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | no | OTLP/gRPC Collector endpoint, bare `host:port` or a full URL (a bare form becomes `http://host:port`; the variable is rewritten in place so the SDK does not log a parse error). Export is non-blocking: an absent Collector drops telemetry and never blocks boot or requests. | `cmd/api/telemetry.go`, `internal/adapters/outbound/telemetry/telemetry.go` (`normalizeEndpoint`) |
| `SERVICE_VERSION` | `dev` | no | `service.version` resource attribute. The chart sets it to the image tag. | `cmd/api/telemetry.go` |
| `ENVIRONMENT` | `local` | no | `deployment.environment.name` resource attribute. The chart default is `production`. | `internal/adapters/outbound/telemetry/telemetry.go` (`environment`) |

### The shopping assistant (`POST /assistant/turns`)

[ADR 0010](/docs/adr/0010-conversational-shopping-assistant). Every variable is optional: by default the assistant
answers with the deterministic responder (a catalog search for the shopper's words) and needs no model.

| Variable | Default | Required? | Meaning | Source |
| --- | --- | --- | --- | --- |
| `ASSISTANT_REASONER` | `deterministic` | no | `deterministic` (no model) or `llm` (the model answers; any model failure falls back to the deterministic answer). Anything else is a boot error naming it. Not named `*_MODE`: the chart refuses `*_MODE` variables. | `internal/config/assistant.go` (`loadAssistant`) |
| `ANTHROPIC_API_KEY` | none | **with `llm`** | The model API key. `llm` without it is a boot error `ANTHROPIC_API_KEY is required when ASSISTANT_REASONER is llm`. Never logged; the chart reads it from an existing Secret only. | same |
| `LLM_BASE_URL` | none | **with `llm`** | Absolute `http(s)` base URL of the model's Messages API, without user info. The binary hard-codes no host (`TestNoInOrgNetworkRoute`); the chart defaults it to the provider's public API in `llm` mode. | same, `internal/adapters/outbound/llm/anthropic` |
| `LLM_MODEL` | `claude-sonnet-4-5` | no | The model the `llm` reasoner asks. The resolved model is logged once at boot (`assistant configured`, field `model`; `deterministic` when no model is configured). | same |
| `ASSISTANT_MAX_TOOL_CALLS` | `8` | no | The tool-call budget of one turn, a whole number from 1 to 32; a call past it is refused. | same |
| `ASSISTANT_DAILY_TOKEN_BUDGET` | `2000000` | no | The model tokens (input + output, as the provider counts them) one api pod may spend per UTC day, a whole number `>= 1`. Once spent, every turn skips the model and is answered deterministically (`reason=budget_exhausted`, not an error) until 00:00 UTC. Per pod: N replicas allow N times this. Anything else is a boot error naming it. | same, `internal/domain/assistant/budget.go` |
| `ASSISTANT_RATE_PER_MINUTE` | `20` | no | The requests one client may make to EACH of `POST /assistant/turns` and `POST /assistant/feedback` per minute, and its burst; a whole number `>= 1`. The client is the first `X-Forwarded-For` entry, else the peer address. Over it: 429 `rate-limited` with `Retry-After` (whole seconds), before the body is read, so the model is never asked. Per pod. Anything else is a boot error naming it ([ADR 0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback)). | same, `internal/domain/assistant/ratelimit.go` |
| `BUDGET_ASSISTANT_TURN_MS` | `25000` | no | The time budget of one turn in whole milliseconds. The model gets this minus `BUDGET_QUERY_MS`, which stays for the deterministic fallback. Non-integer or `<= 0` is a boot error. | same |

Chart values: `assistant.mode` (renders `ASSISTANT_REASONER`), `assistant.maxToolCalls`, `assistant.dailyTokenBudget`, `assistant.ratePerMinute`, `config.budgetAssistantTurnMs`,
`assistant.llm.model`, `assistant.llm.baseUrl` (default `https://api.anthropic.com`, rendered in `llm` mode only),
`assistant.llm.existingSecret` and `assistant.llm.existingSecretKey` (default `ANTHROPIC_API_KEY`): the key is rendered only as
a `secretKeyRef` to that existing Secret, never into the ConfigMap. The chart refuses `assistant.mode=llm` without
`assistant.llm.existingSecret` or with a base URL that is not absolute, an `assistant.maxToolCalls` off 1..32, and an
`assistant.dailyTokenBudget` or `assistant.ratePerMinute` that is not a whole number `>= 1`.

The Kong half of the assistant rate limit ([ADR 0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback)) is the chart
value `kongPlugins.assistantRateLimit` (`enabled`, default `false`; `minute`, default 20; `hour`, default 300). With it and
`gatewayApi.enabled` the chart renders a `rate-limiting` KongPlugin `<release>-assistant-rate-limit` (`limit_by: ip`,
`policy: local`) and a second HTTPRoute `<release>-assistant` with Exact matches for `/api/storefront/assistant/turns` and
`/api/storefront/assistant/feedback` (prefix stripped like the main route), carrying the shared plugins plus this one. It
limits direct API callers only: storefront-web reaches the api in-cluster, so `ASSISTANT_RATE_PER_MINUTE` is the limit
shoppers meet. warehouse-infra switches it on.

## `cmd/mcp`

`cmd/mcp` reads the same six upstream URLs and the three budgets as `cmd/api` (same names, same validation, same defaults)
and `LOG_LEVEL` and the telemetry variables (`OTEL_SERVICE_NAME` defaults to `storefront-bff-mcp`). It reads **no** `PORT`,
**no** `COOKIE_SECURE` and has no database, broker or auth variable. Its own variables:

| Variable | Default | Required? | Meaning | Source |
| --- | --- | --- | --- | --- |
| `MCP_ADDR` | `:8090` | no | Listen address of the MCP server (Streamable HTTP at `/mcp` and `/`, plus `/healthz` and `/readyz`). The Helm chart keeps its port equal to `mcp.service.targetPort`. | `internal/config/mcp.go` (`LoadMCP`) |
| `STOREFRONT_WEB_URL` | none | **yes** | Absolute `http(s)` URL of the web storefront, without user info, query or fragment: the base of the `continueUrl` that `prepare_checkout` returns. A missing or malformed value is a boot error that names it. | `internal/config/mcp.go`, `composition.ValidWebBase` |

All problems of `config.LoadMCP` are reported together, like `config.Load`. In the chart the component is off by default
(`mcp.enabled`) and `mcp.storefrontWebUrl` is required when it is on.

## `cmd/a2a`

`cmd/a2a` reads the same six upstream URLs and the three budgets as `cmd/api` (same names, same validation, same defaults)
and `LOG_LEVEL` and the telemetry variables (`OTEL_SERVICE_NAME` defaults to `storefront-bff-a2a`). It reads **no** `PORT`, **no**
`COOKIE_SECURE`, no database, broker, peer-agent or auth variable. Its own variables:

| Variable | Default | Required? | Meaning | Source |
| --- | --- | --- | --- | --- |
| `A2A_ADDR` | `:8093` | no | Listen address of the A2A agent (JSON-RPC at `/` and `/a2a`, the card at `/.well-known/agent-card.json`, plus `/healthz` and `/readyz`). The Helm chart keeps its port equal to `a2a.service.targetPort`. | `internal/config/a2a.go` (`LoadA2A`) |
| `A2A_AGENT_URL` | none | **yes** | Absolute `http(s)` URL, without user info, query or fragment, that the Agent Card advertises: what agent clients dial. The chart defaults it to the release's in-cluster Service DNS. | `internal/config/a2a.go` |
| `STOREFRONT_WEB_URL` | none | **yes** | As for `cmd/mcp`: the base of the `continueUrl` that `prepare_checkout` returns. | `internal/config/a2a.go`, `composition.ValidWebBase` |

All problems of `config.LoadA2A` are reported together. In the chart the component is off by default (`a2a.enabled`) and
`a2a.storefrontWebUrl` is required when it is on.

`OTEL_RESOURCE_ATTRIBUTES` is honoured by the OpenTelemetry SDK's default
resource (`resource.Default()`), but the code does not read it.

All configuration problems from `config.Load` are reported together, for example
with an empty environment:

```text
invalid configuration: PRODUCT_DISCOVERY_URL is required; DELIVERY_PROMISE_URL is required; SHOPPING_CART_URL is required; CHECKOUT_URL is required; CUSTOMER_ORDERING_URL is required; PRICING_URL is required
```

This line is assembled from the format string in `config.Load`
(`invalid configuration: %s`, problems joined with `; `), not captured from a
run. A URL that is set but not an absolute `http(s)` URL fails one step later,
in `rest.New`: `base URL of <service> is missing or not an absolute http(s) URL`.

## Readiness and health

`GET /healthz` and `GET /readyz` are static `200 {"status":"ok"}` handlers
(`internal/adapters/inbound/http/server.go`). Readiness does **not** probe the
upstreams: a slow or dead upstream shows up as request errors (`503`/`504`), not
as a pod restart. The configuration check is the boot itself: a pod with a
missing URL never becomes ready because the process exits.

## Compiled-in settings (not configurable)

These are constants in the source; changing them needs a code change.

| Setting | Value | Source |
| --- | --- | --- |
| HTTP server timeouts | `ReadHeaderTimeout` 5 s, `ReadTimeout` 15 s, `IdleTimeout` 60 s | `cmd/api/main.go` (`run`) |
| Graceful shutdown | SIGINT/SIGTERM closes the listener; in-flight requests get 20 s | `cmd/api/main.go` (`run`) |
| Telemetry flush on shutdown | 5 s, a failed flush is a WARN, never a non-zero exit | `cmd/api/telemetry.go` (`telemetryFlushTimeout`) |
| Metric export interval | 15 s | `internal/adapters/outbound/telemetry/telemetry.go` (`metricInterval`) |
| Request body limit | 1 MiB (`413` above it) | `internal/adapters/inbound/http/middleware.go` (`maxBodyBytes`) |
| Upstream reply cap | 4 MiB per reply | `internal/adapters/outbound/rest/client.go` (`maxReplyBytes`) |
| Upstream HTTP client | no redirects followed, no client-level timeout (the route budget is the only clock), 32 idle connections per host, idle timeout 90 s, `HTTP_PROXY` family honoured | `internal/adapters/outbound/rest/client.go` (`New`) |
| State cookie | name `composition.CookieName`, `Path=/api/storefront`, 30 days, `HttpOnly`, `SameSite=Lax` | `internal/adapters/inbound/http/server.go` (`cookie`) |
| Route prefix | `/api/storefront` is optional on the wire and stripped before routing | `internal/adapters/inbound/http/server.go` (`stripBase`) |

## What is deliberately absent

- **No database or Kafka variables.** The binary reads no `DATABASE_URL` and no
  `KAFKA_BROKERS`; the Kafka writer and CloudEvents packages in the tree are
  scaffold leftovers that `cmd/api` never wires (see
  [Architecture](/docs/overview/architecture)).
- **No auth variables.** REST is unauthenticated fleet-wide.
- **No `*_MODE` variable.** There are no modes; the chart refuses any `*_MODE`
  entry in `extraEnv`. The assistant's choice of reasoner is `ASSISTANT_REASONER`
  for that reason.
- **`SHUTDOWN_DRAIN_DELAY` is not read by the binary.** The chart's
  `config.shutdownDrainDelay` only sizes the pod's grace period.
- **Chart values.** `charts/storefront-bff` maps these variables onto the pod
  (`config.*`, `otel.*`, `environment`); see the [Runbook](/docs/operations/runbook).
