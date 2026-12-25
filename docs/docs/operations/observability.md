---
id: observability
title: Observability
sidebar_label: Observability
sidebar_position: 3
description: "Metrics, traces, logs, exporter variables and the dashboards and alerts that exist for the Storefront BFF."
---

# Observability

`cmd/api` follows the fleet observability standard
([ADR 0003](/docs/adr/0003-fleet-observability-standard), [ADR 0013](/docs/adr/0013-fleet-observability-standard-v2)): JSON logs on stdout
correlated with traces, OTLP/gRPC traces and metrics to a Collector. The
instruments are the ones the libraries register, plus the shopping assistant's
own ([ADR 0010](/docs/adr/0010-conversational-shopping-assistant), [ADR 0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback)): its turn, rate-limit and feedback counters,
its daily token budget gauges and the OTel GenAI client metrics of the model
adapter. There are no other business counters and no queue gauges (there is
nothing to queue). Source: `cmd/api/telemetry.go`,
`internal/adapters/outbound/telemetry/telemetry.go`,
`internal/adapters/httpobs/observability.go`,
`internal/application/usecases/assistant*.go`,
`internal/adapters/outbound/llm/anthropic/telemetry.go`.

## Exporter configuration

| Variable | Default | Effect |
| --- | --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | OTLP/gRPC for traces and metrics; bare `host:port` or URL |
| `OTEL_SERVICE_NAME` | `storefront-bff` | `service.name`; also the server-span and metric scope name |
| `SERVICE_VERSION` | `dev` | `service.version` |
| `ENVIRONMENT` | `local` | `deployment.environment.name` |
| `LOG_LEVEL` | `info` | slog level (see [Configuration](/docs/operations/configuration)) |

Export is non-blocking and lazy: an absent Collector drops telemetry, never
blocks boot or a request. Metrics are pushed every 15 s (`PeriodicReader`);
traces go through the SDK batch processor. Exporter errors are logged at DEBUG
only (`opentelemetry error`), so a silent pipeline is diagnosed with
`LOG_LEVEL=debug`. The W3C `traceparent` and `baggage` propagators are installed.
The chart default endpoint is `otel-collector.observability.svc.cluster.local:4317`
(`otel.enabled: true`); when `otel.enabled` is false the four OTel variables are
not rendered and the binary uses its own defaults above.

## Metrics

| Instrument | Type | Unit | Attributes | Source |
| --- | --- | --- | --- | --- |
| `http.server.request.duration` | histogram (float64; buckets 5 ms … 10 s) | `s` | `http.method`, `http.scheme`, `http.route` (chi route pattern, absent for unmatched routes) | `otelchimetric.NewServerRequestDuration` in `httpobs/observability.go` |
| `http.server.active_requests` | up-down counter | `{request}` | HTTP method and scheme | `otelchimetric.NewServerActiveRequests`, same file |
| Go runtime metrics | gauges and counters | per instrument | none | `go.opentelemetry.io/contrib/instrumentation/runtime` (`runtime.Start`): goroutines, heap, GC |
| `storefront_bff.assistant.turns` | counter (int64) | none | `source` (`model`, `deterministic`), `outcome` (`ok`, `fallback`, `error`), `reason` (`none`, `model_failed`, `timeout`, `breaker_open`, `budget_exhausted`, `deterministic_configured`) | `usecases/assistant.go` |
| `storefront_bff.assistant.tokens_spent_today` | observable gauge (int64) | `{token}` | none | model tokens (input + output) this pod spent on the current UTC day; resets at 00:00 UTC (`usecases/assistant_budget.go`) |
| `storefront_bff.assistant.token_budget` | observable gauge (int64) | `{token}` | none | `ASSISTANT_DAILY_TOKEN_BUDGET` of this pod; alert on `tokens_spent_today / token_budget` |
| `storefront_bff.assistant.rate_limited` | counter (int64) | none | `route` (`/assistant/turns`, `/assistant/feedback`) | requests refused with 429 `rate-limited` by the per-client limit (`ASSISTANT_RATE_PER_MINUTE`, [ADR 0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback)) before any work (`usecases/assistant_ratelimit.go`) |
| `storefront_bff.assistant.feedback` | counter (int64) | none | `rating` (`up`, `down`), `reason` (`none`, `wrong_product`, `wrong_price_or_delivery`, `unhelpful`, `unsafe`, `other`) | one per accepted `POST /assistant/feedback` (ADR 0011); the share of `down` is the assistant's quality signal (`usecases/assistant_ratelimit.go`) |
| `gen_ai.client.token.usage` | histogram (int64; semconv buckets 1 … 67108864) | `{token}` | `gen_ai.operation.name=chat`, `gen_ai.provider.name=anthropic`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.token.type` (`input`, `output`) | one pair of records per successful Messages API call, from its `usage` object (cached input tokens count as input) (`llm/anthropic/telemetry.go`) |
| `gen_ai.client.operation.duration` | histogram (float64; semconv buckets 10 ms … 81.92 s) | `s` | the same minus `gen_ai.token.type`; `gen_ai.response.model` only on success; `error.type` on failure (`timeout`, `http_4xx`, `http_5xx`, `breaker_open`, `transport`) | one record per Messages API call (`llm/anthropic/telemetry.go`) |

Prometheus names the first one `http_server_request_duration_seconds_*` with the
resource label `service_name` (this is what the dashboard queries). The runtime
metric names depend on the contrib version (`go_goroutine_count` or
`runtime_go_goroutines`); the dashboard accepts both.

The edge keeps no other metric. No metric carries a message text or a turn id
(bounded label sets only). In particular there is no per-upstream metric:
use the client spans below, or the upstream's own telemetry, to see which
dependency is slow.

## Traces

| Span | Created by | Name | Notes |
| --- | --- | --- | --- |
| Server | `otelchi.Middleware(serviceName, WithChiRoutes(r))` | route pattern (`/carts/{id}/lines`) | one per request, the access-log record carries its ids |
| Client | `otelhttp` in `internal/adapters/outbound/rest/redact.go` | HTTP client span per upstream call | child of the server span; carries `traceparent` upstream; the query string (login e-mail, search text) is kept off the span |
| MCP tool | `inbound/mcp/tracing.go` | `mcp.tool <name>` | one per `tools/call`, in error when refused or failed, without the error text; an unknown name is `unknown` |
| A2A skill | `inbound/a2a/skills.go` | `a2a.skill <id>` | one per skill run, in error on a problem answer; an unknown id is `unknown` |
| Assistant turn | `usecases/assistant.go` | `assistant.turn` | one per `POST /assistant/turns`: `gen_ai.request.model`, `warehouse.goal.id` (the turn id), `warehouse.goal.tool_calls`, `storefront.assistant.outcome`, `storefront.assistant.reason` |
| Assistant tool call | `usecases/assistant_invoker.go` | `execute_tool` | one per tool call the model asks for: `gen_ai.tool.name`, `warehouse.authority`; a refused call (not offered, budget spent, repeated) ends in error with the refusal. A name outside the catalogue is untrusted model text: it is recorded without control characters and cut to 64 runes ([ADR 0012](/docs/adr/0012-assistant-evaluation-suites)) |

A composed route (`GET /orders/{id}`, `POST /products/{id}/delivery-date-quotes`) shows
up as one server span with two or three client spans; a failed optional leg
(tracking, totals, charge schedule) is visible only as that child span's error,
not in the reply. Bodies and query strings are never put on spans or logs.

## Logs

JSON on stdout through `slog` (`time`, `level`, `msg` plus fields). The handler is
wrapped so a record written with a span context carries `trace_id` and
`span_id`.

| Message | Level | Fields | When |
| --- | --- | --- | --- |
| `http request` | INFO (2xx/3xx), WARN (4xx), ERROR (5xx) | `method`, `route`, `status`, `duration_ms`, `bytes`, `request_id` (+ `trace_id`, `span_id`) | once per request except `/healthz` and `/readyz` (which also leave no span or metric); `route` is the pattern, never the raw path (ids) |
| `storefront-bff listening` | INFO | `addr` | listener bound |
| `telemetry configured` | INFO | `service_name`, `otlp_endpoint` | after OTel setup |
| `assistant feedback` | INFO | `turn_id`, `rating`, `reason` (+ `trace_id`, `span_id`) | one per accepted `POST /assistant/feedback` ([ADR 0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback)); joins the turn's own log line on `turn_id` in Loki. Never any free text: the body has no such field (`TestLogHygiene_FeedbackLogsOnlyBoundedValues`) |
| `assistant model unavailable; answered deterministically` | WARN | `turn_id`, `reason` (`deadline`, `canceled`, `empty-reply`, `reply-refused`, `failed`), `tool_calls` (+ `trace_id`, `span_id`) | the model failed and the deterministic responder answered. `reply-refused`: the reply echoed the standing prompt, relayed an instruction planted in tool data, or claimed a cart change or a purchase ([ADR 0012](/docs/adr/0012-assistant-evaluation-suites)); the refused text is never logged. The metric's `reason` stays `model_failed` |
| `handler panic` | ERROR | `method`, `path` | a handler panicked; `path` has CR and LF stripped (`sanitizeLog`, so a crafted path cannot forge a log line); the panic value is deliberately not logged; the client gets a 500 problem |
| `telemetry flush failed on shutdown` | WARN | `error` | flush exceeded its 5 s |
| `storefront-bff stopped` | ERROR | `error` | boot failure or serve error; exit code 1 |

Request and response bodies, cookies, e-mails and addresses are never logged
(fitness tests `bff_no_body_logging_fitness_test.go` and
`bff_no_card_data_fitness_test.go`). An unmatched request is logged with route
`unmatched`, so a scanner cannot inject its path into the log.

## Dashboards and alerts that exist

Seen in `warehouse-infra` (`origin/develop`):

- Dashboard `terraform/dashboards/contexts/storefront-bff.json`
  (`/d/warehouse-storefront-bff`): Kong request rate, 5xx ratio and p95 request
  versus upstream latency for the `/api/storefront` route; per-route request
  rate and p95 from `http_server_request_duration_seconds` with
  `service_name=~"storefront-bff.*"`; goroutines and memory; Loki panels over
  `{app="storefront-bff"}` (live stream, volume by level, ERROR and WARN only).
- Alert group `warehouse-storefront-bff`: `WarehouseKong5xxRatioHigh` (more than
  5 % 5xx over 5 minutes, warning) and `WarehousePodRestarting` (two or more
  container restarts in 15 minutes, warning).
- Alert group `warehouse-storefront-bff-slo`: `WarehouseApiAvailabilityBurnFast`
  and `...BurnSlow` (99 % one-day availability SLO on Kong 5xx),
  `WarehouseApiLatencyBurnFast` and `...BurnSlow` (95 % of requests under about
  400–500 ms upstream latency), each needing at least 30 requests.

These are Kong-side and Kubernetes-side signals; there is no alert on the
`http.server.request.duration` metric itself and none on an individual upstream.
The alerts' `runbook_url` points at the pre-move `docs/operations/runbook.md`
path on `develop` (a redirect target to fix in warehouse-infra, out of scope
here); the current runbook is [Runbook](/docs/operations/runbook).
