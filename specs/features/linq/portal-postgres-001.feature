@LINQ-PORTAL-PG-001
Feature: Read billing data and settle a subscription on PostgreSQL 16.15
  # Issue: https://github.com/igorpooh1978/GoEF/issues/40

  @LINQ-PORTAL-PG-001-S01
  Scenario: Project checkout price and currency by tariff code
    Given billing tariffs with a price greater than the exact integer range of float64
    When the caller requests the price and currency for a supplied code
    Then one SQL command projects only price and currency and binds the code
    And its result equals direct pgx on the same fixtures, including an unknown code

  @LINQ-PORTAL-PG-001-S02
  Scenario: Order active plans and combine equality filters in SQL
    Given subscription plans with active and inactive entries and nullable minor-unit prices
    When the caller lists active plans by code and looks up a plan by code and active status
    Then filtering, conjunction, and ordering are translated to SQL with bound values
    And the results equal direct pgx in order, nullability, and exact integer value

  @LINQ-PORTAL-PG-001-S03
  Scenario: Project a team's subscription and plan through native UUID keys
    Given teams subscribed to different plans with UUIDv7 identifiers
    When the caller reads a subscription by team and projects its plan code and package
    Then the command joins the relations on their UUID keys and binds the team UUID
    And the typed result equals direct pgx and preserves all UUID bits

  @LINQ-PORTAL-PG-001-S04
  Scenario: Commit a subscription update, audit and outbox atomically
    Given an owned pgx transaction and a separate observer
    When the caller updates a subscription, inserts a JSONB audit entry and inserts a notification
    Then a typed read sees the change on the same backend as the write before commit
    And the observer sees all three changes together after commit

  @LINQ-PORTAL-PG-001-S05
  Scenario: Roll back earlier writes when the outbox insert is rejected
    Given a transaction has changed a subscription and inserted its audit
    When PostgreSQL rejects the outbox insert because its provider connection is missing
    Then rolling back preserves the original subscription and removes the audit
    And no outbox row is visible to an independent observer

  @LINQ-PORTAL-PG-001-S06
  Scenario: JSONB distinguishes SQL NULL, JSON null and empty containers
    Given audit records with SQL NULL, JSON null, an empty object, an empty array, and a large JSON number
    When the caller projects nullable raw JSON through the backend and a native pgx transaction
    Then the result equals direct pgx byte for byte and keeps each value distinct

  @LINQ-PORTAL-PG-001-S07
  Scenario: A typed read enlists in a caller-owned pgx transaction
    Given an existing pgx transaction that has changed a subscription
    When a GoEF participant reads the updated subscription and detaches
    Then only the pgx owner controls completion
    And the owner can still read and roll back the change
