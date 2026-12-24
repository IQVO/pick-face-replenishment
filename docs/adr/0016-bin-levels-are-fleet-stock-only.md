# ADR 0016: the bin level copy holds fleet-owned stock only

## Status

Accepted (2026-12-12). Narrows ADR 0003's bin stock copy (which levels it keeps) and records that an
inventory-storage level resync needs no change here. Supersedes nothing.

## Context

`bin_stock_levels` (migration 0001, ADR 0003) keeps one ABSOLUTE level per (site, bin, SKU), guarded by the
`version` of the last `BinStockLevelChanged` applied: a message whose version is not greater than the stored one is
stale and changes nothing.

inventory-storage segregates stock by owner (its ADR 0045). Two owners' units of one SKU in one bin are two ledger
rows, and `BinStockLevelChanged` gained an optional `owner_ref`: when present, the level is that owner's share of
the (bin, SKU) and its `version` counts per (bin, SKU, owner); when absent, the level is fleet-owned stock and the
event is byte-identical to before. The producer's spec says a consumer that ignores `owner_ref` sees interleaved
levels. This consumer ignored it. A seller's level therefore overwrote the fleet level of the same (bin, SKU), and
because the two version series are independent, a seller version higher than the fleet's made every later fleet
level stale until the fleet counter caught up.

How detection uses the copy decides the fix:

1. The pick face is assessed from the forward bin's level (`Available = on_hand - reserved`), and the source is the
   fullest reserve bin of the SKU (`fullest-reserve-bin-v1`), with the request's quantity capped at that bin's usable
   stock.
2. `ReplenishmentRequested` carries no owner. wes-work-planning plans the `REPLENISH` work from it and
   inventory-storage applies the relocation; inventory-storage's ADR 0045 rule is that an absent owner on a request
   means fleet-owned stock only, never "any owner". The stock a request can move is fleet stock.
3. A forward pick face is fleet stock in this design: an owner-aware face (a min/max per seller, a request per
   owner) does not exist in the policy, the detector or the published contract.

Separately, inventory-storage is adding an operator level resync: it re-emits the ordinary `BinStockLevelChanged`
for every (bin, SKU, owner) with located stock, with a new reason `RESYNC` and the next version of each pair. This
service decodes no `reason` (levels are absolute), and the spec says consumers ignore reasons they do not know.

## Decision

1. **Only fleet-owned levels enter the copy.** A `BinStockLevelChanged` with a non-empty `owner_ref` is claimed
   (its CloudEvents id is recorded as processed) and ignored: outcome `ignored`, no read model write, no evaluation.
   An absent or empty `owner_ref` is fleet stock and is applied exactly as before.
2. **No schema change.** The table keeps its (site, bin, SKU) key: with decision 1 every stored version belongs to the
   fleet series, which is the series the producer's per-(bin, SKU, owner) counter defines for an empty owner.
3. **A resync needs no code here.** A `RESYNC` level is an absolute fleet level like any other. It fills a bin this
   service has never seen (a reserve bin's level arriving can turn a `NO_SOURCE` face into a request) and a lower
   version of the pair is stale. A consumer contract test pins both on an adapted clone of the pinned example; the
   clone is decoder-level until the pinned spec lists `RESYNC`.

## Rejected alternative

**Key the copy on owner.** Add `owner_ref` to the primary key and store every owner's level. It keeps data that no
reader uses: the detector would have to filter to the fleet owner anyway (point 2 of the context), so the only
effect is a migration and a wider key on every query. It becomes the right shape when an owner-aware pick face is
designed, which is a new policy decision and a new field on `ReplenishmentRequested`; that ADR can add the column
then.

## Consequences

- A seller's level can no longer hide fleet stock nor block a later fleet level.
- Seller stock in a reserve bin is never offered as a source, which matches what a request can move.
- Rows written from a seller's level before this change keep that level and its version: nothing in the row says
  which owner wrote it. A site that had seller stock at that time is corrected by the next fleet level whose version is
  higher, or by deleting the affected rows and letting the producer's resync refill them once it is released.
- The `ignored` outcome is visible per message in the consumer's structured log.
