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
| `TestRequestLifecycleModelProp` | `internal/domain/replenishment` | TestRequestLifecycleModelProp: random Complete / Cancel attempts, with matching and mismatching relocations, bad reasons and zero times, keep a request equal to its model: final states are final, a refused call changes nothing, on |
| `TestRestoreNeverBuildsAnInconsistentRequestProp` | `internal/domain/replenishment` | TestRestoreNeverBuildsAnInconsistentRequestProp: any snapshot Restore accepts is self-consistent (it snapshots back to itself) and satisfies the persisted invariants of its state; a refused snapshot returns no request. |
| `TestIsBlankIsAMonoidOverConcatenationProp` | `internal/domain/shared` | TestIsBlankIsAMonoidOverConcatenationProp: a string is blank iff every rune is white space, so IsBlank(a+b) == IsBlank(a) && IsBlank(b), the empty string is blank, and padding a non-blank string with ECMA-262 space never makes it  |
| `TestFullestReserveChoosesTheOracleBinProp` | `internal/domain/detection` | TestFullestReserveChoosesTheOracleBinProp: Choose returns the independently computed fullest bin, never the forward bin, whatever order the candidates arrive in. |
| `TestDetectRaiseIsAlwaysAPlannableRequestProp` | `internal/domain/detection` | TestDetectRaiseIsAlwaysAPlannableRequestProp: for any face, policy (none, MIN_MAX or DEMAND_COVER), open request, reserve bins and demand, Detect is order independent, reports Available/Projected as defined, follows the verdict pr |
| `TestDetectMinMaxMatchesTheClosedFormProp` | `internal/domain/detection` | TestDetectMinMaxMatchesTheClosedFormProp: for a MIN_MAX policy and no open request, the verdict is exactly the closed form: Raise iff projected <= min and a source exists and one multiple fits, with quantity = RoundDown(min(RoundD |
| `TestPolicyRedeclarationModelProp` | `internal/domain/policy` | TestPolicyRedeclarationModelProp: random redeclarations, re-derivations and stale flags over a policy keep it equal to the model (version +1 per real change, none for a no-op or a refusal; a declared policy never re-derives; only  |

## Not covered, and why

- Consumers run over the in-memory adapters (real use cases, fake projection and dead-letter writer): store faults are covered by the existing example tests; Postgres/Kafka behaviour by the integration tests (testcontainers).
- MCP tool arguments are decoded by the go-sdk before the handlers run; the fuzz target drives the handlers and their error classification, not the SDK's JSON-schema decoding.
- Outbox relay, projector replay and the REST handlers beyond the query/header parsers: example and BDD tests only.

## Findings

- Fixed (kit): `decodeStrict` (a2a) and `decodeJSON` (http) used `dec.More()` to reject trailing data, which is false before a closing bracket, so `{}}` was accepted; the second token must now be EOF.
- Observation: a NUL character in a site id or SKU is not rejected by the domain, REST or A2A layers. The policy list cursor joins site and SKU with a NUL separator, so with the in-memory adapter such a key would page wrongly (found by the policy pagination property; the property therefore draws ids without NUL). Postgres refuses NUL in text columns, so the production path is expected to fail at the store (not verified here). Behaviour left unchanged.
- Observation: the consumers return only nil or the poison marker (a payload that can never be applied, dead-lettered by the run loop) for any input over the in-memory adapters; no retryable error is reachable without an injected store fault, which the existing example tests cover.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
