# ADR 0011: Assistant rate limits and shopper feedback

## Status

Accepted (2026-12-06). Records the assistant's rate limiting (the BFF half and the chart's Kong route) and shopper feedback, two of the remediations from the fleet's 2026-12-06 AI product assessment. The daily token budget is recorded in the implementation notes of [ADR 0010](/docs/adr/0010-conversational-shopping-assistant) and is the third leg of the same cost control. Adds one REST route (`POST /assistant/feedback`) and a 429 to `POST /assistant/turns`; nothing in ADRs 0001 to 0010 changes. Authentication stays out (fleet rule since 2026-09-11; ADR 0010 decision 8).

### Implementation notes (2026-12-06)

The precedence described under "Precedence relied on" did not hold on this cluster. Kong runs the traditional router, and the Kong Ingress Controller turns both HTTPRoutes into regex paths with `regex_priority` 0. The traditional router breaks that tie by creation time, so the older main route served the assistant paths and Kong applied no rate limit: 21 direct calls in one minute all reached the BFF. The assistant HTTPRoute now carries `konghq.com/regex-priority: "100"`. With it, the 21st call in a minute gets `429` with `Retry-After` from Kong. `test_kong_config.py` pins the annotation.

## Context

`POST /assistant/turns` (ADR 0010) can ask a paid model on every call, and it is unauthenticated. The daily token budget (D3) caps what one pod spends per day, but one client can still spend that whole budget in minutes and leave every other shopper with the deterministic fallback. The assessment that triggered the remediation also found no signal of answer quality: nobody can tell a helpful reply from a wrong one.

What is in place, read rather than assumed:

- **Two ways in.** The web storefront (storefront-web) calls this edge **server-side, in-cluster**, through its own `/api/storefront` proxy to the api Service: those requests never pass Kong. Direct API callers (a script, an agent, a browser pointed at `localhost:8000`) arrive through Kong's Gateway API route of this chart (`<release>`, PathPrefix `/api/storefront`, prefix stripped).
- **No state.** The BFF has no database, no cache and no events (ADR 0001); every replica is equal and keeps nothing between requests except the per-pod token ledger of D3.
- **Kong configuration lives in the chart** (fleet decision 2026-10-13): KongPlugins and HTTPRoutes are rendered here and attached with the `konghq.com/plugins` annotation; warehouse-infra values switch them on.
- **Turn ids** are minted by the use case as `turn-` plus 24 lower-case hex digits (12 random bytes, `newTurnID`) and returned as `turnId`; the turn's log line and span carry it.

Alternatives weighed:

- **Kong alone.** Rejected: the shopper traffic does not pass Kong (storefront-web reaches the api in-cluster), so a gateway limit protects nothing on the path the model cost actually comes from. Kong only sees direct callers.
- **The BFF alone.** Rejected as the only control: direct callers would then be limited per BFF pod only, and a gateway-level limit also stops abusive traffic before it reaches a pod at all. Defence in depth: both.
- **A shared counter (Redis, the database of a sibling).** Rejected: the first state of this context for a soft limit. Per-pod counters over-admit by the replica count, which the budget of D3 already bounds.
- **Feedback with a free-text comment.** Rejected (see decision 4).
- **Storing feedback.** Rejected: the BFF stays stateless; a counter and a log line that joins the turn's own log line in Loki give the quality signal without a store.

## Decision

### 1. The BFF limiter (D4, BFF half)

`POST /assistant/turns` and `POST /assistant/feedback` sit behind a per-client token bucket in the inbound HTTP adapter (`limited`, `internal/adapters/inbound/http/ratelimit.go`), BEFORE the body is read, so a refused request never reaches the use case and never the model.

- **Rate.** `ASSISTANT_RATE_PER_MINUTE` (whole number `>= 1`, default 20; chart `assistant.ratePerMinute`, empty = the default). The burst equals the rate. Each route has its own bucket per client: rating a reply does not spend a turn.
- **Client key.** The first `X-Forwarded-For` entry, trimmed (the shopper's address storefront-web forwards), else the host of the peer address; cut at 64 characters so a forged header cannot grow memory. The header is client-controlled for direct callers: a caller who forges it gets a fresh bucket per forged address, which is why the Kong half limits by the connecting IP and why D3 caps the daily spend whatever the key.
- **Arithmetic.** Pure domain code, `assistant.RateBucket` (`internal/domain/assistant/ratelimit.go`, mutation-gated): the bucket is kept as the time it is full again (the generic cell rate algorithm, the exact equivalent of a token bucket); a request is allowed while that time is at most one burst ahead of now, and a refusal spends nothing and names the wait. `assistant.RetryAfterSeconds` rounds the wait up to whole seconds, at least 1.
- **Bounded memory.** `usecases.AssistantRateLimiter` holds one bucket per route and client behind a mutex, at most 10000. A full bucket is identical to a new one, so when a new client meets the cap every full bucket is forgotten (no limit is lost) and, if none is full, the one closest to full goes.
- **Answer.** `429 application/problem+json`, type `/problems/rate-limited`, title `Too many assistant requests from this client`, with `Retry-After` in whole seconds. Replay class **RETRYABLE** (the fleet idempotency rule): nothing was done and the answer depends on time, so it is never stored; this edge stores no answer at all (both routes are safe POSTs whose `Idempotency-Key` is ignored).
- **Signal.** Counter `storefront_bff.assistant.rate_limited{route}` (`/assistant/turns`, `/assistant/feedback`). Per pod, like the budget: N replicas admit up to N times the rate.

### 2. The Kong half in the chart (D4)

`kongPlugins.assistantRateLimit` (`enabled`, `minute`, `hour`; defaults off, 20, 300). When enabled together with `gatewayApi.enabled` the chart renders:

- a KongPlugin `<release>-assistant-rate-limit`: plugin `rate-limiting`, `config.minute` and `config.hour` from values, `limit_by: ip`, `policy: local` (counters in each Kong pod, no Redis or database);
- a second HTTPRoute `<release>-assistant` on the main route's parentRefs and backend, with one rule per path, an **Exact** match on `/api/storefront/assistant/turns` and `/api/storefront/assistant/feedback`, and the main route's rewrite (`/api/storefront` stripped; `ReplaceFullPath` to `/assistant/turns` and `/assistant/feedback`, because `ReplacePrefixMatch` is only valid with a `PathPrefix` match); annotated `konghq.com/plugins` = the enabled shared plugins (cors, opentelemetry, prometheus) plus the rate limit.

The shared annotation helper skips `assistantRateLimit`, so the main route never carries it; the generic KongPlugin loop skips it too (its name and config are specific). The CORS plugin now exposes `Retry-After` so a browser caller can read the wait.

**Precedence relied on.** Both routes attach to the same Gateway and listener, neither sets hostnames, and both match these two paths. The Gateway API specification (HTTPRoute, `httproute_types.go`) says routing configuration generated from HTTPRoutes MUST prioritize matches "across all rules specified on applicable Routes" giving precedence first to an **Exact** path match, then to the **PathPrefix** match with the most characters. The Kong Ingress Controller's HTTPRoute translator documents and implements that ordering. So `POST /api/storefront/assistant/turns` is served by `<release>-assistant` and its rate limit, and every other path, including `/api/storefront/assistant/turns/x`, stays on the main route. The chart tests assert the Exact type, the paths, the rewrite, the Gateway, the backend and both annotations; the precedence itself is Kong's and is verified live (a 429 from Kong on the 21st direct call in a minute) after warehouse-infra switches the value on.

### 3. Shopper feedback (D5)

`POST /assistant/feedback` (tag Assistant, operationId `recordAssistantFeedback`) runs `usecases.Assistant.RecordAssistantFeedback`. It is a SAFE POST shaped like `takeAssistantTurn`: an `Idempotency-Key` is optional and ignored, the 2xx declares `Idempotency-Replayed` as never set, the 409 is declared but never produced; the cookie is neither read nor set.

- **Body** `{turnId, rating, reason?}`, `additionalProperties: false`: `turnId` matches `^turn-[0-9a-f]{24}$` (the shape `newTurnID` mints, confirmed in code), `rating` is `up` or `down`, `reason` is one of `wrong_product`, `wrong_price_or_delivery`, `unhelpful`, `unsafe`, `other`. A body that is not this object (an unknown field such as a comment, a wrong type, trailing data) is 400 `malformed-request`; a value that breaks the rules is 422 `validation-failed` (the detail never echoes the value). The rules are pure domain code (`assistant.ValidateFeedback`, mutation-gated).
- **Answer** 202 with no body.
- **Recorded** as the counter `storefront_bff.assistant.feedback{rating, reason}` (`reason=none` when absent) and ONE info log line `assistant feedback` with `turn_id`, `rating` and `reason`, written with the request context so it carries `trace_id`; it joins the turn's own line (`turn_id`) in Loki. Nothing is stored and the turn id is not looked up (there is nothing to look it up in), so any well-formed id is accepted: the counter is a signal, not an audit.
- Behind the same per-client limit as turns (decision 1), with its own bucket.

### 4. Why there is no free text

The assistant's own transcript is never logged (ADR 0010 decision 6), and the feedback is only useful if it lands in logs and metrics. A free-text field would carry the shopper's words, possibly personal data, into both, and a metric label must be a bounded set anyway. A closed reason set gives the signal the dashboards and alerts need (which share of replies is rated down, and why) with nothing to redact. `TestLogHygiene_FeedbackLogsOnlyBoundedValues` pins that the line holds exactly the turn id, the rating and the reason, and that a smuggled `comment` is refused before any log line.

## Consequences

- The model cost of one client is bounded per minute (BFF) and, for direct callers, per minute and hour at the gateway; the daily budget (D3) bounds the pod. Three per-pod or per-Kong-pod bounds, no shared state.
- **Until storefront-web forwards the shopper's address** (`X-Forwarded-For` on its `/api/storefront` proxy, plan D4 web half), every shopper reaches the BFF from the storefront-web pod's address and shares ONE bucket per route: 20 turns a minute for the whole storefront. Release storefront-web's forwarding with or before this, or raise `assistant.ratePerMinute` until it lands.
- A client that forges `X-Forwarded-For` on a direct call gets a fresh BFF bucket per forged value; Kong's `limit_by: ip` (the connecting address) still holds it.
- A quality signal exists: `storefront_bff.assistant.feedback` by rating and reason, and a per-turn join in Loki. Feedback is not deduplicated: a shopper can rate one turn many times within the rate limit; the page sends one rating per turn (plan D6).
- Two new metrics (`storefront_bff.assistant.rate_limited`, `storefront_bff.assistant.feedback`), one new problem type (`rate-limited`), one new env var and two chart values. The OpenAPI change is additive (a new operation, a new 429 response).
