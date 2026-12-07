# ADR 0051: CRAP and the mutants in a change are gates (supersedes part of 0020 and 0023)

Status: proposed · 2026-12-06 · supersedes the "no threshold anywhere" part of
[ADR 0020](0020-test-coverage-is-a-trend.md) and the "never a gate" part of
[ADR 0023](0023-mutation-testing-is-a-drift-report.md) · amended 2026-12-06 by
[ADR 0052](0052-harness-code-under-crap-and-mutation-gates.md) (proposed), which brings `tools/harness` under CRAP and the mutation gate

Part 2 of [exec plan 0007](../exec-plans/active/0007-hexagonal-layers.md), ruled by the user on 2026-12-06. On
acceptance the notes on ADRs 0020 and 0023 lose their "proposed"; if this ADR is withdrawn, the notes are removed.

## Context
- **Size limits do not see untested branches.** ADR 0024 caps a function's length and cognitive complexity, and
  coverage is a weekly trend (ADR 0020). A function with 9 branches and no test passed every gate: `cmd/api run`
  did, at complexity 9 and 0% coverage.
- **CRAP joins the two.** CRAP = complexity² × (1 − coverage)³ + complexity, per function. At full coverage it
  equals the complexity; untested, complexity 2 scores 6 and complexity 3 scores 12. A limit of 10 allows a
  complex function only when its tests run every branch, and allows an untested one only when it is trivial.
  10 is also the most branches a fully tested function may have, the usual cyclomatic limit (McCabe's
  original advice), so the gate never asks for less than a complexity limit would.
- **Coverage measures execution, not assertions.** ADR 0020 names the failure mode of a coverage gate: a test
  that runs code and asserts nothing. A CRAP gate has it too. The answer ADR 0023 gave is a mutation score, but
  only as a weekly trend of the last 7 days' files: a change could add a mutant no test notices, and the report
  showed it a week later, to nobody in particular.
- **Measured 2026-12-06** at `b5b97e4`, unit coverage: four functions scored above 10.

  | Function | Complexity | Coverage | CRAP before | CRAP after |
  |---|---:|---:|---:|---:|
  | `cmd/api/main.go` `run` | 9 | 0% | 90 | 7.33 (complexity 6, 67%) |
  | `platform/db/db.go` `NewPool` | 4 | 0% | 20 | 4.37 on integration coverage (71.4%, counted across packages) |
  | `platform/telemetry/telemetry.go` `(*Telemetry).setup` | 11 | 71.4% | 13.82 | 8.42 (`tracerProvider` split out: 8.12) |
  | `platform/approvaltest/approvaltest.go` `Verify` | 13 | 90.9% | 13.13 | 10.00 (complexity 10, 100%) |

  The fixes landed before the gate (no baseline, as ADR 0027 did for clones). The splits lowered the worst
  values of funlen (35 → 25 statements), gocognit (13 → 12) and the file length (205 → 196), so those limits went
  down with them (ADR 0024: they only go down).

## Decision

### CRAP: rule `code-crap`, in `make check`
- **Limit**: CRAP ≤ 10 per hand-written, non-test function: `make crap` (`harness crap`), in `make check` and
  scoped to the change like the tests it reads (ADR 0014). Generated code (`*.gen.go`, the sqlc store, a
  workspace's `src/gen/` where the layout's `GENERATED_GLOBS` names it) and tests are not judged.
- **Go**: [go-crap](https://github.com/padiazg/go-crap) v0.5.1, a sha256-pinned release binary (ADR 0016,
  released 2026-08-18, MIT), on the profile `make test-go` writes (`-coverprofile`, statement coverage).
  - It is before 1.0, so a minor release may change its report: the harness fails (exit 2, not a pass) on a
    report or a path it does not recognise, and the selftest fixture runs the real binary.
  - Its complexity equals gocyclo's on all four functions above (9, 4, 11, 13). Its coverage differs from
    `go tool cover -func`: `setup` reads 71.4% in go-crap and 79% in `go tool cover`. The gate uses go-crap's.
  - It ignores package patterns when it is given a profile and scans every package below its directory, nested
    modules included. The scope therefore comes from `go list` of the module `API_DIR`: the nested modules
    `tools/harness` and `tools/analyzers` are out of scope (2026-12-06: [ADR 0052](0052-harness-code-under-crap-and-mutation-gates.md),
    proposed, brings `tools/harness` in). They are protected, reviewed by a human with every
    change (golden principle 5), and have their own size limits.
  - Coverage costs nothing measurable: a warm `make check` after a Go edit took 5.7–6.4 s, within NFR-H3's 10 s.
- **Code only integration tests run** (the ruling the plan left open): a package without unit test files
  (`platform/db`) is skipped in `make check` with a `notice:` line naming it. `make crap-integration`, in
  `make check-all`, judges every package of `API_DIR` on the profile of `make test-integration`, which runs the
  unit tests too, with `-coverpkg=./...` so a package's coverage counts every package's tests. `NewPool` scores
  4.37 there. For such a package the files of both builds are judged, with and without the tag: a
  `//go:build !integration` file would otherwise escape both runs. A unit-tested package's untagged-only files are
  left to `make check`: the integration profile never runs them and would score them at 0%. Without `db` in
  `STACK` there are no integration tests, so `make crap` judges every package. A `//crap:integration` marker was
  the other option: it would put an exemption in code that a test could instead earn, so it was not taken.
- **TypeScript**: [@barney-media/crap-typescript](https://www.npmjs.com/package/@barney-media/crap-typescript)
  2.0.2 (released 2026-11-15, Apache-2.0), a root devDependency, in every JS workspace. A workspace without test
  files fails, as Vitest does, unless its config sets `passWithNoTests`: then its functions score at 0%, so
  deleting the last test never turns the gate off. It reads Vitest 5.0.5's
  v8 coverage, so the fallback (ESLint `complexity: 10` plus a per-file coverage threshold, which is **not
  CRAP**) was not needed.
  - It runs the workspace's Vitest with coverage itself: a second test run in `make check`, about 0.8 s per
    workspace (TD-188).
  - It warns that a threshold above 8 is "too lenient even for hard gates". The repo keeps 10 for both
    languages: one number, and the four Go functions above were fixed against it. Lowering it is an ADR 0024
    style ratchet: only down, with the tree passing.
  - `packages/domain` gained Vitest and Stryker (the ADR 0023 workspace contract), so every JS workspace is
    measured the same way; it has no test yet, so its config sets `passWithNoTests`. Its Vitest config is
    JavaScript: as TypeScript, its types would give `src/` Node's globals.
  - Only a `src/gen/` that `GENERATED_GLOBS` names (today `packages/api-client`'s) is excluded, not the tool's
    own guesses at generated code (a "Do not edit" comment, a directory named `gen`), and the harness deletes the
    coverage report before each run, as the tool would otherwise reuse a stale one. The Vitest configs become
    harness files: a `coverage.exclude` would hide code.
  - The tool skips some files whatever its flags say (`.test.` or `.spec.` anywhere in the name, `.mts`,
    `__tests__/`), a named function inside an expression (an array, a call's argument), a symbolic link, and
    reads a nested `package.json` as a project of its own. The harness checks its report against Vitest's: each
    named function Vitest counts in `src/` must be scored at its line, and a `package.json` (any case) or a
    symbolic link below `src/` fails.
  - `apps/web`'s test settings moved from `vite.config.ts` into its own `vitest.config.ts`, as `packages/*`
    have, so only the Vitest config is a harness file and the dev server's ports and proxy stay the product's.
- **Not computed by the harness**: CRAP from tools already pinned (gocyclo and the Go profile; the function
  ranges in Vitest's coverage report) was the other option. Vitest's report has no complexity, and per-function
  complexity of TypeScript needs a TypeScript parser, which the Go harness does not have; two pinned tools that
  compute CRAP themselves were less code than one parser.
- **Blind spots**: coverage counts lines run, not lines checked. A test without assertions satisfies CRAP; the
  mutation gate below is what catches it. The tools do not score a TS function without a name (a callback; ESLint
  `complexity` still caps it) or a Go function literal at package level. A workspace whose Vitest config sets
  `passWithNoTests` (today `packages/domain`) scores every function at 0%, so only functions of complexity 2 or
  less pass there. Swift is out of scope: no CRAP tool for it was evaluated.
  The coverage tools' own `ignore` hints (`v8`, `c8`, `istanbul`, `node:coverage`) and go-crap's
  `go-crap:ignore` would hide code from the gate, so `harness-suppression-reason` never allows them.
- **Status**: team-convention ([ADR 0015](0015-anticipated-rules-and-nfr-classes-b-o.md)): the user's ruling of 2026-12-06, not an
  external standard. ADRs 0020 and 0023 asked a gate to be justified by a finding, a defect a covered test would
  have caught; this ADR has a measurement (the four functions above), not such a defect, and the ruling adopts
  both gates as team-convention instead.

### Mutants in the change: rule `test-mutants-killed`, in `make check-all`
- **Scope**: the lines the change adds, compared with the merge base of `HEAD` and `BASE_REF` (`git diff -U0`
  of the working tree, uncommitted changes included); an untracked file counts in full. Only the mutable source
  of ADR 0023 (no tests, no generated code, no nested Go module; ADR 0052, proposed, brings `tools/harness` in).
  - A line the change removes from the mutable source of a package it touches (`API_DIR`, a workspace)
    excuses one added line of the same trimmed text in that package, so moving, re-indenting or renaming code,
    or splitting a file in two, does not put its old mutants on the change. Lines removed from tests, generated
    code (a deleted file by its removed header), a nested module or another package excuse nothing. The cost: a
    new line that repeats a removed one in that package (`if err != nil {` moved into a new function, or
    deleted in one file and written in another) is not judged.
- **Fails** on a mutant on such a line that survived (a test runs the line, none fails when it changes), that
  no test runs, or that a `Stryker disable` comment keeps from running (Stryker's `Ignored`).
  - A killed or timed-out mutant passes; an invalid one (does not compile or run) is not counted. Timed-out
    mutants are counted in a `notice:` line.
  - A not-covered mutant in a Go package without unit tests is a `notice:` count, not a failure: gremlins runs
    `go test -short`, and code only integration tests run is `make crap-integration`'s to judge. A file in a JS
    workspace without tests (today `packages/domain`) is not mutated at all, only counted in the `notice:` line:
    Stryker cannot run there. Everywhere else "no test runs this line" fails, so an untested new branch cannot
    pass by having no test at all.
  - Failing tests mean it cannot measure: exit 2, not 1.
- **Equivalent mutants** (a change no test can tell apart, such as `<` to `<=` on a bound that can never be
  equal) are ignored when their line carries `reason: … (rule: test-mutants-killed)` in a comment; the reason
  covers every mutant on that line. It is read by the human who approves the PR, like any other suppression
  (golden principle 4). Stryker's own `Stryker disable` comment is never allowed (rule
  `harness-suppression-reason`).
- **Tools**: the ones ADR 0023 pinned, driven by `harness mutation-gate`, which shares the Go port of
  `mutation.sh` (ADR 0045) with `make mutation`.
  - gremlins mutates only the added lines of each changed Go file, with its `--diff <merge-base>` flag (amended
    2026-12-07; until then it mutated whole files). On 2026-12-06 that flag marked every mutant `SKIPPED` in this
    layout, the changed lines included (`telemetry.go` had runnable mutants on 9 lines without it, none with it).
    The cause is in gremlins v0.6.0: it reads the paths of its `git diff --merge-base <base>` as relative to the
    module, which git prints relative to the repository's root, and it takes a hunk's added lines as one run right
    after its leading context, which context lines inside the hunk break. gremlins' PATH starts with a `git` of the
    gate's (`.cache/mutation-gate/gremlins-git/git`) that gives that one call `diff.relative=true` and the flags of
    the gate's own diff (`-U0`, no renames, fixed prefixes, plain text, `GIT_DIFF_OPTS` unset) and passes every other
    call, the tests' too, to git unchanged; git settings in the environment would reach the tests (`agent-evals` applies a `git diff` and broke
    on `diff.context=0`). In a module with an untracked file in the change, the changed files are mutated whole, since `git diff` leaves
    untracked files out, and a mutant gremlins skips on a line the gate counts as added is exit 2. For the diff that
    brought the harness in (#25 against its merge base), a gremlins dry run counted 50 covered mutants instead of
    220 (2026-12-07), and `make mutation-gate` on the five harness files of the change that brought this in ran 35
    mutants in 191 s, where #25's final run, its files mutated whole, had taken 1096 s (Apple Silicon, 2 workers).
  - A Go file whose directory, from the module root, does not end in its package name (`package main` in
    `cmd/api`) is not mutated, only counted in the `notice:` line. gremlins v0.6.0 runs the tests of the first
    directory up from the file whose path ends in the package name, else of the module root, and reads their
    failure (no Go files there) as a kill: every mutant of `cmd/api/main.go` passed that way.
  - Stryker mutates only the added lines of each changed file (`--mutate <file>:<first>-<last>` per run of
    lines) with `--incremental`, its incremental files kept in `.cache/mutation-gate/incremental/`. Stryker
    trusts an earlier result while the mutant's file and its tests are unchanged, even after a helper, a config
    or a dependency changed: the gate keeps the file only while a hash of every workspace's files and the files
    at the repository's root (`package.json`, the lockfile, `tsconfig.base.json`) is the same. So any edit to a
    workspace, the test that kills a survivor included, makes the next run cold; the file saves time only on a
    re-run of unchanged workspaces: after a Go-only fix, after a commit, or in `check-all` after a
    `make mutation-gate`. A mutant that spans lines
    partly outside the ranges may not be made.
  - The workspace's `mutation` script must be exactly `stryker run`: the gate reads the report Stryker writes,
    and any other script could write one; so could a `premutation` or `postmutation` script, which pnpm runs
    around it, and the gate refuses both. A selected file Stryker does not read (one under `node_modules/`) is
    in no report, so Stryker's warning for it fails the run. gremlins, pnpm and node are looked up only when a
    file needs them, so
    a `STACK` without `web` needs no pnpm.
- **Where**: `make check-all`, serially after the integration tests (gremlins and Stryker each use every core),
  and so CI's required `check-all` job, which passes `BASE_REF`. Not `make check`: each mutant is a test run.
  Measured 2026-12-06 on Apple Silicon: 12.0 s for this ADR's own refactors (4 Go files, 39 mutants, 8.7 s of
  it gremlins), 11.0 s with one added web line on top. After the review's fixes (`cmd/api/main.go` no longer
  mutated): 10.4 s, and 12.4 s with one added web line. The row in `scripts/harness/budgets.txt` warns at 60 s.
  CI starts without the incremental files, and its time is not measured yet.
- **Blind spots**: an unchanged line that the change now reaches, or whose test the change weakens, is not
  judged; a change to tests only mutates nothing. The weekly report shows both. Code in a Go package without
  unit tests or in a JS workspace without tests is not judged by this gate; CRAP judges it on integration
  coverage, or at 0% coverage. Also not judged, found by the review on 2026-12-06:
  - a Go file whose package name its directory does not end in (`cmd/*/main.go`), above: any package can opt
    out by its name, and only a notice counts it;
  - a directory that gets its own `go.mod` in the change: it is a nested module, out of scope;
  - a file with a "Code generated … DO NOT EDIT." line above its package clause, true or not (TD-193);
  - `*.e2e.*` files, `src/gen/` and `.mts`, `.cts` and `.js` files under a workspace's `src/` (TD-192);
  - a `reason: … (rule: test-mutants-killed)` inside a string literal on the line, which counts as a comment;
  - a test that can tell it runs under a mutation tool (gremlins sets `GOTMPDIR`, Stryker
    `globalThis.__stryker__.activeMutant`) and passes then.
- The weekly report of ADR 0023 stays a score per package of the last 7 days, for the `drift` issue. It
  shares the gate's selection, so its numbers move once: `cmd/api`'s mutants (false kills, above) leave
  `apps/api`'s score, and a Stryker `Ignored` mutant is no longer counted as invalid (the score leaves out both).

## Consequences
- A function cannot grow branches without the tests for them, and, where unit tests run, a test cannot run code
  without checking it: the two gates answer the failure mode ADR 0020 named, for the code a change touches.
- Coverage as a number is still not gated (ADR 0020 stands for it): a package's percentage can fall as long as
  each function's CRAP stays within 10.
- `make check` runs the JS unit tests twice (TD-188), and `make check-all` adds the mutation run.
- An equivalent mutant needs a comment with a reason; a reviewer can reject one that only hides a weak test.
- Code below `tools/` is judged by neither gate. 2026-12-06: amended by [ADR 0052](0052-harness-code-under-crap-and-mutation-gates.md)
  (proposed): `tools/harness` is under both gates (CRAP with a baseline).
