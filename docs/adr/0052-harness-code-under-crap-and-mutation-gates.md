# ADR 0052: The harness's own Go code is under the CRAP gate, with a baseline (amends 0051)

Status: proposed · 2026-12-06 · amends [ADR 0051](0051-crap-and-mutation-gates.md), its "the nested modules
`tools/harness` and `tools/analyzers` are out of scope" and "Code below `tools/` is judged by neither gate"

Ruled by the user on 2026-12-06: "Bring tools/harness under both gates, with a baseline". Accepted when the PR
that adds it merges with `harness-change-approved`; withdrawn by deleting `make crap-harness` and the baseline
together, with the notes this ADR adds to ADR 0051, its text in rules.md and tracker row TD-203.

## Context
- **The harness is the largest Go module of the repo, and it is being rewritten.** `apps/api/tools/harness`
  (`.bin/harness`) holds every sensor, and the shell sensors are being ported into it (ADR 0045). ADR 0051 left
  it out: it is protected and reviewed by a human with every change (golden principle 5). A human review does
  not see an untested branch any better than the size limits do.
- **Measured 2026-12-06** with the baselined functions' source as at commit 22e7439 (ADR 0051 merged), with the
  module's own unit tests (`make test-harness`, statement coverage, macOS): 81 functions score above 10, the worst
  `runStryker` (37.05) and `mutationGate` (35.73). Fixing all of them before the gate, as ADR 0051 did for `API_DIR`'s
  four, is a rewrite of the harness in one change.

## Decision

### CRAP: rule `code-crap`, sensor `make crap-harness`, in `make check`
- **Scope**: every hand-written, non-test function of the module `tools/harness`, every time: `make crap-harness`
  runs after `make test-harness`, which writes `.cache/coverage/harness.out`, and `harness crap go --harness` scores
  every package of the module on it (one on 2026-12-06, `main`). No scoping by the change is needed: go-crap took
  0.25 s (2026-12-06, Apple Silicon, load average about 14). The coverage profile adds nothing measurable to `make
  test-harness`: 15 s and 22 s without it, 22 s and 14 s with it, uncached (2026-12-06, load average 45).
- **Limit**: CRAP ≤ 10, as everywhere else, except for the functions listed in
  `scripts/harness/crap-baseline.txt` (protected).
- **The baseline** has one row per function above 10 on 2026-12-06: `<hash>\t<crap>\t<file>\t<function>`.
  `<hash>` is the first 12 hex digits of the sha256 of the function's source, from `func` to its closing brace
  (the doc comment is not part of it).
  - A function whose source hashes to a row, and that the row's function column names, may keep that row's
    score and never exceed it, so a test removed elsewhere that lowers its coverage fails. The score is compared
    as the finding prints it (two decimals), so a row copied from a finding holds; a function with no row is
    compared as measured, as in `API_DIR`.
  - One row allows one function. A second function with the same source (two identical `init`s) matching a row
    already used fails with exit 2. The file column is for readers; the hash and the name decide.
  - Editing a function changes its hash: it then needs CRAP ≤ 10, as a new function does. A change that
    touches a listed function pays it off.
  - A row no function matches fails ("Delete the row"): the list only shrinks. A malformed row, a row at or
    below 10 and a repeated hash fail as well (exit 2).
  - The harness has no generated code, so a `// Code generated … DO NOT EDIT.` header there is exit 2, not the
    exemption it is in `API_DIR`.
  - Keyed by source, not by name and line: a function that moves keeps its row, and renaming one does not
    escape the limit. No git is read, so `make check` stays offline and the result does not depend on a base
    ref.
  - The other option was a ratchet on the function name alone. It lets a listed function grow worse up to its
    old score with every edit, and a refactor that splits it would leave a row behind that nothing checks.
- **`tools/analyzers` stays out.** It is small, changes rarely and has no shell port under way; bringing it in
  is a later change with its own measurement.
- **Fixture**: `fixtures/harness-crap` adds an untested function of complexity 3 to the harness module (CRAP
  12, not in the baseline) and expects the finding.

## Consequences
- Every new or changed harness function needs CRAP ≤ 10. The shell-to-Go port (ADR 0045) writes its new
  functions under the limit from the start.
- The baseline is debt with a count: 81 rows on 2026-12-06. Paying one off is deleting its row in the change
  that brings the function to 10 or less.
- Coverage on Linux CI can differ from macOS where a function branches on `runtime.GOOS`, both ways: a baselined
  function could score above its row there, or at 10 or less, which leaves its row stale. CI proves it; the fix
  is a test that settles the branch, not a higher row or a row per OS.
- Removing or rewriting a row is a change to a protected file, which a human approves
  (`harness-change-approved`).
