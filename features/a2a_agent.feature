# a2a_agent.feature — the storefront's A2A agent (docs/adr/0009): an outside shopping
# agent finds products with their delivery estimate, asks to prepare a checkout and
# receives the continue_url where the SHOPPER confirms. The real A2A adapter and the
# real composition use cases run over a scripted upstream, behind the SDK's own A2A
# client; the agent can never place the order.
Feature: An agent finds products, prepares a checkout and hands off to the shopper over A2A

  Background:
    Given the web storefront is at "https://shop.example"
    And the upstream answers "GET /products" with status 200 and body {"items":[{"catalogItemId":"p1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true,"shopperId":"shopper-9"}],"facets":[]}
    And the upstream answers "GET /products/p1" with status 200 and body {"catalogItemId":"p1","title":"Steel Kettle","hazmat":false,"fragile":false,"inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"}}
    And the upstream answers "POST /delivery-estimates" with status 200 and body {"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"}}],"constraints":[]}]}
    And the upstream answers "GET /carts/cart-7" with status 200 and body {"cartId":"cart-7","shopperId":"shopper-9","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":2}],"destinationPostalPrefix":"787","selections":[{"groupNo":1,"offerId":"of-nd"}],"deliveryQuote":{"quotedAt":"2026-12-02T10:00:00Z","groups":[{"groupNo":1,"lineNos":[1],"offers":[{"offerId":"of-nd","tier":"NEXT_DAY","deliverByEarliest":"2026-12-03","deliverByLatest":"2026-12-04","expiresAt":"2099-01-01T00:00:00Z"}]}]},"checkoutReadiness":{"ready":true,"allGroupsSelected":true,"noOfferExpired":true},"version":7}

  Scenario: agent finds products, prepares checkout, receives continue_url
    When the A2A agent asks for the skill "find_products_with_delivery" with {"query":"kettle","postalCode":"78701"}
    Then the skill answers data
    And the answer has "destinationPostalPrefix" equal to "787"
    And the answer has "products.0.catalogItemId" equal to "p1"
    And the answer has "products.0.effectivePrice.amountMinor" equal to "1999"
    And the answer has "products.0.delivery.options.0.tier" equal to "NEXT_DAY"
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-7","idempotencyKey":"k-prepare-1"}
    Then the skill answers data
    And the answer has "status" equal to "requires_escalation"
    And the answer has "messages.0.code" equal to "shopper-confirms-on-web"
    And the A2A continue URL opens the checkout page of cart "cart-7" on the web storefront
    And no upstream call reached the checkout service
    And no upstream call reached the customer-ordering service
    And no upstream write was made
    And no A2A answer ever carried a shopper or an address field

  Scenario: a cart that is not ready is handed over with what is missing
    Given the upstream answers "GET /carts/cart-8" with status 200 and body {"cartId":"cart-8","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":2}
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-8","idempotencyKey":"k-prepare-1"}
    Then the skill answers data
    And the answer has "status" equal to "incomplete"
    And the answer has "messages.0.code" equal to "destination-required"
    And the A2A continue URL opens the cart page of cart "cart-8" on the web storefront

  Scenario: the delivery quote refresh is keyed, and the A2A key is not the MCP key
    Given the upstream answers "GET /carts/cart-8" with status 200 and body {"cartId":"cart-8","state":"OPEN","lines":[{"catalogItemId":"p1","quantity":1}],"destinationPostalPrefix":"787","selections":[],"checkoutReadiness":{"ready":false,"allGroupsSelected":false,"noOfferExpired":true},"version":2}
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-8","idempotencyKey":"k-same"}
    And the agent calls "prepare_checkout" with {"cartId":"cart-8","idempotencyKey":"k-same"}
    And the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-8","idempotencyKey":"k-same"}
    Then every upstream write carried a minted Idempotency-Key
    And the delivery quote requests of cart "cart-8" carried 2 different keys

  Scenario: a preparation without an idempotency key never reaches the cart service
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-7"}
    Then the skill answers the problem "invalid-argument" with status 400
    And no upstream call was made

  Scenario: an unknown cart is an in-band problem with the upstream slug
    Given the upstream answers "GET /carts/cart-404" with status 404 and body {"type":"/problems/not-found","title":"No such cart","status":404}
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-404","idempotencyKey":"k-1"}
    Then the skill answers the problem "not-found" with status 404

  Scenario: a search that needs a destination is refused in-band
    When the A2A agent asks for the skill "find_products_with_delivery" with {"query":"kettle"}
    Then the skill answers the problem "invalid-argument" with status 400
    And no upstream call was made

  Scenario: a shopper or an address argument is refused, never ignored
    When the A2A agent asks for the skill "find_products_with_delivery" with {"query":"kettle","postalCode":"78701","shopperId":"shopper-9"}
    Then the skill answers the problem "invalid-argument" with status 400
    When the A2A agent asks for the skill "prepare_checkout" with {"cartId":"cart-7","idempotencyKey":"k-1","shipToAddressId":"addr-1"}
    Then the skill answers the problem "invalid-argument" with status 400
    And no upstream call was made

  Scenario: the A2A agent can never complete the purchase
    When the A2A agent asks for the skill "complete_checkout" with {"cartId":"cart-7"}
    Then the skill answers the problem "unknown-skill" with status 400
    And the A2A agent card offers exactly the skills "find_products_with_delivery" and "prepare_checkout"
    And no upstream call was made
