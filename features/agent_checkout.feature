# agent_checkout.feature — the shopper-shaped MCP surface (docs/adr/0008): an
# outside shopping agent builds a cart, prepares the checkout and hands the
# shopper a link into the web storefront. The real MCP server and the real
# composition use cases run over a scripted upstream (the shopping-cart service
# keeps its carts and idempotency keys); an agent can never place the order.
Feature: An agent prepares a checkout and hands off to the shopper

  Background:
    Given the web storefront is at "https://shop.example"
    And the shopping-cart service keeps carts and their idempotency keys
    And the upstream answers "GET /products" with status 200 and body {"items":[{"catalogItemId":"p1","title":"Steel Kettle","effectivePrice":{"amountMinor":1999,"currency":"USD"},"inStock":true,"purchasable":true}],"facets":[]}
    And the upstream answers "GET /products/p1" with status 200 and body {"catalogItemId":"p1","title":"Steel Kettle","hazmat":false,"fragile":false,"inStock":true,"purchasable":true,"effectivePrice":{"amountMinor":1999,"currency":"USD"}}
    And the upstream answers "POST /delivery-estimates" with status 200 and body {"computedAt":"2026-12-02T10:00:00Z","destinationPostalPrefix":"787","estimates":[{"catalogItemId":"p1","quantity":1,"options":[{"tier":"NEXT_DAY","window":{"start":"2026-12-03T14:00:00Z","end":"2026-12-04T02:00:00Z","timeZone":"America/Chicago"}}],"constraints":[]}]}
    And the upstream answers "GET /delivery-charge-schedules/current" with status 200 and body {"tiers":[{"tier":"NEXT_DAY","charge":{"amountMinor":599,"currency":"USD"}},{"tier":"STANDARD","charge":{"amountMinor":0,"currency":"USD"}}]}

  Scenario: agent builds a cart, prepares checkout, receives continue_url
    When the agent calls "search_catalog" with {"query":"kettle","inStock":true}
    Then the tool succeeds
    And the result has "items.0.catalogItemId" equal to "p1"
    When the agent calls "get_product" with {"productId":"p1","postalCode":"78701"}
    Then the tool succeeds
    And the result has "product.effectivePrice.amountMinor" equal to "1999"
    And the result has "delivery.options.0.tier" equal to "NEXT_DAY"
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    Then the tool succeeds
    And the result has "cartId" equal to "cart-1"
    When the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","postalCode":"78701","lines":[{"catalogItemId":"p1","quantity":2}]}
    Then the tool succeeds
    And the result has "cart.lines.0.quantity" equal to "2"
    And the result has "cart.destinationPostalPrefix" equal to "787"
    And the result has "cart.deliveryGroups.0.offers.0.offerId" equal to "of-std"
    When the agent calls "rank_delivery_options" with {"cartId":"cart-1"}
    Then the tool succeeds
    And the result has "groups.0.recommendedOfferId" equal to "of-nd"
    And the result has "groups.0.ranked.0.charge.amountMinor" equal to "599"
    When the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-2","lines":[{"catalogItemId":"p1","quantity":2}],"deliverySelections":[{"groupNo":1,"offerId":"of-nd"}]}
    Then the tool succeeds
    And the result has "cart.selections.0.offerId" equal to "of-nd"
    When the agent calls "prepare_checkout" with {"cartId":"cart-1","idempotencyKey":"k-prepare-1"}
    Then the tool succeeds
    And the result has "status" equal to "requires_escalation"
    And the result has "messages.0.code" equal to "shopper-confirms-on-web"
    And the continue URL opens the checkout page of cart "cart-1" on the web storefront
    And no upstream call reached the checkout service
    And no upstream call reached the customer-ordering service
    And every upstream write carried a minted Idempotency-Key
    And no result ever carried a shopper or an address field

  Scenario: a cart that is not ready is handed over with what is missing
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":1}]}
    And the agent calls "prepare_checkout" with {"cartId":"cart-1","idempotencyKey":"k-prepare-1"}
    Then the tool succeeds
    And the result has "status" equal to "incomplete"
    And the result has "messages.0.code" equal to "destination-required"
    And the continue URL opens the cart page of cart "cart-1" on the web storefront

  Scenario: an emptied cart with a destination asks for no delivery quote
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","postalCode":"78701","lines":[]}
    Then the tool succeeds
    And the result has "cart.destinationPostalPrefix" equal to "787"
    And the result has no "messages.0"

  Scenario: two lines in one update both go through under one key
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":1},{"catalogItemId":"p2","quantity":4}]}
    Then the tool succeeds
    And the result has "cart.lines.1.quantity" equal to "4"

  Scenario: a retried update with the same key and the same lines changes nothing
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":1}]}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":1}]}
    Then the tool succeeds
    And the result has "cart.lines.0.quantity" equal to "1"

  Scenario: a key reused for a different change to the same line is refused
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":1}]}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-2","lines":[]}
    And the agent calls "update_cart" with {"cartId":"cart-1","idempotencyKey":"k-update-1","lines":[{"catalogItemId":"p1","quantity":2}]}
    Then the tool fails with "idempotency-key-reused"

  Scenario: retrying create_cart with the same key returns the same cart
    When the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    And the agent calls "create_cart" with {"idempotencyKey":"k-create-1"}
    Then the tool succeeds
    And the result has "cartId" equal to "cart-1"

  Scenario: an unknown cart is a tool error with the upstream slug
    When the agent calls "get_cart" with {"cartId":"cart-404"}
    Then the tool fails with "not-found"

  Scenario: an order is read without its shopper or address
    Given the upstream answers "GET /orders/ord-1" with status 200 and body {"orderId":"ord-1","shopperId":"shopper-9","status":"SHIPPED","destinationPostalPrefix":"787","shipTo":{"line1":"1 Main St"},"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2}],"groups":[{"groupNo":1,"tier":"NEXT_DAY","status":"SHIPPED","lineNos":[1],"deliverByEarliest":"2026-12-03T14:00:00Z","deliverByLatest":"2026-12-04T02:00:00Z"}]}
    And the upstream answers "GET /orders/ord-1/tracking" with status 200 and body {"orderId":"ord-1","groups":[{"groupNo":1,"status":"SHIPPED","packages":[{"trackingNumber":"1Z999","destinationKind":"SHIP_TO"}]}]}
    When the agent calls "get_order_status" with {"orderId":"ord-1"}
    Then the tool succeeds
    And the result has "status" equal to "SHIPPED"
    And the result has "groups.0.trackingNumbers.0" equal to "1Z999"
    And no result ever carried a shopper or an address field

  Scenario: a past order is suggested back as cart lines the agent can send to update_cart
    Given the upstream answers "GET /orders/ord-1" with status 200 and body {"orderId":"ord-1","shopperId":"shopper-9","status":"DELIVERED","destinationPostalPrefix":"787","shipTo":{"line1":"1 Main St"},"lines":[{"lineNo":1,"catalogItemId":"p1","quantity":2},{"lineNo":2,"catalogItemId":"p9","quantity":1}],"groups":[]}
    And the upstream answers "GET /products/p9" with status 200 and body {"catalogItemId":"p9","title":"Old Mug","inStock":false,"purchasable":true,"effectivePrice":{"amountMinor":500,"currency":"USD"},"listPrice":{"amountMinor":700,"currency":"USD"}}
    When the agent calls "suggest_reorder" with {"orderId":"ord-1"}
    Then the tool succeeds
    And the result has "lines.0.catalogItemId" equal to "p1"
    And the result has "lines.0.quantity" equal to "2"
    And the result has "lines.0.available" equal to "true"
    And the result has "lines.0.currentPriceChanged" equal to "false"
    And the result has "lines.1.catalogItemId" equal to "p9"
    And the result has "lines.1.available" equal to "false"
    And the result has "lines.1.unavailableReason" equal to "out-of-stock"
    And the result has "lines.1.currentPriceChanged" equal to "true"
    And no upstream call reached the checkout service
    And no upstream call reached the shopping-cart service
    And no result ever carried a shopper or an address field

  Scenario: the agent can never complete the purchase
    Then the server offers no tool named "complete_checkout"
    And the server offers no tool named "confirm_checkout"
    And the server offers no tool named "get_me"
