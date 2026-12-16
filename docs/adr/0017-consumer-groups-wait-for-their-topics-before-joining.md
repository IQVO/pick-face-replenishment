# ADR 0017: Consumer groups wait for their topics before joining

## Status

Accepted (2026-12-15). Additive: no contract, schema, environment variable or
readiness change. Applies the fleet fix first made in inbound-receiving (its
ADR 0028) to every consumer-group reader of this repository. It corrects a
claim of [ADR 0006](/docs/adr/0006-postgres-and-kafka-are-the-only-runtime)
(kafka-go retries the group join of a missing topic); that ADR's body is
immutable and its index row carries the status note. It leaves ADR 0006's
decision that readiness checks the broker, not the topics, exactly as it is.

## Context

Both consumer kinds build their reader at construction (`kafkago.NewReader`):

| Site | Binary | Topic | Group |
| --- | --- | --- | --- |
| `newConsumer` (`Consumer`), shared by `NewInventoryConsumer`, `NewSlottingConsumer`, `NewLayoutConsumer`, `NewProductMasterConsumer` and `NewDemandConsumer` | `cmd/api` (five consumers) | one sibling topic each | one `*_CONSUMER_GROUP` per consumer |
| `NewAnalyticsConsumer` (`AnalyticsConsumer`, ADR 0008) | `cmd/pfr-projector` | `warehouse.pick-face-replenishment.analytics` | `PFR_PROJECTOR_GROUP` |

A consumed topic does not exist on a fresh cluster until its producer has
written once (the broker auto-creates topics on first write; this service never
creates one), and the projector's own analytics topic does not exist until
`cmd/api`'s relay has written. On kafka-go v0.4.51 a group that joins before its
topic exists is unrecoverable without a restart:

- `kafkago.NewReader` starts the consumer group join at **construction**, not at
  the first fetch.
- kafka-go's group leader tolerates a missing topic and returns a generation
  with **empty assignments**. The join *succeeds*, so the `ErrorLogger` that
  ADR 0006 installed to make the join retries visible never fires: there is no
  retry, and no `kafka reader error; retrying` line, in this path.
- `WatchPartitionChanges` is off (the default, and this repository's readers),
  so nothing triggers the rebalance when the topic later appears: the heartbeat
  keeps the empty generation alive and the reader stays silent.

ADR 0006 recorded the opposite ("once the producer has written, the topic
exists and the same process consumes from the first offset with no restart").
That holds only when the topic exists before the join, or on a broker that
auto-creates it from the consumer's own metadata round trips.

Red-first evidence (`internal/adapters/inbound/kafka/topic_wait_integration_test.go`,
testcontainers Kafka `confluentinc/confluent-local:7.6.1` with
`auto.create.topics.enable=false`, group coordinator bootstrapped first; each
test starts the real consumer before its topic exists, creates the topic 3 s
later and publishes one valid CloudEvent). On unmodified `develop` both fail
after the 90 s helper timeout:

- `TestDemandConsumerPicksUpTopicCreatedAfterStart` (stands in for the five
  `newConsumer` consumers): `timed out waiting for the consumer picked the topic up after it appeared`
- `TestAnalyticsConsumerPicksUpTopicCreatedAfterStart`: `timed out waiting for the projector picked the topic up after it appeared`

With the wait both pass.

Two near-misses hide the defect on other setups, and the tests are built around
them: on a broker with `auto.create.topics.enable=true` the consumer's own
metadata round trips create the topic, so the missing-topic window never exists
(the shared `kafkatest` broker auto-creates, so these tests start their own);
and on a fresh cluster the FIRST group join fails for several seconds with
`[15] Group Coordinator Not Available` while the internal offsets topic
bootstraps, so a topic appearing inside that window beats the first successful
join. The tests bootstrap the coordinator with a throwaway group first.

## Decision

1. `Consumer.Run` and `AnalyticsConsumer.Run` wait (`topicWait`) until the topic
   they read exists with a leader, polling the broker metadata, and only then
   build their reader (`lazyReader`, which keeps the `ErrorLogger` of ADR 0006):
   the join starts inside `kafkago.NewReader`, so the reader must not exist
   before the wait ends. The constructors no longer build the reader; `Run`
   does, exactly once, and `Close` before `Run` releases only the dead-letter
   writer. A `Reader` injected on the struct (unit-test fakes) is used as-is.
2. Each consumer reads exactly one topic, so each waits for that one topic. The
   wait takes a topic list, so a consumer that reads several topics waits for
   **all** of them before its reader is built; none exists in this repository
   today.
3. Wait semantics: capped exponential backoff (250 ms doubling to 5 s), **no
   upper bound**, one INFO log per ~10 s naming the missing topics (`consumed
   topics do not exist yet; the consumer group has not joined`), and a
   cancelled context returns the context error (`cmd/api` and
   `cmd/pfr-projector` already treat `context.Canceled` as a clean stop). A
   probe error (broker down at boot) is retried exactly like a missing topic.
4. The probe never creates a topic. Each poll uses a FRESH `kafkago.Transport`
   (a shared transport serves metadata from its cached layout and would keep
   answering "does not exist" after the topic appeared); the transport's own
   discovery request asks for all topics and never names, or auto-creates, a
   missing one.
5. Topics stay OUT of `/readyz` (ADR 0006). The wait sits in the consumer start
   path only.

## Consequences

- A fresh cluster converges without a pod restart: the sibling's first write
  creates the topic, the wait ends, the group joins, the local copies fill.
- `kafka reader error; retrying` now means the broker or the group coordinator
  is failing, not that a topic is missing; a missing topic is the INFO line of
  decision 3.
- A Kafka outage at boot no longer fails the consumer with a dial error: the
  wait retries (logging at most every ~10 s). A broker going away AFTER a
  successful join is unchanged.
- Group-less readers are not sites and are untouched: the partition reader of
  `internal/testing/kafkatest` (`ReadN`/`ReadFrom`, no `GroupID`). The
  dead-letter writers keep `AllowAutoTopicCreation`.
- The wait is a local copy (no shared module across repositories), as in the
  other fleet repositories that adopt it.

## Out of scope

- A `/readyz` change (rejected in ADR 0006).
- kafka-go's `WatchPartitionChanges` as the alternative: a broader behavioural
  change than waiting once at startup, not verified against this defect.
- Topic creation by the service.
