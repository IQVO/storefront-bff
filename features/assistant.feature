# assistant.feature — the conversational shopping assistant (docs/adr/0010).
# The real edge and the real assistant use case run over a scripted upstream;
# the model is a scripted reasoner. The model reads and advises with the L1/L2
# tools only, a cart change is a proposal the shopper clicks, and the
# deterministic responder answers whenever the model does not.
Feature: A shopper chats with the storefront assistant

  Background:
    Given the upstream answers "GET /products" with status 200 and body {"items":[{"catalogItemId":"p1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true},{"catalogItemId":"p2","title":"Glass Kettle","effectivePrice":{"amountMinor":2999,"currency":"USD"},"inStock":true,"purchasable":true}]}
    And the upstream answers "GET /products/p1" with status 200 and body {"catalogItemId":"p1","title":"Steel Kettle","inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"}}

  Scenario: with the model off, the deterministic responder searches the shopper's words
    When the shopper says "Hi! I'm looking for a steel kettle, please"
    Then the edge answers status 200
    And the turn is answered by the deterministic responder
    And the turn shows 2 products
    And the turn proposes nothing
    And the last upstream call was "GET /products" carrying the query "limit=6&q=steel+kettle"

  Scenario: the model searches and proposes a cart line, and nothing is written
    Given the assistant model calls "search_catalog" with {"query":"kettle"}
    And the assistant model calls "propose_cart_line" with {"productId":"p1","quantity":2,"reason":"Steel lasts longer."}
    And the assistant model answers "The Steel Kettle is $19.99. Add two?"
    When the shopper says "two kettles please"
    Then the edge answers status 200
    And the turn is answered by the model
    And the turn proposes adding 2 of "p1"
    And the turn hands off to "/cart"
    And the upstream received no write

  Scenario: the model can never call an L3 tool
    Given the assistant model calls "update_cart" with {"cartId":"c1","idempotencyKey":"k","lines":[{"catalogItemId":"p1","quantity":1}]}
    And the assistant model answers "I cannot change your cart."
    When the shopper says "put a kettle in my cart"
    Then the turn is answered by the model
    And the model's call to "update_cart" was refused with "tool-not-offered"
    And no upstream was called

  Scenario: the model reads only the shopper's own cart
    Given the page holds the state cookie "c=c1"
    And the upstream answers "GET /carts/c1" with status 200 and body {"cartId":"c1","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true}}
    And the assistant model calls "get_cart" with {"cartId":"c2"}
    And the assistant model calls "get_cart" with {}
    And the assistant model answers "Your cart is ready."
    When the shopper says "is my cart ready?"
    Then the model's call to "get_cart" was refused with "validation-failed"
    And the last upstream call was "GET /carts/c1" with no query and no Idempotency-Key
    And the turn hands off to "/checkout"

  Scenario: a failing model falls back to the deterministic answer
    Given the assistant model fails
    When the shopper says "kettle"
    Then the edge answers status 200
    And the turn is answered by the deterministic responder
    And the turn shows 2 products

  Scenario: a transcript that does not end with the shopper is refused before any call
    When the page sends "POST /api/storefront/assistant/turns" with body {"messages":[{"role":"shopper","text":"hi"},{"role":"assistant","text":"hello"}]} and no Idempotency-Key
    Then the edge answers status 422
    And the edge answers the problem "validation-failed"
    And no upstream was called

  # ADR 0011: the shopper rates a reply; the rating is counted and logged,
  # never stored, and carries no free text.
  Scenario: the shopper rates a reply down with a reason
    When the shopper rates the turn "turn-0123456789abcdef01234567" as "down" because "wrong_product"
    Then the edge answers status 202
    And the edge answers with an empty body
    And no upstream was called

  Scenario: a rating that smuggles free text is refused
    When the page sends "POST /api/storefront/assistant/feedback" with body {"turnId":"turn-0123456789abcdef01234567","rating":"down","comment":"the kettle was ugly"} and no Idempotency-Key
    Then the edge answers status 400
    And the edge answers the problem "malformed-request"

  Scenario: a rating of a turn id the assistant never mints is refused
    When the shopper rates the turn "turn-1" as "up"
    Then the edge answers status 422
    And the edge answers the problem "validation-failed"

  Scenario: a client over its rate is refused before the model is asked
    Given the assistant allows 1 request per minute per client
    And the assistant model answers "Here is a kettle."
    When the shopper says "a kettle"
    Then the edge answers status 200
    When the shopper says "another kettle"
    Then the edge answers status 429
    And the edge answers the problem "rate-limited"
    And the edge answers the header "Retry-After" as "60"
    And the model was asked 1 time
