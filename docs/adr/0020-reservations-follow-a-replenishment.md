---
id: 0020-reservations-follow-a-replenishment
title: "ADR 0020: Reservations follow a replenishment"
sidebar_label: "0020 Work-driven replenishment"
---

# ADR 0020: Reservations follow a replenishment

## Status

Proposed (2027-01-02). Would extend [ADR 0002](0002-aggregates-and-detection-policy.md),
[ADR 0003](0003-local-copies-and-consumed-contracts.md) and
[ADR 0019](0019-escalate-an-open-request-when-its-face-empties.md), and amend invariants 2 and 3 of ADR 0002.
It is the work-driven part that ADR 0019 left open. Nothing here is built. It needs a companion ADR in
inventory-storage before any code.

## Context

A line of 30 reserved against a pick face holding 10 is served as 10 from the face and 20 from reserve bins
(inventory-storage ADR 0050, forward first, then spill). The picker is not told to go to reserve: the line is split,
so wes-work-planning releases it with no pick plan. Replenishment should bring those 20 to the face, ordered ahead of
routine refills.

Today it cannot:

- A relocation moves only usable stock (inventory-storage `relocation.go` `drawPlan`, `stock_unit.go`
  `RelocateOut`). The 20 reserved eaches stay in reserve.
- Confirm-pick decrements the units the reservation names (`confirm_pick.go`). Moving other stock and letting the
  picker take 30 from the face leaves the ledger wrong in two bins.
- A source bin whose stock is all reserved has nothing usable, so this context sees no source
  (`detection/source.go` `eligible`).
- A request cannot exceed the policy maximum (`replenishment/request.go` `validatePlanSizing`).

"Reservations cannot move" is only partly true. `Reservation.MoveAllocation` exists and a cycle count uses it
(inventory-storage ADR 0062, `cycle_count_shortfall.go`). Relocation does not use it. As written it also keeps the
old bin id, and it would write two rows with one `(reservation_id, stock_unit_id)` primary key if two source units
moved into one destination.

Who tells a picker a bin (all on `develop`, 2027-01-02):

- wes-work-planning `pick_source.go`: with `PICK_SOURCE_MODE=slotplan` (default) an order pick has no plan. With
  `allocation` it gets the reserved bin only when the line has exactly **one** allocation.
- So on the event path a reservation with two or more allocations is never bound to a bin, in either mode.
  warehouse-floor-client does not read reservations.
- warehouse-infra sets neither `PICK_SOURCE_MODE` nor order-management's `ALLOCATION_DETAIL_MODE`.

## Decision

**The ledger moves the promise with the stock, and states how much promise is waiting. This context only decides what
to move.** No read model of released work, no new event type, no synchronous call, and no change to
wes-work-planning, fulfillment-execution or order-management.

### Language

**Committed stock** of a bin: reserved eaches that a replenishment may carry to the pick face. A reservation is
carriable when all of this holds: it is ACTIVE, not past its expiry, has two or more allocations, and is not a
transfer allocation. The allocated stock unit is loose, fleet-owned and in no container.

### inventory-storage (owner of the ledger), behind `REPLENISHMENT_MOVES_RESERVED=off|on`, default `off`

1. `BinStockLevelChanged` gains an optional `movable_reserved`: the committed stock of that (bin, SKU). Omitted when
   zero or when the flag is off. It is an absolute, versioned value like `on_hand`, so redelivery and
   bin level resync (ADR 0056) need nothing new.
2. A relocation with reason `REPLENISHMENT` (system-set only, ADR 0041), in its one unit of work:
   1. expires any due reservation on the source units, as other reads do;
   2. draws committed stock first, oldest reservation first, then usable stock;
   3. creates the destination unit with on hand equal to the moved quantity and reserved equal to the carried part;
   4. re-points the allocations to that unit **and its bin**, merged to one row per (reservation, unit);
   5. saves bins, stock units, then reservations, in the ADR 0059 order, version-guarded.
3. The reservation's quantity, status and expiry do not change. Other relocation reasons are unchanged.

The moved quantity is already on `TaskCompleted`, so the REPLENISH chain carries nothing new. A partial completion
carries what it can.

### This context, behind `WORK_DRIVEN_REPLENISHMENT=off|on`, default `off`

1. The bin level copy stores `movable_reserved` (0 when absent).
2. A face with a policy and committed stock C above zero in a reserve bin is replenished whatever its level:
   - **Source:** the reserve bin with the most committed stock, then most usable, then bin code (a second
     `SourceBinPolicy`, `committed-first-v1`).
   - **Quantity:** C plus the ordinary policy top-up (0 for a healthy face), rounded up to the multiple, capped at
     usable plus C of the source bin.
   - **Priority:** `URGENT`. The stock is sold and the face cannot serve it.
   - **Open request:** the one-open-request rule stays. An open `NORMAL` request is raised to `URGENT` with the
     ADR 0019 event. What it does not cover is raised after it completes.
3. The request keeps `committed_quantity`. Projected stock is `available + (quantity - committed)` of the open
   request, because carried eaches arrive already reserved.
4. Amended invariants: `projected + quantity - committed <= max + multiple - 1`, and
   `quantity <= source usable + committed`. On hand at the face may pass `max` by the committed eaches.
5. `ReplenishmentRequested` keeps its shape. The request read model gains an optional `committedQuantity`.

With both flags off, events, responses and stored behaviour are as today.

### Flow

```text
order-management reserves 30            inventory-storage: 10 on the face, 20 in reserve
inventory-storage BinStockLevelChanged  reserve bin: movable_reserved = 20
this context ReplenishmentRequested     URGENT, quantity >= 20, from that bin
wes-work-planning / fulfillment-exec    REPLENISH task, unchanged
inventory-storage relocation            stock and the 20 reserved move together
confirm-pick                            decrements 30 at the face
```

### Hexagonal placement

| Context | Domain | Application | Adapters |
|---|---|---|---|
| inventory-storage | carriable rule; `StockUnit` moves reserved; `MoveAllocation` takes the new bin and merges rows | relocation expires, carries, saves reservations | level query, AsyncAPI, flag |
| this context | committed rule, `committed-first-v1`, request sizing | evaluator loads reserve bins even with an open request | Postgres migration `0005`, consumer decode, DTO, flag |

## Alternatives rejected

- **A released-pick read model here, fed by a new `pick_demand` on `WorkReleased`** (the 2026-12-25 draft). A line
  quantity does not say how much sits off the face, it needs allocation detail switched on across two more contexts,
  it lags completions, and the ledger still could not move the stock.
- **Compute from today's `reserved` totals.** They include transfer allocations and bins a picker was told to visit.
- **Reserve against the face before it is filled.** Breaks `reserved <= on hand`, the core rule of inventory-storage
  reservations. The largest change of all.
- **Revoke and re-reserve after the move.** Releases the stock to other demand in between and changes the reservation
  id that other contexts hold.
- **Move usable stock only and accept the drift.** The ledger is then wrong by design.
- **This context asks inventory-storage to re-allocate (REST).** A synchronous sibling call, and this context never
  writes the ledger.

## Consequences

- A line wholly reserved in one reserve unit is not carried, even with an empty face. In `allocation` mode its picker
  is sent to that bin, so this is correct. In `slotplan` mode the picker gets no bin at all; that gap exists today and
  is not closed here. Carrying such lines needs a `ReservationReallocated` event that wes-work-planning and the floor
  act on, as a later decision.
- The "two or more allocations" rule couples inventory-storage to how wes-work-planning binds picks. Binding a split
  line to a bin (phase 2 of wes-work-planning ADR 0048) must not ship without that event.
- Reservations expire after 30 minutes (`reserve_stock.go` `DefaultReservationTimeout`; `server.go` sets no other
  value). A pick and its replenishment that take longer find the reservation dead: nothing is carried and
  confirm-pick skips it. This is true of any late pick today and limits the value of this feature.
- A confirm-pick that read a reservation before a carry committed can fail with `ErrInsufficientReserved`. The
  task-completion consumer retries it (`task_completed_consumer.go` treats only a malformed completion as poison), so
  the retry should read the new allocations. The implementation must prove this and test carry against confirm,
  revoke and expiry.
- The copied committed figure can be stale (an expiry not yet resolved). The relocation resolves it first, so the
  worst case is some extra usable stock moved to the face.
- Stock picked between planning and the move leaves the source short, and the completion is dead-lettered, as today.
- This context does not know bin capacity. A face filled past `max` can be refused as full (`ErrBinFull`, dead
  letter) after the physical move.
- inventory-storage pull request 421 (lot and expiry survive relocation) changes the same code; the carry is built on
  top of it if it merges first.
- Rollout order is free: `movable_reserved` is optional and absent means zero. Consumers that pin the
  inventory-storage AsyncAPI need a pin refresh.

## Delivery, once accepted

1. inventory-storage: its ADR, then the carry and `movable_reserved`, with model and concurrency tests.
2. This context: the detector, the request fields, BDD with a flag-off "unchanged" scenario.
3. e2e-tests: 30 reserved, 10 on the face; the request outranks a routine one, the move carries 20, confirm-pick
   leaves the ledger right in both bins.

The `blockedPicks` and `earliestCutoff` fields of the plan are dropped. Ordering by cutoff belongs to
wes-work-planning, which already stores SKU and site on its work units; it can do that later without new input.

## Open decisions

Each has the proposed answer. A "no" changes the design above.

1. Do reservations move with replenished stock (inventory-storage re-points allocations)? **Proposed: yes.**
2. Is the first version limited to split reservations (two or more allocations)? **Proposed: yes.**
3. Is committed stock enough to trigger, without waiting for wes-work-planning to release the work?
   **Proposed: yes.**
4. Is a work-driven request always `URGENT`? **Proposed: yes.**
5. May the face's on hand pass the policy maximum by the committed eaches? **Proposed: yes.**
6. Does a face without a policy still get no request? **Proposed: yes.**
7. May cutoff ordering and the blocked-picks count wait for a later decision? **Proposed: yes.**
8. Must the reservation lifetime be decided (a separate inventory-storage ADR) before the flags go on in production?
   **Proposed: yes.**
