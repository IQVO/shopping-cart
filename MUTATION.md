# Residual mutants (gremlins v0.6.0, `make mutation`, measured 2026-11-15)

These mutants cannot be killed or covered by a test. They are not silenced in
`.gremlins.yaml`; the `cart` package carries them, which is why the gates sit
at 98/98 and not at the fleet's 99/99.

| Package | File:line | Mutator | Status | Why |
| --- | --- | --- | --- | --- |
| cart | `delivery.go:157:80` (`setSelection` sort) | CONDITIONALS_BOUNDARY (`<` to `<=`) | LIVED, equivalent | `setSelection` replaces a selection with the same group number, so group numbers in `c.selections` are unique; `sort.Slice` never compares an element with itself, so `<` and `<=` order a set of distinct keys identically. |
| cart | `requote.go:39:80` (`RequoteDelivery` sort) | CONDITIONALS_BOUNDARY (`<` to `<=`) | LIVED, equivalent | The groups come from a map keyed by group number, so the keys are unique: same argument. |
| cart | `lifecycle.go:15:22`, `lifecycle.go:15:27` (`IdleAfter = 30 * 24 * time.Hour`) | ARITHMETIC_BASE | NOT COVERED, artefact | A `const` initialiser is evaluated at compile time, so the cover profile has no statement for it. `IdleSince`, which uses it, is tested at the exact 30-day boundary. |

`mergedLines` (`lifecycle.go`) used a tagless `switch { case ...: }`, which the
Go cover tool does not instrument (4 NOT COVERED mutants); it is now an
if-chain with the same behaviour.

## Mutation on pull requests (wave 2, measured 2026-12-19)

The `mutation-fast` CI job and `make mutation` already loop gremlins over every
package under `internal/domain/` (`./internal/domain/*/`, a new package is gated
the moment it exists), so `ci.yml` and the `Makefile` are unchanged; only the
stale HARNESS.md row ("one aggregate") was corrected. The thresholds in
`.gremlins.yaml` were already plain numbers (98/98) and are unchanged.

Measured with gremlins v0.6.0 and the repo's `.gremlins.yaml`, a private
GOCACHE and `go clean -testcache` first, before (origin/develop) and after this
change:

| Package | Class | Before: killed / lived / not covered, efficacy / mutator coverage | After |
| --- | --- | --- | --- |
| cart | A | 129 / 2 / 2, 98.47% / 98.50% | 129 / 2 / 2, 98.47% / 98.50% |
| estimate | B | 28 / 0 / 0, 100% / 100% | 28 / 0 / 0, 100% / 100% |
| shared | B | 31 / 0 / 0, 100% / 100% | 31 / 0 / 0, 100% / 100% |

All three pass the 98/98 gate. The cart residuals are the four listed above
(two equivalent sort boundaries, the `IdleAfter` constant artefact); the new
model tests do not change them because nothing can. What the new tests add is
measured by the hand mutations in PBT.md ("Model-based coverage"): 24 guards
gremlins does not generate (event payloads, aliasing, zone normalisation,
replay and Idempotency-Key rules), all killed.
