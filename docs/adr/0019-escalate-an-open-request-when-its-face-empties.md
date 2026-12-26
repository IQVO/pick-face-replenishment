---
id: 0019-escalate-an-open-request-when-its-face-empties
title: "ADR 0019: Escalate an open request when its pick face empties"
sidebar_label: "0019 Empty-face escalation"
---

# ADR 0019: Escalate an open request when its pick face empties

## Status

Accepted (2026-12-26). Extends [ADR 0002](0002-aggregates-and-detection-policy.md) and
[ADR 0004](0004-cloudevents-envelope-and-type-catalogue.md). This is part (a) of work-driven and urgent replenishment;
the work-driven part is not decided here.

## Context

A request is `URGENT` only when the face was empty when it was planned. At most one request is open per face, so a
face that empties after a `NORMAL` request was planned changed nothing: the open request won, and the floor kept
treating the move as routine.

## Decision

1. `REPLENISHMENT_ESCALATION=off|on`, default `off`; another value is a boot error. Off, events and responses are as
   before.
2. On, a detection (bin level, slot plan, demand, sweep) that finds an open `NORMAL` request and
   `on_hand - reserved <= 0` raises it to `URGENT`: version + 1, saved with the version guard, and
   `ReplenishmentPriorityRaised {request_id, site_id, sku, priority}` in the same unit of work. It happens at most once
   per request.
3. A `DEMAND_COVER` face with no demand is not escalated: nothing is waiting. A face without a policy gets nothing.
4. The event goes to `warehouse.pick-face-replenishment.events` only, keyed by request id. It has no analytics twin:
   the funnel does not count priority.
5. The sweep summary counts an escalated face as already open.

## Consequences

- A new event type, additive. Consumers ignore unknown types; wes-work-planning needs its own change to act on it,
  until then the flag changes only the request's priority and version here.
- Turning the flag on escalates a face that is already empty at its next detection, not at boot.
- A `REPLENISH` task already on the floor keeps its cutoff.
- A manual `POST /replenishments` for a face with an open request still answers 409 and does not escalate.
- The reports funnel keeps the priority the request was raised with.
