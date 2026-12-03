@LINQ-REL-001
Feature: Portable typed relational projections and transactional reads
  GoEF issue #40 tracks the portable billing query shape.

  @LINQ-REL-001-S01
  Scenario Outline: Run a narrow filtered and sorted join on the server
    Given isolated subscriptions and plans with matching and nonmatching rows on <provider>
    When I project the subscription and plan columns with two filters and an ordering key
    Then one SQL command contains the inner join, conjunction and ordering with separate parameters
    And the typed list agrees with the direct database query, including SQL NULL and exact minor units

    Examples:
      | provider   |
      | PostgreSQL |
      | SQLite     |
      | MySQL      |
      | SQL Server |

  @LINQ-REL-001-S02
  Scenario Outline: Read one's own writes and roll back on the same connection
    Given a transaction and an observer holding the only two pool connections on <provider>
    When the transaction modifies a plan and runs the typed projection
    Then the typed single and list reads see the uncommitted price
    When I roll back the transaction
    Then the observer sees the original price and the completed transaction rejects reads

    Examples:
      | provider   |
      | PostgreSQL |
      | SQLite     |
      | MySQL      |
      | SQL Server |

  @LINQ-REL-001-S03
  Scenario Outline: Bind and retrieve UUIDv7 and JSON values through the provider mapping
    Given a disposable table created with the mapped UUID and JSON storage types on <provider>
    When I bind UUIDv7 keys and JSON documents and then filter on each UUIDv7 key
    Then the matching UUIDv7 bits and JSON values round-trip
    And SQL NULL is distinct from JSON null, an empty object, an empty array, and an empty string
    And a JSON integer above the floating-point exact range keeps every digit

    Examples:
      | provider   |
      | PostgreSQL |
      | SQLite     |
      | MySQL      |
      | SQL Server |
