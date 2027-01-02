---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
---

# Architecture decision records

The decisions of `pick-face-replenishment`, in the order they were taken. The
ADR bodies are immutable; a changed decision gets a new ADR that supersedes
the old one. The *Status* column is copied from each ADR's own `## Status`
section.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](/docs/adr/0001-pick-face-replenishment-bounded-context) | pick-face-replenishment as the owner of forward pick-face replenishment | Accepted (2026-10-17) |
| [0002](/docs/adr/0002-aggregates-and-detection-policy) | the ReplenishmentPolicy and ReplenishmentRequest aggregates, their invariants, and the detection policy ports | Accepted (2026-10-17) |
| [0003](/docs/adr/0003-local-copies-and-consumed-contracts) | event-fed local copies and the consumed contracts | Accepted (2026-10-17) |
| [0004](/docs/adr/0004-cloudevents-envelope-and-type-catalogue) | CloudEvents envelope and type catalogue | Accepted (2026-10-17) |
| [0005](/docs/adr/0005-evaluation-semantics-and-persistence) | evaluation semantics and persistence | Accepted (2026-10-17) |
| [0006](/docs/adr/0006-postgres-and-kafka-are-the-only-runtime) | Postgres and Kafka are the only runtime | Accepted (2026-10-17). Its claim that kafka-go retries the group join of a missing consumed topic (and that the process then consumes with no restart) is superseded by [ADR 0017](/docs/adr/0017-consumer-groups-wait-for-their-topics-before-joining): the join succeeds with an empty assignment and is never rebalanced, so the consumers now wait for the topic before joining |
| [0007](/docs/adr/0007-mcp-server-adoption) | MCP server adoption (read-only, unauthenticated, additive) | Accepted (2026-10-18) |
| [0008](/docs/adr/0008-analytics-read-side) | Analytics read side: an analytics stream, a projector and a replenishment funnel report over a separate analytical database | Accepted (2026-10-18) |
| [0009](/docs/adr/0009-pack-derived-replenishment-multiple) | Pack-derived replenishment multiple | Accepted (2026-11-14) |
| [0010](/docs/adr/0010-a2a-inbound-adapter) | A2A inbound adapter (read-only, unauthenticated, additive) | Accepted (2026-10-29) |
| [0011](/docs/adr/0011-adopt-the-fleet-rest-api-guideline) | Adopt the fleet REST API guideline (noun routes, idempotent POST/PATCH with `Idempotency-Replayed`, 409 on key reuse, keyset paging) | Accepted (2026-10-31) |
| [0012](/docs/adr/0012-agent-authority-levels-and-complete-mcp-surface) | Agent authority levels (every MCP tool L1, every A2A skill `authority:L1`) and the complete MCP surface (stateless handler, one policy resource, one operator-SOP prompt) | Accepted (2026-11-02) |
| [0013](/docs/adr/0013-adopt-the-fleet-observability-standard) | Adopt the fleet observability standard (OTLP `telemetry.Setup` in every binary, otelchi request metrics, trace-correlated logs, one Tier 2 counter, chart `otel.*`) | Accepted (2026-11-14) |
| [0014](/docs/adr/0014-every-problem-type-has-a-replay-class) | Every problem type has a replay class; a retryable refusal is not stored (FINAL stored and replayed, RETRYABLE released, OUTCOME impossible: a refusal rolls the whole unit of work back) | Accepted (2026-11-20). Supersedes one sentence of ADR 0011 item 2 and the "(2xx and 4xx only)" of ADR 0005's `idempotency_keys` row. |
| [0015](/docs/adr/0015-demand-cover-policy) | the DEMAND_COVER policy kind: days of cover from order-management's SiteSkuDemandChanged, a demand read model and rate, a fifth consumer, shortfall-sized requests | Accepted (2026-11-28). Fulfils the planned policy version of ADR 0001/0002; supersedes nothing. |
| [0016](/docs/adr/0016-bin-levels-are-fleet-stock-only) | The bin level copy holds fleet-owned stock only: a `BinStockLevelChanged` with an `owner_ref` is ignored, no schema change, and an inventory-storage `RESYNC` level is applied like any other | Accepted (2026-12-12). Narrows ADR 0003's bin stock copy; supersedes nothing. |
| [0017](/docs/adr/0017-consumer-groups-wait-for-their-topics-before-joining) | Consumer groups wait for their topics before joining (`topicWait` + `lazyReader`; no group join before the topic exists; corrects ADR 0006's "kafka-go keeps retrying") | Accepted (2026-12-15) |
| [0018](/docs/adr/0018-fleet-observability-standard-v2) | Fleet observability standard v2 (Kafka, Postgres, MCP and A2A spans, one HTTP chain, value-free error reasons) | Accepted (2026-12-25). Extends ADR 0013. |
| [0019](/docs/adr/0019-escalate-an-open-request-when-its-face-empties) | With `REPLENISHMENT_ESCALATION=on`, an open NORMAL request becomes URGENT when its pick face empties and `ReplenishmentPriorityRaised` is published | Accepted (2026-12-26). Extends ADR 0002 and ADR 0004. |
| [0020](/docs/adr/0020-reservations-follow-a-replenishment) | Work-driven replenishment: inventory-storage carries reserved stock with a replenishment and states it as `movable_reserved`; this context sizes an URGENT request from it | Accepted (2027-01-02), not built. Extends ADR 0002, ADR 0003 and ADR 0019. |
