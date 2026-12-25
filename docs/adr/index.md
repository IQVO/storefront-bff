---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `storefront-bff`, in the order they were taken. The ADR bodies are
immutable; a changed decision gets a new ADR that supersedes the old one. The
*Status* column is copied from each ADR's own status line.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](/docs/adr/0001-storefront-bff-bounded-context) | Storefront BFF is a bounded context of the storefront domain | Accepted (bootstrap). Design source: warehouse-docs `storefront/model/model.yaml`, context `storefront-bff`. |
| [0002](/docs/adr/0002-storefront-bff-assumptions) | Storefront BFF design assumptions | Accepted. Design source: warehouse-docs `storefront/model/model.yaml` (context `storefront-bff`), the campaign plan section 4.7 and the upstream OpenAPI contracts. |
| [0003](/docs/adr/0003-fleet-observability-standard) | Adopt the fleet observability standard (logs, metrics, traces) | Accepted (2026-10-29). |
| [0004](/docs/adr/0004-bff-relays-the-category-tree) | The BFF relays the category tree | Accepted (2026-10-29). |
| [0005](/docs/adr/0005-delivery-dates-carry-the-window-time-zone) | Delivery dates carry the window's time zone | Accepted (2026-10-30). |
| [0006](/docs/adr/0006-adopt-the-fleet-rest-api-guideline) | Adopt the fleet REST API guideline | Accepted (2026-11-01). Supersedes ADR 0002 A3. |
| [0007](/docs/adr/0007-batch-delivery-estimates-capacity-band-and-consolidated-tier) | Batch delivery estimates, the capacity band and the CONSOLIDATED tier | Accepted (2026-11-18). Refines ADR 0006 for one safe POST. |
| [0008](/docs/adr/0008-mcp-surface) | A shopper-shaped MCP surface that hands the purchase to the shopper | Accepted (2026-12-02). Unauthenticated by fleet rule; no `complete_checkout`; `continue_url` hand-off into the web storefront. |
| [0009](/docs/adr/0009-a2a-agent) | An A2A agent with two goal-shaped skills, and a reorder suggestion on the MCP surface | Accepted (2026-12-02). Amends ADR 0008 in one place: the MCP tool budget goes from 8 to 9 (`suggest_reorder`, L2). `find_products_with_delivery` (L1) and `prepare_checkout` (L3) on one agent card; no completion skill, no shopper, address or card field; unauthenticated by fleet rule. |
| [0010](/docs/adr/0010-conversational-shopping-assistant) | A conversational shopping assistant inside the storefront edge | Accepted (2026-12-05). `POST /assistant/turns` in `cmd/api`; the model gets only the MCP surface's L1/L2 tools plus `propose_cart_line`; cart changes are proposals the shopper clicks; per-turn envelope (deadline, tool-call budget, repeat guard); deterministic fallback; stateless, message text never logged; unauthenticated by fleet rule. |
| [0011](/docs/adr/0011-assistant-rate-limits-and-shopper-feedback) | Assistant rate limits and shopper feedback | Accepted (2026-12-06). Per-client token bucket on `POST /assistant/turns` and `POST /assistant/feedback` (`ASSISTANT_RATE_PER_MINUTE`, 429 `rate-limited` + `Retry-After`); the chart's Kong half (`kongPlugins.assistantRateLimit`: rate-limiting plugin on a second HTTPRoute with Exact matches); `POST /assistant/feedback` (rating up/down, closed reason set, no free text, counted and logged, not stored). |
| [0012](/docs/adr/0012-assistant-evaluation-suites) | Evaluation suites for the shopping assistant | Accepted (2026-12-06). Deterministic prompt-injection / hostile-model suite in PR CI (`evals-tests`); nightly real-model run `model-evals.yml` (34 cases, k=3, pass@k / pass^k, secret `ANTHROPIC_API_KEY`); advisory LLM-as-judge with a written rubric and human labels; replies that leak the prompt, relay planted text or claim a cart action fall back. |
| [0013](/docs/adr/0013-fleet-observability-standard-v2) | Fleet observability standard v2 | Accepted (2026-12-25). Extends ADR 0003. |
