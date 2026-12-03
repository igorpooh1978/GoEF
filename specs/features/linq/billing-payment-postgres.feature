@LINQ-BILLING-PG-001
Feature: Read checkout payments and page through expired trials on PostgreSQL
  # Issue: https://github.com/igorpooh1978/GoEF/issues/42

  @LINQ-BILLING-PG-001-S01
  Scenario: Project checkout payments with an optional tariff
    Given payments with matched and missing tariffs and populated and null optional fields
    When the caller projects the checkout payment and its team's name
    Then one SQL command joins the team and left-joins the tariff
    And SQL COALESCE uses the tariff code when the title is absent
    And UUIDs, minor amounts, optional values and timestamps match EF Core and direct pgx

  @LINQ-BILLING-PG-001-S02
  Scenario: Bind each payment lookup and limit team access
    Given payments belonging to distinct teams and separate provider identifiers
    When the caller fetches a payment by team and payment ID, provider ID, or payment ID
    Then the respective SQL predicates and bindings select the same row as EF Core and direct pgx
    And a wrong team and unknown payment identifiers return a missing result

  @LINQ-BILLING-PG-001-S03
  Scenario: Select only overdue trial checkouts
    Given pending and nonpending checkouts for overdue, boundary and future subscriptions
    And some teams have complimentary, active or missing subscriptions
    When the caller selects checkouts before a supplied cutoff
    Then the server enforces each checkout and subscription filter and the strict cutoff
    And the resulting checkout IDs and provider IDs match EF Core and direct pgx

  @LINQ-BILLING-PG-001-S04
  Scenario: Page on an exclusive native UUID cursor with a SQL limit
    Given more eligible checkouts than fit in one page and payment IDs ordered as native UUIDs
    When the caller requests the first page, successive pages and a page after an excluded payment
    Then SQL uses ascending UUID order, a bound limit and an exclusive bound cursor when supplied
    And pages contain the same rows in order as EF Core and direct pgx with empty results at the end
