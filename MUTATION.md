# Mutation testing

Tool: [gremlins](https://github.com/go-gremlins/gremlins) v0.6.0. Settings (workers, timeout coefficient, thresholds)
live in `.gremlins.yaml`: efficacy 99 and mutant-coverage 99, plain numbers (a quoted value reads as 0 in gremlins
v0.6.0 and never fails). gremlins fails when the measured value is `<=` the threshold, so a package needs >= 99.01%.

## On every PR: `mutation-fast` = `make mutation`, one gremlins run per domain package

The `mutation-fast` CI job runs `make mutation` (timeout 30 minutes, `ulimit -v 4000000` so a runaway mutant is killed
instead of exhausting the runner). The Makefile's `MUTATION_FAST_PKGS` is the single list, each package mutated on its
own so a weak package cannot hide behind a strong one:

```sh
for pkg in ./internal/domain/replenishment ./internal/domain/policy ./internal/domain/packlevel \
           ./internal/domain/detection ./internal/domain/shared; do
  gremlins unleash "$pkg" || exit 1
done
```

It covers the three class-A aggregates of `PBT.md` "Model-based coverage" (`replenishment`, `policy`, `packlevel`)
plus the two class-B packages (`detection`, `shared`), i.e. every package under `internal/domain`. Before this change
the CI job repeated the list by hand and had drifted from the Makefile: it mutated `replenishment policy detection
shared` and skipped `packlevel` on PRs. The weekly/dispatch `mutation` job (`gremlins unleash ./internal/domain`) is
unchanged.

## Measurement per package (wave 2)

Measured locally with gremlins v0.6.0 and the repo's `.gremlins.yaml`, a private `GOCACHE` and `go clean -testcache`
before the run. "Before" = `origin/develop` (wave 1), "after" = this branch with the model-based tests.

| Package | Class | Before: killed / lived / not covered, efficacy, mutant coverage | After |
|---|---|---|---|
| `internal/domain/replenishment` | A | 57 / 0 / 0, 100.00%, 100.00% | 57 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/policy` | A | 42 / 0 / 0, 100.00%, 100.00% | 42 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/packlevel` | A | 14 / 0 / 0, 100.00%, 100.00% | 14 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/detection` | B | 46 / 0 / 0, 100.00%, 100.00% | 46 / 0 / 0, 100.00%, 100.00% |
| `internal/domain/shared` | B | 8 / 0 / 0, 100.00%, 100.00% | 8 / 0 / 0, 100.00%, 100.00% |

No timed-out, not-viable or skipped mutants. Every package already met the gate, so none is left out of the loop and
no equivalent mutant is listed. Thresholds are unchanged.

gremlins' operator set is small (conditional boundaries and negation, arithmetic, increment/decrement), so the
model-based tests were also checked against 29 hand mutations of guards gremlins does not generate (a dropped rule,
a swapped field, a wrong default, a missing UTC conversion, an event raised before the version bump, a consumer that
re-applies a duplicate id, a middleware that stores every refusal): every one was killed with a shrunk
counterexample. The list is in `PBT.md`.
