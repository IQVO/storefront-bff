# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzToolArguments` | `internal/adapters/inbound/mcp` | FuzzToolArguments: the arguments of a tool call are arbitrary JSON from a model. Whatever they are, a call to any tool ends as a tool result (success or IsError), never a protocol failure or a panic, and an error result never echo |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzParseUpstreamAnswers` | `internal/application/views` | FuzzParseUpstreamAnswers: whatever bytes an upstream answers with, no parser panics; each returns either ErrMalformed or a view that marshals to JSON and keeps the contract that lists are arrays, never null. |
| `FuzzParsersIgnoreUnknownFields` | `internal/application/views` | FuzzParsersIgnoreUnknownFields: a field the parser does not name never reaches the view, whatever JSON the extra field holds: adding a secret member at the top of any accepted answer leaves the view unchanged and absent from its J |
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/application/usecases` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzGetOrderComposesAnyUpstreamAnswers` | `internal/application/usecases` | FuzzGetOrderComposesAnyUpstreamAnswers: the order, its tracking and the checkout totals are three upstream answers the BFF joins into one document. Whatever bytes each of them is, GetOrder neither panics nor fails with an unclassi |
| `FuzzAgentUseCasesOverAnyUpstreamAnswer` | `internal/application/usecases` | FuzzAgentUseCasesOverAnyUpstreamAnswer: every agent read (cart, search, product with its estimate, delivery ranking, reorder suggestion, checkout preparation) is built from upstream answers it does not control. For any two bodies  |
| `FuzzRefusalOf` | `internal/application/usecases` | FuzzRefusalOf: any upstream error body becomes a bounded, single-line refusal: a slug of at most 64 characters without spaces or colons, never empty, and a title and detail cut to 200 characters on one line. |
| `FuzzDecodeToolArguments` | `internal/application/usecases` | FuzzDecodeToolArguments: the arguments of a model's tool call are arbitrary JSON. The strict decoder either fills the typed struct or refuses with a validation error that never echoes the arguments, and an accepted call never carr |
| `FuzzValidateTranscript` | `internal/domain/assistant` | FuzzValidateTranscript: any transcript text either is rejected with an *InvalidError, or fits every bound. |
| `FuzzSearchQuery` | `internal/domain/assistant` | FuzzSearchQuery: any message gives a query within its bounds that no longer changes when derived again. |
| `FuzzClaimsCartAction` | `internal/domain/assistant` | FuzzClaimsCartAction: never panics; a reply flagged as a claim names one of the acts the assistant cannot do. |
| `FuzzShopperMentioned` | `internal/domain/assistant` | FuzzShopperMentioned: never panics; a mention is a real substring of a shopper message, and an assistant message never counts. |
| `FuzzCanonicalArgs` | `internal/domain/assistant` | FuzzCanonicalArgs: arbitrary model arguments (any JSON object) give a key that is JSON for the same arguments, and canonicalising the decoded key gives the key again. |
| `FuzzDecodeState` | `internal/domain/composition` | FuzzDecodeState: any cookie value decodes without panic to a state whose ids are valid or empty, and that state survives an encode/decode round trip. |
| `FuzzAllowedNeverAdmitsAPathTrick` | `internal/domain/composition` | FuzzAllowedNeverAdmitsAPathTrick: for any call, Allowed does not panic, and an allowed path has no empty, dot or encoded segment and no query or fragment, so an id can never alter the upstream path. |
| `FuzzContinueURL` | `internal/domain/composition` | FuzzContinueURL: for any base and cart id, ContinueURL never panics; when the base is a valid web base the link parses, stays on the base's host and carries the cart id intact. |
| `FuzzPostalPrefixOf` | `internal/domain/composition` | FuzzPostalPrefixOf: never panics, and a successful prefix is exactly three upper-case ASCII letters or digits. |
| `FuzzLooksLikeCardNumber` | `internal/domain/composition` | FuzzLooksLikeCardNumber: never panics; a number it flags holds only digits, spaces and dashes (13 to 19 digits), so a token with any other character is never mistaken for a card. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestParseProductRoundTripProp` | `internal/application/views` | TestParseProductRoundTripProp: a product the contract can express survives marshal and parse unchanged (lists stay arrays, prices and flags keep their values). |
| `TestParseSearchRoundTripProp` | `internal/application/views` | TestParseSearchRoundTripProp: a page of hits survives marshal and parse in the same order with its cursor. |
| `TestParseCartRoundTripProp` | `internal/application/views` | TestParseCartRoundTripProp: a cart the shopping-cart contract can express survives its wire form: the quote, selections, estimate and readiness come back as they were and the destination prefix maps null to "". |
| `TestParseOrderRoundTripProp` | `internal/application/views` | TestParseOrderRoundTripProp: the order and its tracking, composed upstream as two members of one document, come back as one view: each group gets the verdict, shipment time and tracking numbers of the tracking group with its own n |
| `TestParseEstimateTakesTheFirstItemProp` | `internal/application/views` | TestParseEstimateTakesTheFirstItemProp: of a batch estimate only the first item's options and constraints are read, in order; the destination and time come from the batch. |
| `TestParsersNeverLeakAnUnnamedFieldProp` | `internal/application/views` | TestParsersNeverLeakAnUnnamedFieldProp: a shopper id or a saved address added at any depth of an upstream answer changes nothing in the view and is absent from its JSON (the safe shape is the default). |
| `TestReplaceCartAgainstAStatefulCartProp` | `internal/application/usecases` | TestReplaceCartAgainstAStatefulCartProp: a model-based test of the replace-all update (update_cart) against an in-memory shopping-cart provider that enforces its own invariants and the idempotency contract. Whatever order the page |
| `TestValidateTranscriptMatchesItsRulesProp` | `internal/domain/assistant` | TestValidateTranscriptMatchesItsRulesProp: a transcript is accepted exactly when it holds 1..20 messages, each by the shopper or the assistant with 1..2000 characters that are not blank and hold no NUL, the last one the shopper's; |
| `TestLastShopperTextProp` | `internal/domain/assistant` | TestLastShopperTextProp: the text of the last shopper message, or "" when the shopper wrote nothing. |
| `TestShopperMentionedProp` | `internal/domain/assistant` | TestShopperMentionedProp: an id typed as a whole word by the shopper is found (surrounding punctuation and a closing full stop do not matter); the same id inside a longer word, or only in an assistant message, is not. |
| `TestValidPostalPrefixProp` | `internal/domain/assistant` | TestValidPostalPrefixProp: exactly three ASCII letters or digits. |
| `TestSearchQueryProp` | `internal/domain/assistant` | TestSearchQueryProp: the query is at most six lower-case non-filler words in at most 200 bytes, and deriving a query from a query changes nothing. |
| `TestDeterministicAnswerProp` | `internal/domain/assistant` | TestDeterministicAnswerProp: the deterministic reply names the query and the count of what was found, and the one proposal it makes is always one the basket accepts and never for a product that cannot be bought. |
| `TestBasketProp` | `internal/domain/assistant` | TestBasketProp: after any sequence of AddProduct and Propose calls the basket holds at most six distinct products in first-seen order and at most four proposals, one per product, each refused or accepted by the rules and the last  |
| `TestChooseHandoffProp` | `internal/domain/assistant` | TestChooseHandoffProp: a ready cart goes to the checkout, otherwise proposals go to the cart page, otherwise there is no hand-off. |
| `TestTokenBudgetProp` | `internal/domain/assistant` | TestTokenBudgetProp: against a per-UTC-day ledger, over any time-ordered sequence of spends: a turn is allowed exactly while the day's spend is under the limit, a spend of zero or less changes nothing, a new UTC day starts from ze |
| `TestRateBucketProp` | `internal/domain/assistant` | TestRateBucketProp: a full bucket gives exactly PerMinute tokens at one instant; a refused take says how long to wait and succeeds after exactly that wait; over any time-ordered run the successes never exceed the burst plus what t |
| `TestRetryAfterSecondsProp` | `internal/domain/assistant` | TestRetryAfterSecondsProp: the wait in whole seconds, rounded up, at least 1. |
| `TestEnvelopeProp` | `internal/domain/assistant` | TestEnvelopeProp: the control envelope against a model: an unknown tool is refused first, then an exhausted budget, then a repeat; only admitted calls spend budget and are remembered. |
| `TestCanonicalArgsProp` | `internal/domain/assistant` | TestCanonicalArgsProp: the repeat-guard key of a call is JSON that decodes back to the same arguments, "{}" for none, and the same for two maps with the same content (key order never matters). |
| `TestClaimsCartActionProp` | `internal/domain/assistant` | TestClaimsCartActionProp: a first-person claim of a cart change or a purchase is caught whatever the case, punctuation, apostrophe or surrounding words; text made only of words that cannot form a claim never is. |
| `TestValidateFeedbackProp` | `internal/domain/assistant` | TestValidateFeedbackProp: accepted exactly for a minted turn id, up or down and a reason from the closed set (or none); the label of a reason is the reason or "none". |
| `TestValidIDMatchesItsShapeProp` | `internal/domain/composition` | TestValidIDMatchesItsShapeProp: ValidID accepts exactly 1..128 characters of [A-Za-z0-9._-] that start alphanumeric. |
| `TestStateRoundTripProp` | `internal/domain/composition` | TestStateRoundTripProp: Decode(Encode(s)) == s for every state of valid ids, and the empty state encodes to "". |
| `TestDecodeStateOnlyKeepsValidIDsProp` | `internal/domain/composition` | TestDecodeStateOnlyKeepsValidIDsProp: whatever the cookie holds, every id of the decoded state is valid or empty, and decoding is stable: a decoded state re-encodes to a cookie that decodes to the same state. |
| `TestValidClientKeyMatchesItsShapeProp` | `internal/domain/composition` | TestValidClientKeyMatchesItsShapeProp: 1..128 visible ASCII characters, nothing else. |
| `TestMintKeyProp` | `internal/domain/composition` | TestMintKeyProp: the minted key is deterministic, has the fixed shape, and distinct (route, subject, key) triples mint distinct keys (the field separator keeps ("a","bc") and ("ab","c") apart). |
| `TestDiffLinesTransformsCurrentIntoDesiredProp` | `internal/domain/composition` | TestDiffLinesTransformsCurrentIntoDesiredProp: applying the operations to the current lines gives exactly the desired lines; the operations are minimal (no touch of a line already as desired), sorted, and empty exactly when nothin |
| `TestValidateLinesMatchesItsRulesProp` | `internal/domain/composition` | TestValidateLinesMatchesItsRulesProp: ValidateLines accepts exactly at most 50 lines, valid ids of at most 64 characters, quantities 1..99 and no id twice. |
| `TestReorderLinesProp` | `internal/domain/composition` | TestReorderLinesProp: one line per positive-quantity item in first-seen order, the quantity is the sum cut to 99, Capped names exactly the cut items, Dropped counts the items past 50, and the plan is a valid cart. |
| `TestRankOffersIsATotalOrderProp` | `internal/domain/composition` | TestRankOffersIsATotalOrderProp: the ranking is a permutation numbered 1..n, ordered by the ranking key, independent of the input order (offer ids are distinct, so the order is total) and stable on re-ranking. |
| `TestRankOffersPrefersTheEarlierDayThenTheCheaperChargeProp` | `internal/domain/composition` | TestRankOffersPrefersTheEarlierDayThenTheCheaperChargeProp: a readable earlier day always beats a later or unreadable one, and on the same days a known charge beats an unknown one and a lower one beats a higher one. |
| `TestAssessCheckoutProp` | `internal/domain/composition` | TestAssessCheckoutProp: a cart goes to the shopper (requires_escalation) exactly when every fact holds; a closed cart is not_open with one error; every other cart is incomplete with at least one error message and no info. |
| `TestPostalPrefixOfProp` | `internal/domain/composition` | TestPostalPrefixOfProp: the prefix is the first three ASCII letters or digits, upper-cased; fewer than three means refused; a prefix is its own prefix. |
| `TestLooksLikeCardNumberProp` | `internal/domain/composition` | TestLooksLikeCardNumberProp: any 13-19 digit number with a correct Luhn digit is a card number (separators do not matter); the same number with a wrong check digit, or any other length, is not. |
| `TestContinueURLKeepsTheShopperOnTheStorefrontProp` | `internal/domain/composition` | TestContinueURLKeepsTheShopperOnTheStorefrontProp: for any valid web base and any cart id, the link stays on the base's scheme and host, carries the cart id (whatever its bytes) as the one query parameter, points at the checkout o |
| `TestAllowedRoutesAreExactlyTheTemplatesProp` | `internal/domain/composition` | TestAllowedRoutesAreExactlyTheTemplatesProp: every template filled with valid ids is allowed; the same path with another method or an invalid id in a slot is not; the returned map is a copy. |
| `TestBudgetsForProp` | `internal/domain/composition` | TestBudgetsForProp: every class gets its own budget; an unknown class falls back to the command budget; only all-positive budgets validate. |

## Not covered, and why

- Aggregates and consumers not listed above have example and BDD tests only; they are the next targets.
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Findings

- **Bug (fixed, own commit `fix: GetOrder no longer panics on a JSON null order body`)**: `Gateway.GetOrder` panicked (assignment to entry in nil map) when customer-ordering answered 200 with the JSON body `null`; it is now a 503 upstream-unavailable like any undecodable body. Seed: `internal/application/usecases/testdata/fuzz/FuzzGetOrderComposesAnyUpstreamAnswers/null-order-body`. Found by `FuzzGetOrderComposesAnyUpstreamAnswers`.
- **Bug (fixed, kit)**: `decodeStrict` used `dec.More()` to reject trailing data, which is false before a closing bracket, so a body like `{}}` was accepted; the second token must now be EOF (`internal/application/usecases/dates.go`).
- **Observation (not changed)**: `composition.ValidWebBase("http://h#")` is true (url.Parse reports an empty fragment as none), so `ContinueURL` would return `http://h#/cart?cartId=…`, a link whose path and cart id sit inside the fragment. The base is operator config (WEB_URL), not shopper input; a tightening of ValidWebBase (reject a trailing `#`) is a contract change, so it is left to the owners. Seed `internal/domain/composition/testdata/fuzz/FuzzContinueURL/ef5b1d2d6b1b4e71` keeps the case; the fuzz oracle skips bases containing `#`.
- **Observation (stdlib)**: `decodeArgs` (assistant tool arguments) matches member names case-insensitively even with `DisallowUnknownFields` (encoding/json), so `{"inStoCk":null}` is accepted as `inStock`; harmless, the fuzz oracle is case-insensitive.
- **Observation**: the shared cart-update rule is verified against an in-memory shopping-cart provider (idempotency contract, quote invalidation on change). A retry of an update that reported a failed quote legitimately re-requests the quote under the same key (new write), so the model excludes that case from the 'retry replays, executes nothing' property.
