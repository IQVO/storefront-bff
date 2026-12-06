# ADR 0010: A conversational shopping assistant inside the storefront edge

## Status

Accepted (2026-12-05). Adds one REST route (`POST /assistant/turns`) to `cmd/api`, a pure domain package (`internal/domain/assistant`), a use case, a Reasoner port and one outbound model adapter. Nothing in ADRs 0001 to 0009 changes: the closed upstream allowlist, the budgets of the existing routes, the idempotency rule, the hand-off decision (no completion tool, no shopper, no address) and the MCP and A2A surfaces stand. Plan: `.hermes/plans/2026-12-05-storefront-shopping-assistant.md` (warehouse-systems), with its pinned contract.

### Implementation notes (2026-12-06)

Added by the AI product remediation (`.hermes/plans/2026-12-06-ai-product-remediation.md`, decisions D1 to D3); the decisions below stand, these notes extend decision 7 (telemetry) and bound the cost named under Consequences.

- **GenAI client telemetry (D1).** The model adapter parses the Messages API `usage` object and the response `model` of every call and records the OTel GenAI semantic-convention histograms `gen_ai.client.token.usage` (`{token}`; `gen_ai.operation.name=chat`, `gen_ai.provider.name=anthropic`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.token.type` input or output; cached input tokens count as input) and `gen_ai.client.operation.duration` (`s`; the same attributes minus the token type, plus `error.type` on failure, one of `timeout`, `http_4xx`, `http_5xx`, `breaker_open`, `transport`). The adapter records through a `Recorder` it receives (default: the OTel one over the global MeterProvider), so tests read a manual reader. The adapter resolves its model once (configured or `claude-sonnet-4-5`) and `cmd/api` logs it at boot; the boot line says `deterministic` when no model is configured, never an empty model.
- **Fallback reason (D2).** `storefront_bff.assistant.turns` gains the bounded label `reason`: `none` (the model answered), `model_failed` (an error or an empty reply), `timeout`, `breaker_open`, `budget_exhausted` and `deterministic_configured` (`ASSISTANT_REASONER=deterministic`). The `assistant.turn` span carries it as `storefront.assistant.reason`. An open breaker reaches the use case as `reasoning.ErrBreakerOpen`, wrapped by the adapter. The fallback WARN line keeps its own failure class.
- **Daily token budget (D3).** `ASSISTANT_DAILY_TOKEN_BUDGET` (whole number `>= 1`, default 2000000, chart value `assistant.dailyTokenBudget`) bounds the model tokens (input + output) one pod spends per UTC day. The rule is pure code, `assistant.TokenBudget` (allow while today's spend is under the limit, count an allowed turn in full, start again at 00:00 UTC; mutation-gated); the use case holds one per pod behind a mutex and spends what the reasoner reports, failed calls included. When it is spent the turn skips the model and the deterministic responder answers with `outcome=fallback`, `reason=budget_exhausted`; this is not an error. The observable gauges `storefront_bff.assistant.tokens_spent_today` and `storefront_bff.assistant.token_budget` (`{token}`) let an alert compute the share spent. The budget is per pod: N replicas spend at most N times it, and a restart starts the day from zero.

## Context

The sample storefront wants a chat panel: a shopper asks in plain words, an assistant finds products, explains prices and delivery, reads the shopper's cart and orders, and suggests what to put in the cart. The page (storefront-web) is BFF-only by its own ADR 0002: it talks to this edge and to nothing else.

What the repository already has, read rather than assumed:

- The shopper-shaped agent use cases behind the MCP surface (ADR 0008) and the A2A agent (ADR 0009): `SearchCatalog`, `ProductForDestination`, `ReadCart`, `OrderStatus`, `RankDelivery`, `SuggestReorder`, each built from the route use cases the REST edge calls, so the allowlist, the budgets, the per-host breaker and the typed views (no relayed body, no shopper id, no address) are one code path.
- No database, no events, no authentication (fleet rule since 2026-09-11). The `sf_state` cookie carries the cart, shopper and last checkout ids; it is state, not authentication.
- The fleet agent rules: every tool declares an authority (L1 read, L2 advise, L3 act with a human gate), and an agent pursues goals inside its own context; the coordination model reserves cross-context goal pursuit for the supervisor (warehouse-ops-agent).

Alternatives weighed:

- **A new assistant context or repository behind the web.** Rejected: storefront-web would need a second backend, breaking its BFF-only rule; and if that context called this BFF (over MCP) while the BFF relayed the chat to it, the two would form a context cycle.
- **A separate assistant calling product-discovery, pricing and delivery-promise directly.** Rejected: that is a cross-context goal pursuer, which the coordination model reserves for the supervisor, and it would duplicate the allowlist, the budgets and the view parsers this edge already owns.
- **A separate agent platform** (the Agentic Standard v2 alternative "agents outside their context"). Not adopted: agents stay inside their context.
- **Call the BFF's own MCP server from the assistant.** Rejected: a second hop and a second budget for the very use cases that are in-process already; the MCP adapter itself calls them in-process (additive-adapter rule).
- **Give the model the L3 tools (`create_cart`, `update_cart`, `prepare_checkout`) with a confirmation step.** Rejected: an unauthenticated endpoint cannot verify a human, and a chat confirmation is a sentence a model can misread. The page already has the human gate, the shopper's own click on an add-to-cart button.
- **Keep the conversation on the server.** Rejected: the BFF stores nothing (ADR 0001); a session store would be the first state of this context.

## Decision

### 1. The assistant is a use case of `cmd/api`

`POST /assistant/turns` (tag Assistant, operationId `takeAssistantTurn`) runs `usecases.Assistant.TakeAssistantTurn`. It is a SAFE POST shaped like `POST /delivery-estimates` (ADR 0007): nothing is stored, an `Idempotency-Key` is optional and ignored, the 200 never carries `Idempotency-Replayed`, and the 409 is declared but never produced. It reads the `sf_state` cookie when present and never sets it.

Request `{messages: [{role: shopper|assistant, text}], postalPrefix?}`; answer `{turnId, reply, products[], proposals[], handoff?, source}` (the contract in `apis/openapi.yaml`). A body that is not that object (an unknown field, a wrong type, trailing data) is 400 `malformed-request`; a transcript that breaks the rules is 422 `validation-failed`; 413 and the edge 503/504 apply as on every route.

### 2. Only L1 and L2 tools reach the model (AS-1)

The model is offered the six L1/L2 tools of the MCP surface under the same names and meaning (`search_catalog`, `get_product`, `get_cart`, `get_order_status` at L1; `rank_delivery_options`, `suggest_reorder` at L2) and one assistant-local L2 tool, `propose_cart_line`, which checks that the product can be bought, records a proposal and changes nothing. The calls run in-process against the same use cases as the MCP tools. `TestAssistantToolsAreTheL1AndL2ToolsOfTheMCPSurface` reads the MCP golden registry (`internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`) as data and fails when the assistant's tool set is anything but its L1/L2 subset plus `propose_cart_line`.

Two arguments never come from the model alone:

- the cart is the cookie's: `get_cart` and `rank_delivery_options` read the cart id the edge took from `sf_state`; a different id from the model is refused;
- an order id must appear as a word in one of the shopper's own messages before `get_order_status` or `suggest_reorder` reads it.

### 3. Proposals instead of L3

A cart change is returned as a proposal `{kind: add_to_cart, productId, title, quantity 1..99, reason}` (at most four per turn, one per product). The page shows it as a button; the shopper's click runs the existing `POST /carts/{id}/lines` with the page's own Idempotency-Key, a human action, so no `initiated_by` is recorded. Checkout stays a hand-off: the turn may carry `handoff` `{kind: checkout, path: /checkout}` when the shopper's cart was read and is ready, or `{kind: view_cart, path: /cart}` when it proposes lines. The page owns both pages.

### 4. A control envelope per turn (coordination model)

- a deadline: `BUDGET_ASSISTANT_TURN_MS` (25 s); the model gets the turn budget minus the query budget, so the fallback still has time to answer;
- a tool-call budget: `ASSISTANT_MAX_TOOL_CALLS` (8); a call past it is refused, not run;
- a repeat guard: the same tool with the same canonical arguments twice in one turn is refused;
- a refused or unknown tool (any L3 name included) is answered to the model as an error it can read; nothing runs.

The envelope and every rule above are pure code in `internal/domain/assistant` (standard library only, 100 % statement coverage, mutation efficacy 100 % under gremlins).

### 5. The deterministic responder is the arbiter

`ASSISTANT_REASONER` is `deterministic` (the default) or `llm`. With `llm`, any model failure (an error, a timeout, an open breaker, an empty reply) is not an error of the turn: the deterministic responder answers and `source` says `deterministic`. That responder turns the shopper's last message into a catalog search (filler words stripped, at most six words), shows the priced hits (at most six), proposes one unit only when exactly one product that can be bought matched, and answers from fixed templates. Only its own search failing is an error (503 or 504, like the other routes).

The model adapter (`internal/adapters/outbound/llm`) drives a hosted Messages API with tool use over `net/http`, with a bounded loop (the last round forbids tools), a per-call timeout under the turn deadline, no retry (the fallback is the recovery) and the REST client's per-host circuit breaker. Its system prompt keeps the model to the tool results, tells it prices are minor units, forbids it to claim a cart change, routes suggestions through `propose_cart_line` and forbids asking for card data or addresses. No host is hard-coded (`TestNoInOrgNetworkRoute`): `LLM_BASE_URL` is required with `llm`, and the chart supplies the provider's public URL by default.

### 6. Stateless, and the text is never logged

The transcript round-trips from the page: at most 20 messages of at most 2000 characters each, the last one the shopper's. The BFF stores nothing. Message texts are never logged: the access log carries the route pattern only, the fallback log line carries the turn id, a failure class and the number of tool calls, and the model adapter's errors carry a status and an error type, never a provider message (`TestLogHygiene_AssistantNeverLogsMessageText`).

### 7. Telemetry (AS-7)

One span per turn, `assistant.turn`, with `gen_ai.operation.name=chat`, `gen_ai.agent.name=storefront-assistant`, `gen_ai.request.model`, `warehouse.goal.id` (the turn id) and `warehouse.goal.tool_calls`; one span per tool call, `execute_tool`, with `gen_ai.tool.name` and `warehouse.authority`. The counter `storefront_bff.assistant.turns{source, outcome}` counts turns answered by the model, answered after a fallback, and failed.

### 8. No authentication

The route is unauthenticated like every route of the edge (`TestNoAuthMiddlewareReintroduced`). The consequence of ADR 0008 decision 4 holds: whoever holds a cart cookie can have its cart read; the assistant reads no shopper, no address and no payment data, and it cannot change anything.

## Consequences

- The web storefront gets a chat panel without a second backend; the assistant reuses the MCP surface's use cases, so a fix there fixes both.
- A model outage degrades the answer, never the route: the deterministic responder still searches the catalog.
- The model API key is a new secret of this context, held in an existing Kubernetes Secret (`assistant.llm.existingSecret`); the chart refuses `llm` without it and never renders a Secret.
- The model API is a new outbound dependency outside the composition allowlist. It is not an upstream of the network: it receives the transcript and tool results (catalog, cart and order views without shopper data) and nothing else.
- Each turn costs model tokens; the tool-call budget and the round limit bound them.
- Not built here, by decision: any L3 tool for the model, a stored conversation, streaming answers, and any shopper, address or payment data in a turn.
