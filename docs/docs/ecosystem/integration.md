---
id: integration
title: Integration
sidebar_label: Integration
sidebar_position: 1
---

# Integration

Every upstream and downstream of `pick-face-replenishment`: protocol, contract and failure behaviour. Producer status was
checked against each sibling's `origin/develop` (`apis/asyncapi.yaml`, `apis/openapi.yaml`, code) on 2026-10-20; deployment state from `warehouse-infra` `origin/develop` the same day (the rows on this service's own `warehouse-infra` entries were re-checked on 2026-11-13).

**Fleet rules that shape this page.** The service makes **no outbound HTTP or MCP call** to any context: the module
imports `net/http` only for its own server, and cross-context data is event-fed local copies (ADR 0003). REST is
unauthenticated, and its MCP server (`cmd/mcp`, ADR 0007) is read-only. Kafka is the single broker of the platform; every message is a CloudEvents
1.0 structured-mode event.

## Upstream and downstream edges

| Edge | Protocol | Contract | Status today |
| --- | --- | --- | --- |
| inventory-storage to this service | Kafka `warehouse.inventory.events` | `com.warehouse.wms.inventory-storage.stock.BinStockLevelChanged` | **built and published** (inventory-storage ADR 0040; producer change P1 of ADR 0003): absolute `on_hand` and `reserved` per `<bin>:<sku>` with a strictly increasing `version`, raised in the ledger's own transaction. The field names are the ones this service decodes. Only fleet-owned levels are kept: a level with an `owner_ref` (seller stock, inventory-storage ADR 0045, its own version series) is ignored (ADR 0016). A bin learns its level at its next change, or when an operator runs inventory-storage's level resync, which re-emits this event with reason `RESYNC` for every pair with located stock; that resync is being added to inventory-storage and is not released yet. |
| inventory-storage to this service | Kafka `warehouse.inventory.events` | `com.warehouse.wms.inventory-storage.stock.StockRelocated` | **built and published**; its `reason` enum is `SLOTTING`, `CONSOLIDATION`, `MANUAL` and `REPLENISHMENT` (inventory-storage ADR 0041; producer change P4). `REPLENISHMENT`, the only reason that completes a request, is set only by a completed `REPLENISH` task, with `source_ref` = the task's `request_ref`; the same transaction also raises two `BinStockLevelChanged` events with reason `REPLENISHMENT` (source bin, then destination bin). |
| slotting-optimization to this service | Kafka `warehouse.slotting-optimization.events` | `com.warehouse.wms.slotting-optimization.slotplan.SlotPlanApproved` | **built and published**: `plan_id`, `site_id`, `approved_at`, the full `assignments[{sku, slot}]` map |
| facility-layout to this service | Kafka `warehouse.facility.events` | `...facility-layout.zone.ZoneRegistered`, `...locationslot.LocationSlotRegistered`, `...locationslot.LocationSlotDecommissioned` | **built and published** (`role` is absent on events from before it existed and means Storage) |
| product-master to this service | Kafka `warehouse.product-master.events` | `ProductPackLevelDeclared`, `ProductPackLevelRetired` | **built and published** (ADR 0009 here): `internal/adapters/inbound/kafka/productmaster_consumer.go` feeds the local `pack_levels` copy from which a `PACK_DERIVED` policy takes its multiple. The consumer decodes the snake_case keys product-master's encoder writes (`units_per_pack`, `effective_from`, `effective_to`). |
| this service to wes-work-planning | Kafka `warehouse.pick-face-replenishment.events` | `ReplenishmentRequested` | **built and enabled in `warehouse-infra`** (P3b of ADR 0001; wes-work-planning ADR 0042): `internal/adapters/inbound/kafka/replenishment_consumer.go` plans one `REPLENISH` work unit per request id from `ReplenishmentRequested`. `ReplenishmentCancelled` withdraws the unit only while it is `Pending`; `ReplenishmentCompleted` is ignored. The consumer starts only with `REPLENISHMENT_MODE=kafka` and `REPLENISHMENT_CONSUMER_GROUP` (the default `permissive` consumes nothing); `warehouse-infra`'s `helm-values/wes-work-planning.yaml` sets `REPLENISHMENT_MODE=kafka` and the group `wes-work-planning-replenishment`. |
| process-path-management to wes-work-planning | Kafka `warehouse.process-path-management.events` (catalogue replay) | `ProcessPathCreated` for the `REPLENISH` path | **declared, seeding is an operator step** (process-path-management ADR 0036): `catalogue/paths.json` has `REPLENISH` with `matchPrefix` `replenish`, capability `replenish` and intake `REPLENISHMENT`, applied by `scripts/seed_catalogue.py`. Until it is seeded in a cluster, wes-work-planning dead-letters the requests (its ADR 0042). |
| wes-work-planning to fulfillment-execution | Kafka `warehouse.work-planning.events` | `WorkReleased` with a `replenishment` object | **built and published** (P3): wes-work-planning releases `WorkReleased` with the additive `replenishment` object (its ADR 0042), and fulfillment-execution creates a `REPLENISH` task from `WorkReleased.data.replenishment` (its ADR 0050) and announces it on `TaskAvailable`. |
| fulfillment-execution to inventory-storage | Kafka `warehouse.fulfillment.events` | `TaskCompleted` with `request_ref`, then `StockRelocated` with reason `REPLENISHMENT` | **built and published** (P4): fulfillment-execution publishes `TaskCompleted` with `request_ref` (its ADR 0050), inventory-storage applies it as a relocation with reason `REPLENISHMENT` (its ADR 0041). |
| this service to its own analytics read side | Kafka `warehouse.pick-face-replenishment.analytics` | the three request events plus `ReplenishmentPolicyDeclared` | **built** (ADR 0008): `cmd/pfr-projector` is the only consumer (group `ANALYTICS_CONSUMER_GROUP`) and folds the events into a separate analytical database; `cmd/pfr-reports` serves `GET /reports/replenishment-funnel` and `/reports/freshness` from it. No other context consumes this stream. |
| this service to warehouse-ops-agent, warehouse-console, agents | REST (Open Host Service) and read-only MCP (`cmd/mcp`, `list_policies`, `get_policy`, `list_pick_faces`, `list_replenishments`, `get_replenishment`) | `apis/openapi.yaml`, ADR 0007 | no client in any repository checked (warehouse-ops-agent `origin/develop` has no reference to this context); "later phases" in ADR 0001. The REST API is routed in `warehouse-infra` (Kong `/api/pick-face-replenishment`, `helm-values/pick-face-replenishment.yaml`); the MCP server (`mcp.enabled: true`, route `/api/mcp/pick-face-replenishment`) and the analytics pair, `pfr-projector` and `pfr-reports` (`analytics.enabled: true`), are enabled in `warehouse-infra` helm values (`helm-values/pick-face-replenishment.yaml`); cluster state was not checked, and the reports Service has no Kong route. The chart renders the MCP route when `mcp.route.enabled` is set. |
| warehouse-console to this service | Module Federation remote `replenishment_mfe` (`web/`) calling `/api/pick-face-replenishment` only | `apis/openapi.yaml` | **built**: policies (declare/edit with `If-Match`), pick faces board, replenishments (manual request, cancel; `Idempotency-Key` on every POST). The console shell registers the remote and its route `/pick-face-replenishment/*` (`warehouse-console` `src/App.tsx`), and `warehouse-infra`'s `terraform/apps.yaml` entry has `frontend_remote: replenishment_mfe` with `frontend.enabled: true` in `helm-values/pick-face-replenishment.yaml`: the remote is enabled in `warehouse-infra` for the web gateway path `/mfes/pick-face-replenishment/`; cluster state was not checked. |
| this service to any sibling over REST or MCP | none | none | banned by the fleet rule, and absent |

Consequence: the chain is **built end to end on `develop`** and its infra switches are set, with one operator step left. A
request is raised here, planned as one
`REPLENISH` work unit by wes-work-planning, released with a `replenishment` object, run as a `REPLENISH` task by
fulfillment-execution, applied by inventory-storage as a relocation with reason `REPLENISHMENT`, and closed here by that
`StockRelocated`. In `warehouse-infra` (`origin/develop`) this service is registered (database, four consumer groups, Kong
route, and the MCP, analytics and web remote components enabled in its helm values) and wes-work-planning has `REPLENISHMENT_MODE=kafka`; cluster state was not checked, so live is not claimed.
The `REPLENISH` path must still be seeded in process-path-management (post-deploy seed step 1 of the infra README)
before requests can be planned. Until a bin changes, its level is unknown and detection reports `NO_SOURCE`, unless an operator runs
inventory-storage's level resync (reason `RESYNC`, being added there and not released yet), which re-emits every
pair's level as an ordinary `BinStockLevelChanged` that this service applies like any other;
the sweep endpoint and the pick-face view report this state instead of failing.

```mermaid
flowchart LR
    INV["inventory-storage"]
    SLOT["slotting-optimization"]
    LAY["facility-layout"]
    PM["product-master"]
    PFR["pick-face-replenishment"]
    WP["wes-work-planning"]
    PPM["process-path-management"]
    FE["fulfillment-execution"]
    OPS["warehouse-ops-agent / console"]
    INV -->|"StockRelocated (reason REPLENISHMENT)"| PFR
    INV -->|BinStockLevelChanged| PFR
    SLOT -->|SlotPlanApproved| PFR
    LAY -->|"Zone / Location events"| PFR
    PM -->|"ProductPackLevelDeclared / Retired"| PFR
    PFR -->|"ReplenishmentRequested (consumer on in infra)"| WP
    PPM -->|"ProcessPathCreated REPLENISH (seed is an operator step)"| WP
    WP -->|"WorkReleased with replenishment"| FE
    FE -->|"TaskCompleted with request_ref"| INV
    PFR -.->|REST, later phase| OPS
```

Source: `internal/adapters/inbound/kafka/*_consumer.go`, `apis/asyncapi.yaml`, ADR 0001 context map, and each sibling's
`apis/asyncapi.yaml` and ADRs on `origin/develop`. Solid arrows exist as producer and consumer; the dotted arrow lacks a
caller. Solid does not mean live: `warehouse-infra` registers the API and consumers and sets wes-work-planning's `REPLENISHMENT_MODE=kafka`, but cluster state was not checked and the `REPLENISH` path is an operator seed step.

### Status since the ADRs

ADRs are immutable, so their statements keep their date. Read these against `origin/develop` of the siblings:

| ADR statement | Status now |
| --- | --- |
| ADR 0001: `BinStockLevelChanged` producer change P1 is planned | built: inventory-storage ADR 0040 |
| ADR 0001: P4 (`TaskCompleted` of a `REPLENISH` task becomes a relocation with reason `REPLENISHMENT`) is planned, not built | built: fulfillment-execution ADR 0050 publishes `TaskCompleted` with `request_ref`, inventory-storage ADR 0041 applies it |
| ADR 0001: P3 (`WorkReleased` with a `replenishment` object creates a `REPLENISH` task) is planned, not built | built on both sides: wes-work-planning releases the object (its ADR 0042), fulfillment-execution creates the task (its ADR 0050) |
| ADR 0001: P3b (wes-work-planning turns `ReplenishmentRequested` into `REPLENISH` work) is planned, not built | built, enabled in infra: wes-work-planning ADR 0042 (`replenishment_consumer.go`, started with `REPLENISHMENT_MODE=kafka`, set in `warehouse-infra` `helm-values/wes-work-planning.yaml`); the `REPLENISH` path is declared in process-path-management ADR 0036 and still has to be seeded per cluster |
| ADR 0001: "No edge to ... `product-master` in v1" | built: this service consumes `ProductPackLevelDeclared` and `ProductPackLevelRetired` (ADR 0009, `productmaster_consumer.go`) |
| ADR 0009 (was `Status: Proposed`) | implemented on `origin/develop` (PR #26: `pack_level.go`, `productmaster_consumer.go`, migration `0003`); the ADR's Status line was flipped to Accepted on 2026-11-14, see its addendum |
| ADR 0003: `BinStockLevelChanged` is a pending producer change; until P1 ships `bin_stock_levels` stays empty | shipped; a bin is learned at its next change or from inventory-storage's operator level resync (reason `RESYNC`; being added there, not released yet) |
| ADR 0003: until P4 ships no relocation carries `REPLENISHMENT` | shipped (inventory-storage ADR 0041) |
| ADR 0003: slotting-optimization's relocation consumer does not filter on `reason` | it acts only on reason `SLOTTING` and counts other reasons as unmatched (`internal/application/usecases/record_relocation.go`) |

## Consumed contracts in detail

All consumers decode CloudEvents only, dispatch on the full `type`, ignore other types, and run each message in one
database transaction with the `processed_events` claim (see the [Runbook](/docs/operations/runbook#delivery-semantics-of-the-consumers)).

| Type | Fields read | Effect | Failure behaviour |
| --- | --- | --- | --- |
| `BinStockLevelChanged` | `site_code`, `bin`, `sku`, `owner_ref`, `on_hand`, `reserved`, `version` (`reason`, `occurred_at` ignored, so `RESYNC` applies like any reason) | ignore a level with a non-empty `owner_ref` (ADR 0016); otherwise upsert `bin_stock_levels` only when `version` is greater than the stored one, then evaluate the SKU's pick face | blank ids, negative levels or `version` below 1: dead-lettered at once |
| `StockRelocated` | `relocation_id`, `site_code`, `sku`, `from_bin`, `to_bin`, `quantity`, `reason`, `source_ref` | complete the open request named by `source_ref` when reason is `REPLENISHMENT` and site, SKU and both bins match | anything else is ignored; a `REPLENISHMENT` relocation whose `source_ref` has the shape of a request id and whose quantity is below 1 is dead-lettered |
| `SlotPlanApproved` | `plan_id`, `site_id`, `approved_at`, `assignments[{sku, slot}]` (`moves`, `supersedes_plan_id` ignored) | replace the site's forward map, cancel requests whose bin no longer holds their SKU, evaluate new or moved faces | older or equal `approved_at`: `stale`, ignored; blank fields or a SKU assigned twice: dead-lettered |
| `ZoneRegistered` | `zoneId`, `siteCode`, `zoneCode` | upsert `zones` | blank field: dead-lettered |
| `LocationSlotRegistered` | `locationCode`, `zoneId`, `role` | upsert `locations` (a decommissioned location stays decommissioned) | blank field: dead-lettered |
| `LocationSlotDecommissioned` | `locationCode` | mark the location decommissioned, also if never seen | blank code: dead-lettered |
| `ProductPackLevelDeclared` | `sku`, `level`, `gtin`, `units_per_pack`, `effective_from`, `version` (other fields ignored) | save the pack level when it supersedes the stored one; for a `CASE` level, re-derive the SKU's `PACK_DERIVED` policies | invalid fields: dead-lettered; a version not greater than the stored one: `stale`, ignored |
| `ProductPackLevelRetired` | `sku`, `level`, `gtin`, `effective_to`, `version` (`reason` ignored) | retire the stored level of that GTIN; for a `CASE` level, re-derive or flag `stale` the SKU's `PACK_DERIVED` policies | a level never seen, or another GTIN than the stored one: ignored; a version not greater than the stored one: `stale`; blank `gtin` or `version` below 1: dead-lettered |

A location and its zone may arrive in any order; they are joined when read. A bin whose location is unknown counts as a
pick face (permissive until the layout converges), but never as a reserve bin.

Consumer-first note: this service pinned `BinStockLevelChanged` and the `REPLENISHMENT` reason before the producers
shipped them (ADR 0003). Both have shipped, and the fields this service reads match inventory-storage's
`apis/asyncapi.yaml` (`BinStockLevelChangedEvent`, `StockRelocatedEvent`) on `origin/develop`, so no follow-up change
here was needed.

## Published contract

Four types on two topics, listed on the [Event catalogue](/docs/api-reference/events). Failure behaviour of the
publisher: the events are written to `outbox_events` in the business transaction, so a broker outage never fails a REST
call or a consumer message; the relay retries, keeps order and caps a poisoned row after `OUTBOX_MAX_ATTEMPTS`
([Runbook](/docs/operations/runbook#outbox-relay)). A downstream sees at-least-once delivery with a stable CloudEvents
`id`.

`ReplenishmentRequested` is the only event that asks the floor to do something. `ReplenishmentCancelled` tells a
downstream to drop work it has not released: wes-work-planning withdraws its `REPLENISH` unit only while it is `Pending`
(its ADR 0042), and a request already released as floor work runs to completion; this service does not recall it.

## REST surface

`apis/openapi.yaml` (12 operations) is the synchronous contract for planners, the console and agents
([API reference](/docs/api-reference)). It is declared on `http://localhost:8080` and, for the kind cluster, as
`http://localhost:8000/api/pick-face-replenishment` through Kong, a route `warehouse-infra` creates from `helm-values/pick-face-replenishment.yaml` (`gatewayApi`). The reports Service has no route there.
