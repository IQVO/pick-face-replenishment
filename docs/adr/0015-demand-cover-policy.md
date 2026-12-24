# ADR 0015: the DEMAND_COVER policy kind — days of cover from order-management's site/SKU demand

## Status

Accepted (2026-11-28). Fulfils the plan ADR 0001 and ADR 0002 both record for a
demand-cover policy ("a planned policy version behind the same port", "a second
policy kind with its own ADR"); neither is superseded — the MIN_MAX rule keeps
its shape and its behaviour.

## Context

ADR 0001 shipped one policy kind: the explicit MIN_MAX bounds rule an operator
types per (site, SKU). ADR 0002 pinned that the demand-cover version would be a
second policy kind behind the SAME value-object shape, with its own ADR. The
reason a demand-driven rule is wanted at all: a min/max bound is blind to how
fast a pick face actually drains. A face holding 40 units under a min of 10 is
"healthy" for three weeks and starved for three days when a promotion lands; an
operator has to re-type bounds per SKU per season. Days of cover — how long the
face's usable stock lasts at the site's recent demand rate for that SKU — sizes
the face from the demand side instead.

The demand signal already exists: order-management publishes
`com.warehouse.wes.order-management.siteskudemand.SiteSkuDemandChanged` on
`warehouse.order-management.events` (its ADR 0035, amended by its ADR 0044), a
PII-free projection of one source order line's demand at a site: `{site_id,
sku, demanded_units, due_at, state (ACTIVE|REMOVED), assignment_version}`,
keyed `<source_order_id>/line/<line_no>` so one line's demand stream is totally
ordered on its own partition. network-inventory-planning already consumes the
same type the same conformist way; this context copies that discipline.

The alternatives considered, seriously:

- **Keep only MIN_MAX and let a planner re-type bounds seasonally.** Rejected:
  the whole point of the gap; bounds do not track demand velocity.
- **Compute cover against order-management's data live (REST/MCP lookups).**
  Rejected: ADR 0003's rule is local copies only, no live sibling lookups.
- **A third aggregate for demand.** Rejected: demand is not a decision of this
  context; it is a read model like bin levels (ADR 0002 "levels are not
  aggregate state"). A second policy KIND on the existing value object is the
  port-preserving answer ADR 0002 already reserved.

## Decision

### 1. The policy kind

`ReplenishmentPolicy` (package `internal/domain/policy`) gains a `Kind`
(`MIN_MAX` — also the default of an empty/legacy value — or `DEMAND_COVER`)
and, for DEMAND_COVER, the parameters `TargetDaysOfCover` (default 3) and
`DemandWindowDays` (default 7), each at least one day. The SAME value shape
carries both kinds: a DEMAND_COVER policy stores the MIN_MAX parameters at
their sentinels (`MinQty 0`, `MaxQty 1`, `Multiple 1`, source `DECLARED`, never
stale, never PACK_DERIVED) and the domain rejects a DEMAND_COVER declaration
that types a bound or a multiple (`ErrCoverHasBounds`), a parameter below one
day (`ErrInvalidCoverParams`) or an unknown kind (`ErrInvalidKind`). A
redeclaration replaces the rule wholesale: `WithCover` on any policy returns a
DEMAND_COVER value at `Version + 1`, exactly as `WithBounds` returns a MIN_MAX
one. The one-policy-per-(site, SKU) rule and the `If-Match` version guard are
unchanged, whatever the kinds involved.

The declaration surface is additive only: `PUT /policies/{siteId}/{sku}` gains
optional `kind`, `targetDaysOfCover` and `demandWindowDays` (omitempty; a
MIN_MAX body stays byte-identical to before), `GET`/list and the read-only MCP
tools and resources return them, and the analytics-only
`ReplenishmentPolicyDeclared` fact carries `kind`, `target_days_of_cover` and
`demand_window_days` (all `omitempty`, absent on a MIN_MAX declaration — the
CloudEvents type, subject and dataschema v1 are unchanged, a MIN_MAX payload
stays byte-identical).

### 2. The demand read model (a conformist local copy)

`internal/application/repository` gains the demand vocabulary (like `BinLevel`)
and a `ports.DemandView` port with two effects, both joining the caller's
`UnitOfWork`:

- `ApplyChange` upserts one line row
  (`site_sku_demand_lines`, keyed `(site_code, sku, source_order_id, line_no)`:
  demanded units, state, due_at, assignment version, the CloudEvents id and
  time of the fact last applied) and appends one history row
  (`site_sku_demand_history`, keyed `(site_code, sku, event_id)`: timestamp,
  `delta_units` — `+demanded_units` for ACTIVE, `-demanded_units` for REMOVED).
- `NetUnits` returns the net units of demand added over the trailing
  `demandWindowDays` window ending at the caller's instant
  (`SUM(delta_units) WHERE ts > at - window AND ts <= at`), clamped at 0.

**Rate derivation (the rule the request quantity is sized by).** The demand
rate of a (site, SKU) is the rational `net units in the trailing window /
window days`, in units/day. ACTIVE demand adds to it, a REMOVED subtracts from
it, and demand older than the window stops counting (it is history, not
velocity). A net of zero or less means no demand: the rate is 0 and a
DEMAND_COVER face raises nothing.

Migration `0004_site_sku_demand` adds the two tables and the `policies` kind
columns (`kind` default `MIN_MAX`, nullable `target_days_of_cover`,
`demand_window_days`); the migration lifecycle tests (up/down/up, walk-down)
are extended in the same change.

### 3. The consumer

A fifth consumer (the discipline is the one the other four share,
network-inventory-planning's consumer of the same type is the reference):
group `DEMAND_CONSUMER_GROUP` (mandatory at boot like its four siblings), mode
env `DEMAND_MODE`, on `warehouse.order-management.events`, reading ONLY
`com.warehouse.wes.order-management.siteskudemand.SiteSkuDemandChanged` — every
other type on that topic (OrderAllocated, OrderPartiallyAllocated,
OrderRepromised, anything future) is silently ignored. Each message is claimed
in `processed_events` and applied in ONE unit of work (dedupe on the
CloudEvents id); per-line ordering comes from the producer's line-scoped key
(one partition, the fetch-commit loop), so a line's rows are applied in
emission order. The payload is decoded independently (never imported from
order-management) and an un-appliable payload (blank site/SKU, a non-positive
line number, ACTIVE with non-positive units, an unknown state) is a poison
message: dead-lettered at once, like the bin-level guard. The consumer's
problem types map onto the existing `invalid-*` REST slugs; no new problem
type exists, so no new replay-class entry — every problem type keeps exactly
one class (ADR 0014's mechanism).

### 4. Detection

The pure detector (package `detection`) keeps its shape: `Input` gains
`DemandUnits` — the net units over the DEMAND_COVER policy's own window ending
at the evaluation instant — and the rules, all integer arithmetic (no floats:
every comparison cross-multiplies, so it is exact and deterministic):

- rate = `DemandUnits / DemandWindowDays` units/day; `DemandUnits <= 0` means
  no demand: verdict `Healthy`, no request.
- cover shortfall when `Projected * windowDays < targetDays * DemandUnits`
  (cover days below target), where `Projected` is the same usable definition
  MIN_MAX uses (`on_hand - reserved`, plus the open request's quantity).
- quantity = `ceil((targetDays * DemandUnits - Projected * windowDays) /
  windowDays)` — the units needed to reach target cover — at least 1 by
  construction, capped at the chosen source bin's usable stock (partial fill
  allowed, like MIN_MAX). NO multiple rounding: a cover request is eaches.
- the request's recorded policy bounds are the cover equivalents: policy min 0,
  policy max = `ceil(targetDays * DemandUnits / windowDays)` (the target-cover
  units), so invariant 2 of ADR 0002 (`projected + quantity <= policy max`)
  holds with equality by construction.
- priority by shortfall depth: `URGENT` when the face covers at most half the
  target (`2 * Projected * windowDays <= targetDays * DemandUnits`), else
  `NORMAL`. Zero stock is URGENT, as with MIN_MAX.

Divergence from MIN_MAX, deliberately: the verdict `Healthy` covers both "above
target cover" and "no demand at all" (nothing to replenish either way), and a
DEMAND_COVER request is NOT rounded to a multiple (the sentinel multiple 1
makes `RoundDown` the identity if it ever runs).

Detection fires on both feeds, unchanged in mechanism: the demand consumer
evaluates the SKU's pick face after applying a demand fact (as
`ApplyBinLevel` does for bin levels), and the bin-level consumer re-evaluates a
DEMAND_COVER face on every level change — cover moves when either the numerator
(stock) or the denominator (rate) moves. The one-open-request-per-face rule,
the transactional outbox and the sweep semantics (ADR 0005) are untouched.

## Consequences

- A pick face can be sized by demand velocity with one declaration; the
  operator's knobs are two small integers instead of three SKU-specific ones.
- The rate is only as good as the feed: `order-site-v1` demand appears when a
  caller assigns a fulfillment site, `static-site-v1` only while
  `DEMAND_PROJECTION_SITE_ID` is set on order-management — a site with no feed
  reads rate 0 and a DEMAND_COVER face there never raises. Declaring MIN_MAX
  for such SKUs stays the right answer.
- The window is a policy parameter, so sites can run a 3-day window in peak and
  a 14-day one in slack season on the same SKU, per (site, SKU).
- Two tables and one more consumer group to operate; the dead-letter and
  replay rules of ADRs 0006/0014 apply unchanged.
- The demand copy is write-only state today except for detection; a future
  report over `site_sku_demand_lines` (due-date buckets) is the natural next
  read side, deliberately not built here.
- Follow-ups not built here: aisle-aware source choice (still ADR 0001's
  plan), a due-date-weighted rate (demand due sooner weighing more), and
  splitting the rate window from the cover target at the REST level if
  operators ask for it.
