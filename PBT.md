# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzAnswerNeverPanicsAndAlwaysAnswers` | `internal/adapters/inbound/a2a` | FuzzAnswerNeverPanicsAndAlwaysAnswers: any text in the first message part gets a structured answer (a Data part with the envelope and a Text summary), never a panic. The envelope carries exactly one of data or problem, a problem i |
| `FuzzToolHandlersClassifyEveryArgument` | `internal/adapters/inbound/mcp` | FuzzToolHandlersClassifyEveryArgument: any argument values reach one of two outcomes for each of the five read tools: an answer, or a tool error with a catalogue slug. A malformed argument is never "internal-error" (the in-memory  |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzParseIfMatch` | `internal/adapters/inbound/http` | FuzzParseIfMatch: any header value is either rejected, or is optional quotes around digits that fit an int64 and equal the version returned. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY data payload never panics a consumer and is either applied/skipped (nil) or classified poison; it is never an error that would be retried. |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes at all on a topic never panic a consumer and never make it return a retryable error (a non-CloudEvent is logged and skipped). |
| `FuzzDecodeCursor` | `internal/application/usecases` | FuzzDecodeCursor: any string either is the first page, decodes to a non-empty key, or is ErrInvalidCursor; it never panics and never returns a different error. |
| `FuzzGetRequestID` | `internal/application/usecases` | FuzzGetRequestID: any id is either ErrInvalidRequestID or a clean not-found, per the OpenAPI pattern; it never panics. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestIfMatchRoundTripsTheEtagProp` | `internal/adapters/inbound/http` | TestIfMatchRoundTripsTheEtagProp: the etag of any version parses back to it, quoted or not; present-but-garbage is an error; absent is "not present". |
| `TestPagingParamsProp` | `internal/adapters/inbound/http` | TestPagingParamsProp: a query is accepted iff it uses only known parameters, limit is absent or one positive integer and cursor is given at most once; the accepted limit and cursor are exactly what was sent. |
| `TestCursorRoundTripProp` | `internal/application/usecases` | TestCursorRoundTripProp: a cursor made from any non-empty key decodes to that key, and the empty cursor is the first page. |
| `TestRequestIDShapeProp` | `internal/application/usecases` | TestRequestIDShapeProp: GetRequest tells a well-shaped id (repl- plus non-space, non-control, non-slash text, 6 to 64 bytes) from a malformed one exactly like the OpenAPI pattern does. |
| `TestListRequestsPagesPartitionTheListProp` | `internal/application/usecases` | TestListRequestsPagesPartitionTheListProp: for any set of requests, filter and page size, walking the cursors yields every matching request exactly once in newest-first order (requested-at, then id, descending), every page but the |
| `TestListPoliciesPagesPartitionTheListProp` | `internal/application/usecases` | TestListPoliciesPagesPartitionTheListProp: the same partition property for policies, ordered by site then SKU, over ids with awkward characters, filters and limits. |
| `TestListLimitBoundsProp` | `internal/application/usecases` | TestListLimitBoundsProp: a limit is accepted iff it is 0 (the default) or 1..500. |
| `TestRetireAppliesOnlyToTheSameGTINWithANewerVersionProp` | `internal/domain/packlevel` | TestRetireAppliesOnlyToTheSameGTINWithANewerVersionProp: Retire changes the level iff the GTIN matches and the version is strictly greater; then the level is open until, not including, the end date and carries the new version; oth |
| `TestSupersedesIsAStrictOrderProp` | `internal/domain/packlevel` | TestSupersedesIsAStrictOrderProp: a newer version supersedes an older one, never the reverse and never itself, so a replayed or late message changes nothing. |
| `TestNewAcceptsExactlyValidLevelsProp` | `internal/domain/packlevel` | TestNewAcceptsExactlyValidLevelsProp: New succeeds iff every rule holds, and an accepted level is stored in UTC. |
| `TestPlanAcceptsExactlyTheInvariantsProp` | `internal/domain/replenishment` | TestPlanAcceptsExactlyTheInvariantsProp: Plan succeeds iff every identity rule and invariants 2 and 3 hold; a refusal returns no aggregate; a success is Requested at version 1 with exactly one ReplenishmentRequested and a snapshot |
| `TestRequestModelProp` (+ `...Coverage`) | `internal/domain/replenishment` | Wave 2 model-based test, replaces `TestRequestLifecycleModelProp`; see "Model-based coverage". |
| `TestRestoreNeverBuildsAnInconsistentRequestProp` | `internal/domain/replenishment` | TestRestoreNeverBuildsAnInconsistentRequestProp: any snapshot Restore accepts is self-consistent (it snapshots back to itself) and satisfies the persisted invariants of its state; a refused snapshot returns no request. |
| `TestIsBlankIsAMonoidOverConcatenationProp` | `internal/domain/shared` | TestIsBlankIsAMonoidOverConcatenationProp: a string is blank iff every rune is white space, so IsBlank(a+b) == IsBlank(a) && IsBlank(b), the empty string is blank, and padding a non-blank string with ECMA-262 space never makes it  |
| `TestFullestReserveChoosesTheOracleBinProp` | `internal/domain/detection` | TestFullestReserveChoosesTheOracleBinProp: Choose returns the independently computed fullest bin, never the forward bin, whatever order the candidates arrive in. |
| `TestDetectRaiseIsAlwaysAPlannableRequestProp` | `internal/domain/detection` | TestDetectRaiseIsAlwaysAPlannableRequestProp: for any face, policy (none, MIN_MAX or DEMAND_COVER), open request, reserve bins and demand, Detect is order independent, reports Available/Projected as defined, follows the verdict pr |
| `TestDetectMinMaxMatchesTheClosedFormProp` | `internal/domain/detection` | TestDetectMinMaxMatchesTheClosedFormProp: for a MIN_MAX policy and no open request, the verdict is exactly the closed form: Raise iff projected <= min and a source exists and one multiple fits, with quantity = RoundDown(min(RoundD |
| `TestPolicyModelProp` (+ `...Coverage`) | `internal/domain/policy` | Wave 2 model-based test, replaces `TestPolicyRedeclarationModelProp`; see "Model-based coverage". |
| `TestPackLevelSlotModelProp` (+ `...Coverage`) | `internal/domain/packlevel` | Wave 2 model-based test of one pack-level view slot; see "Model-based coverage". |
| `TestServiceModelProp` (+ `...Coverage`) | `internal/application/usecases` | Wave 2 application-layer model test; see "Model-based coverage". |
| `TestIdempotencyKeyModelProp` (+ `...Coverage`) | `internal/adapters/inbound/http` | Wave 2 Idempotency-Key model test of the router; see "Model-based coverage". |

## Model-based coverage

Wave 2 (fleet standard sections 1-2). Every package under `internal/domain/*` and the use-case layer, classified:

| Package | Class | What holds state / why | Test |
|---|---|---|---|
| `internal/domain/replenishment` | A | `Request` aggregate: `Plan`, `Complete`, `Cancel`; Requested -> Completed / Cancelled; `Snapshot`/`Restore` | `TestRequestModelProp`, `TestRequestModelPropCoverage` (new; replaces the wave-1 lifecycle model) |
| `internal/domain/policy` | A | versioned `Policy` value with commands `WithBounds`, `WithPackDerivedBounds`, `WithCover`, `Rederive`, `MarkStale`; restore path `RestoreWith`/`RestoreDemandCover` | `TestPolicyModelProp`, `TestPolicyModelPropCoverage` (upgraded from the wave-1 model) |
| `internal/domain/packlevel` | A | one slot of the pack-level view per (SKU, level): `New` + `Supersedes` replace it, `Retire` end-dates it, version-gated | `TestPackLevelSlotModelProp`, `TestPackLevelSlotModelPropCoverage` (new) |
| `internal/domain/detection` | B | pure detector + source-bin policy, no state | wave 1 already covers it well: closed-form oracle (`TestDetectMinMaxMatchesTheClosedFormProp`), order independence and plannability (`TestDetectRaiseIsAlwaysAPlannableRequestProp`), reference oracle for the fullest bin (`TestFullestReserveChoosesTheOracleBinProp`) |
| `internal/domain/shared` | B | `IsBlank`, a pure predicate | wave 1: monoid law over concatenation (`TestIsBlankIsAMonoidOverConcatenationProp`) |
| `internal/application/usecases` | application | the service over the in-memory adapters | `TestServiceModelProp`, `TestServiceModelPropCoverage` (new) |
| `internal/adapters/inbound/http` (Idempotency-Key) | application | the key table of the POST middleware | `TestIdempotencyKeyModelProp`, `TestIdempotencyKeyModelPropCoverage` (new) |

No class C (projection) or new class D (decoder) package exists in the domain: the decoders (request DTOs, If-Match,
paging, cursors, request ids, CloudEvents envelope + `data` in the consumers, MCP arguments, A2A messages) all have
wave-1 fuzz targets (table above).

### What each model test checks

All of them follow section 2: an independent model (plain fields, maps and a state label; expected values are built
from the model, the identity fields written as literals, never read back from the code under test), one action per
command, illegal commands asserting the documented error with `errors.Is` and an unchanged state, postconditions on
every return value, error and event, an invariant action, and a coverage twin that runs at rapid's DEFAULT 100 checks
(the way gremlins runs it) and fails unless every action ran, every outcome label happened and every state was reached.
Each coverage twin was run 200-500 times in a row (`go test ./pkg -run Coverage -count=N`) with no miss.

- **Request** (`request_model_prop_test.go`): several requests side by side (so the terminal states do not end the
  run). `plan` draws a valid input on the numeric boundaries (quantity 1 and exactly max - projected, source stock at
  or just above it, UTC or -03:00 times) and, half the time, breaks exactly ONE of the 15 rules; the model knows the
  error each rule returns. `complete` draws the matching relocation or breaks one of its 6 rules; `cancel` draws valid
  and invalid reasons; both draw zero times. Expected order of refusals: not open, then the timestamp, then the rule.
  Every accepted command must raise exactly the predicted event (`reflect.DeepEqual` on the whole slice, header
  version and UTC instant included). Invariant: getters and `Snapshot` equal the model's snapshot, and
  `Restore(Snapshot)` gives the same request with no pending events.
- **Policy** (`policy_model_prop_test.go`): starts from any of the three factories; bounds/pack/cover redeclarations
  break one rule a quarter of the time; `rederive` draws the current multiple (the no-op), the next one, 0 and -1;
  `observe` checks `RoundDown` against a naive count-down oracle. The invariant compares the whole value and the whole
  `Declaration` (site, SKU, cover parameters, version, UTC instant from a -03:00 input) with the model, and rebuilds the
  policy through the repository's restore path. States: DECLARED, PACK_DERIVED, STALE, DEMAND_COVER; both no-ops
  (re-derive to the same multiple, mark an already stale policy) are required outcomes.
- **Pack-level slot** (`packlevel_model_prop_test.go`): declarations (sometimes invalid, replayed, late or newer)
  and retirements (stored GTIN or another, older/equal/newer version) applied the way `ApplyPackLevelDeclared` /
  `ApplyPackLevelRetired` apply them; `observe` probes `ActiveAt` on both edges of `[from, to)`. States EMPTY, OPEN,
  RETIRED, plus "redeclared after a retirement" as an outcome.
- **Service** (`service_model_prop_test.go` + `service_model_rig_test.go`): the real use cases over the memory
  adapters, with the real CloudEvents encoder (`events.Sink`) writing to an in-memory outbox that is a unit-of-work
  participant, so a refused command provably writes nothing. Actions: declare (new / If-Match current / stale; bounds
  faults), remove (current / stale version; cancels the open request with POLICY_REMOVED), raise (sized by the
  detector or an explicit quantity on the boundaries; SKU without a forward bin), cancel (good, unknown, malformed,
  closed), StockRelocated (fresh or REDELIVERED CloudEvents id; wrong reason, malformed ref, zero quantity, other
  site, SKU or bins), BinStockLevelChanged (pick face or reserve; fresh, redelivered, stale, seller-owned, negative)
  and a site sweep. The model holds policies, levels, the open request per face, every request and the claimed event
  ids, and predicts each error/outcome, the stored state, the sweep summary and EXACTLY the outbox rows of the step,
  decoded with `cloudevents.Decode`: type, subject, topic (events + analytics for request facts, analytics only for
  the policy declaration), count and the deciding data field (quantity, priority, reason, version). A redelivered id
  is a Duplicate with no row. Request ids are minted before validation, so the model asserts a raised id is fresh
  instead of predicting it. The coverage twin pools five 100-check runs into one counter (44 outcome labels; three
  single runs missed one label in ~1.5% of runs), verified with `-count=500`. Two weighted actions steer the
  generator: `raiseReady` (a face with a policy and nothing open) and relocations that favour open requests.
- **Idempotency-Key** (`idempotency_model_prop_test.go`): the real router + middleware + use cases over the memory
  adapters behind `httptest.NewRecorder`. Actions: a POST under a new key, `retry` (the previous request, same key and
  body), `reuse` (another request under a stored key) and `restock` (moves the face/reserve so the same request can
  change outcome). The model is the key table; it decides "stored or not" from the answer: 2xx or a FINAL problem
  class (read from `ReplayCatalogue`) is stored, anything else is not, checked with `store.Lookup` after each request.
  Replay = byte-identical body, same status and Location, `Idempotency-Replayed: true`, no event; another request under
  a stored key = 409 `idempotency-key-reused`, no event; a refusal writes no event; a raise / cancellation / sweep
  writes exactly its events. The CloudEvents type/subject/count of those events is the service model's job.

### Hand mutations (each new property must fail, shrink, then be reverted)

Applied one at a time with `go test -overlay` (no file in the tree touched), 29 mutants of guards gremlins does not
generate, all KILLED with a shrunk counterexample:

| Test | Mutants |
|---|---|
| `TestRequestModelProp` | Complete accepts a Completed request; to-bin never checked; cancel reason always OPERATOR; moved = planned quantity; requested-at not UTC; reserve zone not checked; Cancelled event raised before the version bump |
| `TestPolicyModelProp` | re-derive no-op ignores the stale flag; declaration swaps the cover parameters; wrong default target days; `WithBounds` keeps a PACK_DERIVED source |
| `TestPackLevelSlotModelProp` | retire ignores the GTIN; retire end not UTC; `ActiveAt` end inclusive; retire keeps the old version |
| `TestServiceModelProp` | to-bin mismatch not ignored by the relocation consumer; policy removal cancels as OPERATOR; explicit raise always NORMAL; seller-owned level applied; duplicate CloudEvents ids re-applied; sweep counts Healthy as NoSource; cancellation publishes no event |
| `TestIdempotencyKeyModelProp` | every refusal stored; FINAL refusals never stored; replay not marked `Idempotency-Replayed`; fingerprint ignores the body |

## Not covered, and why

- Consumers run over the in-memory adapters (real use cases, fake projection and dead-letter writer): store faults are covered by the existing example tests; Postgres/Kafka behaviour by the integration tests (testcontainers).
- MCP tool arguments are decoded by the go-sdk before the handlers run; the fuzz target drives the handlers and their error classification, not the SDK's JSON-schema decoding.
- Outbox relay, projector replay and the REST handlers beyond the query/header parsers: example and BDD tests only.

## Findings

- Fixed (kit): `decodeStrict` (a2a) and `decodeJSON` (http) used `dec.More()` to reject trailing data, which is false before a closing bracket, so `{}}` was accepted; the second token must now be EOF.
- Observation: a NUL character in a site id or SKU is not rejected by the domain, REST or A2A layers. The policy list cursor joins site and SKU with a NUL separator, so with the in-memory adapter such a key would page wrongly (found by the policy pagination property; the property therefore draws ids without NUL). Postgres refuses NUL in text columns, so the production path is expected to fail at the store (not verified here). Behaviour left unchanged.
- Observation: the consumers return only nil or the poison marker (a payload that can never be applied, dead-lettered by the run loop) for any input over the in-memory adapters; no retryable error is reachable without an injected store fault, which the existing example tests cover.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.

- Observation (wave 2): a manual raise mints its request id before the aggregate validates the quantity, so a refused
  raise consumes an id (the next accepted request skips a number). Harmless (ids are opaque); the service model asserts
  each raised id is fresh instead of predicting a counter. Behaviour left unchanged.
- Wave 2 findings: none. The model-based tests found no defect in the aggregates, the use cases or the
  Idempotency-Key middleware; the `mutation-fast` CI loop had drifted from the Makefile (it skipped `packlevel`) and now
  runs `make mutation`, see MUTATION.md.
