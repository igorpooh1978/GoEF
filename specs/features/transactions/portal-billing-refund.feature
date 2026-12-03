@TX-PG-REFUND-001
Feature: Reconcile a billing refund once inside a native PostgreSQL transaction
  GoEF issue #46 tracks the portal Refund and ApplyRefund workflows.

  @TX-PG-REFUND-001-S01
  Scenario: Repeat an operator refund or a verified provider refund
    Given a settled payment with its credited period
    When I refund it and repeat the operator request and provider notification
    Then the operator repeat reports already refunded and the notification succeeds without changing it
    And only one refund marker, subscription change and refund audit persist

  @TX-PG-REFUND-001-S02
  Scenario: Serialize parallel refunds for one team
    Given settled payments and separate PostgreSQL sessions
    When duplicate, mixed and distinct refunds compete for the same team
    Then PostgreSQL reports the actual blocking backends
    And one refund audit persists per payment
    And refunds for different payments remove both credited durations

  @TX-PG-REFUND-001-S03
  Scenario: Shorten by the original credited duration
    Given explicit and historical credited periods, including a month end and later renewals
    When I apply a verified refund
    Then a unique positive period determines the duration removed and the resulting subscription status
    And later credits and renewal history remain intact
    And an unknown or ambiguous period leaves the term unchanged and produces one explanatory audit

  @TX-PG-REFUND-001-S04
  Scenario: Guard the sender and incomplete local payments
    Given missing, mismatched and unsettled payments and an injectable local sender
    When I request or apply a refund
    Then only valid settled payments can reach the sender or record a refund
    And a sender failure leaves local state unchanged
    And a matching pending callback can be processed after settlement when delivered again

  @TX-PG-REFUND-001-S05
  Scenario: Roll back local refund writes when the database rejects the audit
    Given a settled payment and a database rule rejecting its refund audit
    When the transaction tries to record the refund
    Then the audit fails after the payment and subscription writes reached PostgreSQL
    And a separate session still sees the original payment, subscription and audit state
    And a later verified notification records the refund once
