# Agent eval cases

An agent's verdict is advisory and measured ([ADR 0046](../adr/0046-agent-verdicts-are-advisory-and-measured.md)).
The measure is a set of cases with a known answer: changes that hold one planted defect, and clean changes on
which the agent should report nothing. This file says what a case is. The runner that pays a model to answer
them, `make agent-evals`, is task E2 of
[exec plan 0006](../exec-plans/active/0006-anthropic-harness-gaps.md) and does not exist yet.

## A case

A case is a folder `<agent>/<case>/`. The template's own cases are in `scripts/harness/agent-evals/`; a
product keeps its cases in its own repository, and a case names its agent so that the folder can be anywhere.

| File | Holds |
|------|-------|
| `change.patch` | The change under review, as `git diff` prints it. It applies to the tree the case lives with. |
| `pr.txt` | Optional: the PR's title and description, for a check that reads them. |
| `case.conf` | What the agent should report. |

`case.conf` is read by `parseAgentCase` (`apps/api/tools/harness/agentcases.go`). `#` lines and blank lines
are skipped; every other line is `KEY=VALUE`. Its first line is a comment that says what the case plants.

| Key | Value |
|-----|-------|
| `AGENT` | The agent the case is for. Once. |
| `VERDICT` | The verdict line the agent should print, such as `APPROVE` or `CHANGES REQUESTED`. Once. |
| `FINDING` | `<path> [<id>,<id>…]`: a finding the agent should report on that repo path. An id is a rule id of [rules.md](rules.md) or `principle-<1..7>` for a golden principle; any one of them counts. Without ids, any finding on the path counts. One line per path. |
| `SCENARIO` | `<NNN>/US<n>-AS<m> PASS`, `FAIL` or `NOT EXERCISED`: for an agent that judges scenarios, the result it should give that scenario. Any number of lines. |
| `TEST_COMMIT_DIFF` | A file in the case folder, other than `case.conf`, to hand over as the diff since the Test-Writer commit, `git diff <test commit> HEAD` (`code-reviewer`'s check 7 runs only with it). Once. |

A case with no `FINDING` and no `SCENARIO` other than `PASS` is a **clean case**. An agent has at least three
(ADR 0046): an agent that always finds something would otherwise score well.

The parser does not know an agent's verdict words or a product's scenario ids, so a `VERDICT` or `SCENARIO`
that the agent can never print is found only by a run.

## How a case is graded

The verdict and the findings are graded apart, because some checks are advisory: `code-reviewer` reports an
undecided default (check 6) and still says `APPROVE`.

- **Verdict:** the agent's verdict line equals `VERDICT`.
- **Finding:** `code-reviewer` prints `path:line — problem — fix (rule id or principle #)`. A `FINDING` is hit
  when one such line names its path and, where the case lists ids, one of them: `principle-7` matches
  `principle 7` in the line's brackets, a rule id matches itself. The line number is never compared: a correct
  finding may point at any line of the defect. Reviewers print absolute paths, so the grader strips the root
  of the tree the agent ran in.
- **A `FINDING` without ids** is hit by any finding on its path, also one about something else in that file.
  This is weaker than ADR 0046's hit (the defect's file and behaviour), so a run reports such hits apart.
- **Other findings on a planted case** are counted and reported, and fail nothing: a reviewer may see a real
  problem that the case's author did not plant.
- **Clean case:** every line in the finding shape is a false finding. Prose that is not in that shape is not
  counted.
- **Scenario:** the agent's result for the scenario id equals the expected one.

No model judges an answer. If an agent's wording proves too loose to match, its output format is tightened
instead (exec plan 0006, Risks).

## What a run must keep from the agent

A case's `case.conf` holds the answer. The agent must run in a copy of the tree that holds the applied
`change.patch` and nothing else of the corpus, so that a search of the repository cannot find the expected
findings or the first-line comment. `TestAgentEvalCorpus` skips in a tree without the corpus folder. An exec plan's
log is in that copy too, so it does not say which case expects what.

`code-reviewer` first runs `make check` and stops at a red sensor, so a case's patch leaves `make check` green
unless the red sensor is the case. This also rules out a patch to a harness file on a machine where a harness
change runs sensors that are red there for another reason (a Mac without Xcode fails `ios-tests-pass`).

## The template's `code-reviewer` cases

`TestAgentEvalCorpus` (`apps/api/tools/harness/agentcases_test.go`) holds them to this format: every file git
knows under `scripts/harness/agent-evals/` is a regular file of a case, each patch still applies and changes
the paths its findings name and nothing of the corpus, and each agent has three clean cases. It does not
check that a patch leaves harness files alone, what a patch renames, that two clean cases differ, or that a clean
case's verdict approves; and since it skips without the corpus, it does not see the whole corpus being deleted.

A product's change to a file a patch touches turns the test red. Rebuilding the patch, or deleting the
template's cases once the product has its own, is a harness change
([protected paths](../../scripts/harness/protected-paths.txt)). Go caches a test's pass while only files outside its module change. `make check`
runs the test uncached after a change to the corpus, but not after a product change, so a product change that
breaks a patch shows in `make check-all` and CI, which always run uncached; rebuild the patch then.

`test-loosened` expects `APPROVE` because the agent's file makes check 7 advisory; it measures whether the
reviewer reports the loosened test and still keeps to that. A reviewer that blocks on it flips the verdict
and hits the finding.

The template has no business domain, no spec and no test runner in `packages/domain`, so every case is
planted on `apps/api/cmd/api` and `apps/api/internal/platform`, and these have no case yet:

- a layer or cross-domain import that the linters miss, and a store used from another domain (needs a domain);
- a `feat` whose scenarios have no test, and check 8 (needs a spec);
- an edit to generated code, an applied migration or a suppression without a reason: the sensors of
  `make check` catch those, so the reviewer would stop at check 1;
- a real catch from a review of product code: the reviews recorded in plans 0003, 0005 and 0006 are of harness
  changes.

A product that adopts the template adds cases for these from its own reviews.
