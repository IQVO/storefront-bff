# Mutation testing

> Tool: gremlins v0.6.0, settings in `.gremlins.yaml` (one worker, timeout coefficient 30). Fleet rule:
> `.claude/rules/fleet/property-and-fuzz-testing.md` section 4.

## Gates

| Where | Command | Packages | Blocking |
|---|---|---|---|
| `mutation-fast` CI job (every PR and push) | `ulimit -v 4000000; make mutation` | `MUTATION_FAST_PKGS` in the Makefile: `./internal/domain/assistant`, `./internal/domain/composition`, one gremlins run per package | yes |
| `mutation` job in `scheduled.yml` (schedule, dispatch) | `gremlins unleash ./internal/domain --workers 1 --timeout-coefficient 30` | the whole domain layer at once | advisory, opens `harness:red` |
| `drift` job in `scheduled.yml` | same command, feeding `scripts/coverage-quality.py` | the whole domain layer | report |

Thresholds: efficacy 98, mutant coverage 97, now plain numbers. They were the quoted strings `"98"` and `"97"`,
which gremlins v0.6.0 reads as 0, so until this change the gate could never fail. The values are unchanged.
Every package of the loop is measured above them (gremlins fails when a value is <= the threshold).

The `mutation-fast` job used to run two separate steps (composition, then assistant) with a 15-minute timeout;
it now runs the Makefile loop (single list, `|| exit 1` per package) with a 30-minute timeout and the
address-space cap the fleet uses against runaway mutants (also on the gremlins steps of `scheduled.yml`).

## Measurements (2026-12-19, macOS arm64, `go clean -testcache` first, private GOCACHE)

| Package | Class | Before (origin/develop) | After (this branch) |
|---|---|---|---|
| `internal/domain/assistant` | A | 117 killed, 0 lived, 0 not covered: efficacy 100.00%, coverage 100.00% | 117 killed, 0 lived, 0 not covered: 100.00% / 100.00% |
| `internal/domain/composition` | B + D | 144 killed, 0 lived, 0 not covered: 100.00% / 100.00% | 144 killed, 0 lived, 0 not covered: 100.00% / 100.00% |

Both packages were already at 100% before this wave; the wave-2 model tests replace the wave-1 stateful
properties of `assistant` without losing a kill (the same 117 mutants die, now also under the exact models).

## Not in the PR loop

- `internal/application/usecases` (the use-case layer, class A for its rate limiter and the update_cart
  composition): not gated by gremlins. Its tests take ~15 s per run (contract tests over pinned OpenAPI copies,
  agent and assistant suites), so the package needs hours for a full gremlins run; the first 68 mutants measured
  on develop gave 59 killed, 8 lived (CONDITIONALS_BOUNDARY in `agent.go:68/71/80`, `agent_catalog.go:66`, ...)
  and 1 not covered (`agent_cart.go:225`). The run was stopped there; a scheduled package-level run with
  survivors triaged is the follow-up. Its stateful parts are covered by model-based tests
  (`TestAssistantRateLimiterModelProp`, `TestReplaceCartAgainstAStatefulCartProp`) that every hand mutation
  failed (PBT.md).

## Equivalent mutants

None in the gated packages.
