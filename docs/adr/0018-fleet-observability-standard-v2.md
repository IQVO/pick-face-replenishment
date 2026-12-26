---
id: 0018-fleet-observability-standard-v2
title: "ADR 0018: Fleet observability standard v2"
sidebar_label: "0018 Observability standard v2"
---

# ADR 0018: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends [ADR 0013](0013-adopt-the-fleet-observability-standard.md). Observability only: no API,
event, schema, migration or auth change.

## Context

ADR 0013 left gaps: no span on consumed or published Kafka messages, on Postgres queries or on MCP tool calls; MCP and
A2A wrote no request log; `/readyz` was traced and measured; decode errors quoted whole event payloads into logs and
the `x-dlq-error` header.

## Decision

1. One HTTP chain, `internal/adapters/httpobs`, for REST, reports, MCP and A2A. `/healthz` and `/readyz` produce no
   span, metric or log.
2. Every pgx pool is opened by `outbound/pgtrace` (otelpgx spans and pool statistics). No bound values; a span keeps
   the SQLSTATE and never the Postgres or driver error text.
3. A consumer span per consumed message, child of the producer context in its headers. A producer span per relayed or
   dead-lettered message. The `traceparent` header is replaced only where a trace context already existed.
4. One span per MCP tool call, MCP resource read and A2A skill run. Client-chosen names report as `unknown`; no
   argument or error text is recorded.
5. Decode failures name the field and type only. Logs and spans carry a fixed reason for validation, envelope and
   Postgres errors; `x-dlq-error` keeps the validation cause.
6. A fitness test fails on a JSON log handler without trace ids and on a pgx pool opened outside `pgtrace`.

## Consequences

- Traces cross the broker, so a consumer's outbox rows now store a trace context.
- Diagnosing a rejected event needs the dead-letter headers or payload, not the log line.
- The `replenishment_mfe` frontend is static nginx: no browser RUM.
