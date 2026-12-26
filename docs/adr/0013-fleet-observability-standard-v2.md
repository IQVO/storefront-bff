# ADR 0013: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends [ADR 0003](/docs/adr/0003-fleet-observability-standard). Changes no route, event contract, environment variable or chart value.

## Context

The fleet standard v2 (reference: order-management) closes gaps this service also had: `/readyz` was traced and counted in the request metrics, MCP tool calls had no span, a client-chosen A2A skill id named a span, and the upstream client span recorded the full URL, so the shopper's e-mail (the login lookup) and search text reached the trace backend in the query string.

## Decision

1. The three routers share one chain, `internal/adapters/httpobs`: RequestID, otelchi, request duration and active requests, request log, panic recovery. `/healthz` and `/readyz` leave no span, metric or log line. The package takes over the former `adapters/inbound/requestlog`.
2. The upstream client span never sees the query string. It is set aside before `otelhttp` and restored before the request goes out.
3. Every MCP `tools/call` has one span (`mcp.tool <name>`), including calls refused before the handler. A failed call is marked in error without the error text.
4. Span names use only advertised tool and skill ids; anything else is `unknown`.
5. The panic log line carries `trace_id`/`span_id`. A fitness test fails on a JSON log handler without `telemetry.WithTraceContext`.

Business counters, Postgres and Kafka instrumentation do not apply: this is an edge with no database and no broker.

## Consequences

- Upstream client spans no longer show query parameters. Use the upstream's own telemetry, which shares the trace, to see them if it records them.
- A new MCP tool or A2A skill must be added to `spanTool` or `spanSkill`, or its spans read `unknown`.
