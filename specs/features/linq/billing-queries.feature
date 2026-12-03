@LINQ-BILLING-001
Feature: Portable payment lookups and expired checkout pages
  GoEF issue #42 tracks the HockeyTeamPortal billing query shape.

  @LINQ-BILLING-001-S01
  Scenario Outline: Resolve payment details with or without a matching tariff
    Given isolated payment, team and tariff rows on <provider>
    When I fetch details by team and payment ID, payment ID, or provider payment ID
    Then one parameterized SQL command joins the team and left joins the tariff
    And the result matches the native query including the title fallback and exact amount
    And the joined title is SQL NULL when the tariff is missing
    And a payment ID cannot match a different team in the scoped lookup

    Examples:
      | provider   |
      | PostgreSQL |
      | SQLite     |
      | MySQL      |
      | SQL Server |

  @LINQ-BILLING-001-S02
  Scenario Outline: Select a bounded canonical UUID page of expired trial checkouts
    Given pending and nonpending checkouts for missing, active, complimentary and paid trial subscriptions on <provider>
    And the trial deadlines are before, at and after the cutoff
    When I request the first page and later pages using exclusive UUID cursors
    Then one parameterized SQL query per page filters eligible rows and bounds their count
    And the pages omit the cutoff boundary and agree with the native canonical UUID order
    And the first page omits the cursor condition and the final page is empty

    Examples:
      | provider   |
      | PostgreSQL |
      | SQLite     |
      | MySQL      |
      | SQL Server |
