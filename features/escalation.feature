Feature: Escalation of an open request when its pick face empties (ADR 0019)
  With REPLENISHMENT_ESCALATION=on, a NORMAL request still open when its face
  has nothing available becomes URGENT, once. With it off (the default)
  nothing changes.

  Scenario: An open NORMAL request is raised once when the face empties
    Given replenishment escalation is on
    And site "WH1" has forward bin "WH1-FWD-A01" for "SKU-1" and reserve bins "WH1-RSV-A07"
    And a policy for "SKU-1" at site "WH1" with min 10 max 60 and multiple 1
    And bin "WH1-FWD-A01" of site "WH1" holds 8 on hand and 0 reserved of "SKU-1"
    And bin "WH1-RSV-A07" of site "WH1" holds 100 of "SKU-1"
    When bin "WH1-FWD-A01" of site "WH1" holds 5 on hand and 5 reserved of "SKU-1"
    Then the last ReplenishmentPriorityRaised fact raises the request for "SKU-1" at site "WH1" to "URGENT" at version 2
    When bin "WH1-FWD-A01" of site "WH1" holds 0 on hand and 0 reserved of "SKU-1"
    And I evaluate site "WH1"
    Then the sweep raised 0, found 1 already open, 0 healthy, 0 without policy and 0 without source
    And the published events are "ReplenishmentPolicyDeclared,ReplenishmentRequested,ReplenishmentPriorityRaised"

  Scenario: A completed request is not escalated
    Given replenishment escalation is on
    And site "WH1" has forward bin "WH1-FWD-A01" for "SKU-1" and reserve bins "WH1-RSV-A07"
    And a policy for "SKU-1" at site "WH1" with min 10 max 60 and multiple 1
    And bin "WH1-FWD-A01" of site "WH1" holds 8 on hand and 0 reserved of "SKU-1"
    And bin "WH1-RSV-A07" of site "WH1" holds 100 of "SKU-1"
    When inventory relocates 52 units of "SKU-1" from "WH1-RSV-A07" to "WH1-FWD-A01" at site "WH1" with reason "REPLENISHMENT" referencing the request for "SKU-1"
    And bin "WH1-FWD-A01" of site "WH1" holds 60 on hand and 60 reserved of "SKU-1"
    Then the published events are "ReplenishmentPolicyDeclared,ReplenishmentRequested,ReplenishmentCompleted,ReplenishmentRequested"

  Scenario: Off by default, an emptied face changes nothing
    Given site "WH1" has forward bin "WH1-FWD-A01" for "SKU-1" and reserve bins "WH1-RSV-A07"
    And a policy for "SKU-1" at site "WH1" with min 10 max 60 and multiple 1
    And bin "WH1-FWD-A01" of site "WH1" holds 8 on hand and 0 reserved of "SKU-1"
    And bin "WH1-RSV-A07" of site "WH1" holds 100 of "SKU-1"
    When bin "WH1-FWD-A01" of site "WH1" holds 0 on hand and 0 reserved of "SKU-1"
    Then the request for "SKU-1" at site "WH1" is at version 1
    And the published events are "ReplenishmentPolicyDeclared,ReplenishmentRequested"
