@TX-PG-APPLY-001
Feature: Settle a billing payment once inside a native PostgreSQL transaction
  GoEF issue #44 tracks the portal Apply workflow.

  @TX-PG-APPLY-001-S01
  Scenario: Replay a successful payment and backfill the provider reference
    Given a pending payment and a subscription ending on January 31
    When I apply success, replay it with a provider reference, and replay it again
    Then the subscription ends on February 28 and exactly one payment period and audit commit
    And each eligible destination has one notification
    And an absent provider reference is filled once without changing the credited period

  @TX-PG-APPLY-001-S02
  Scenario: Concurrent deliveries of the same payment settle it once
    Given one transaction has applied the payment and pauses before commit
    When another backend delivers success for the same payment
    Then PostgreSQL reports the second backend waiting on the first
    And a separate connection sees no uncommitted settlement
    And both calls finish with one committed renewal, audit and notification per eligible destination

  @TX-PG-APPLY-001-S03
  Scenario: Acquire the team, payment and subscription locks in that order
    Given a transaction holds the payment row
    When a settlement acquires the team row and waits on the payment
    Then an independent session can claim the subscription row
    And after payment is released the settlement holds both earlier locks while waiting on the subscription
    And it completes once the held locks are released

  @TX-PG-APPLY-001-S04
  Scenario: Keep one notification when a destination already has the dedupe key
    Given an unapplied payment and an outbox row with its destination dedupe key
    When I successfully apply the payment
    Then the existing destination notification remains unique
    And the renewal, payment marker and audit still commit
    And an independently seeded renewal interval stays unique when the payment is credited

  @TX-PG-APPLY-001-S05
  Scenario: Roll back every write on a late outbox constraint failure
    Given a pending payment with two eligible notification destinations
    When the settlement reaches the outbox inserts
    Then PostgreSQL accepts the first notification and rejects the second
    And the subscription, renewal history, audit, payment marker and first notification all roll back
    And a new caller attempt after removing the fixture trigger settles once and notifies both destinations

  @TX-PG-APPLY-001-S06
  Scenario: Apply the payment snapshot guards
    Given missing, mismatched and nonterminal payment snapshots
    When I process the snapshots and a cancellation
    Then only the valid cancellation updates the pending payment
    And no renewal, audit or notification is created
    And an invalid tariff or missing subscription prevents settlement

  @TX-PG-APPLY-001-S07
  Scenario: Concurrent distinct payments on one team credit consecutive periods
    Given two valid pending payments for the same team
    When the second settlement waits while the first finishes
    Then both payments are credited and the second period starts at the end of the first
    And each payment contributes its own renewal, audit and deduplication key

  @TX-PG-APPLY-001-S08
  Scenario: Filter notification destinations within the settlement transaction
    Given provider connections with different states and purposes and a subscription with a provider package
    When I settle with provider flags or a suspended team
    Then the payment and audit commit
    And only eligible destinations receive an outbox row
