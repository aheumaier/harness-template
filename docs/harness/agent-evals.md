# Agent eval cases

An agent's verdict is advisory and measured ([ADR 0046](../adr/0046-agent-verdicts-are-advisory-and-measured.md)).
The measure is a set of cases with a known answer: changes that hold one planted defect, and clean changes on
which the agent should report nothing. This file says what a case is and how `make agent-evals` runs and
grades the cases ([exec plan 0006](../exec-plans/active/0006-anthropic-harness-gaps.md), tasks E1 and E2).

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

- **Verdict:** the agent's verdict line equals `VERDICT`. The verdict line is the first line that begins with a
  verdict word, after a list marker, a heading, bold or `Verdict:`. A sentence that only names a verdict
  ("nothing blocks an APPROVE") is not one, and neither is `APPROVED`.
- **Finding:** `code-reviewer` prints `path:line — problem — fix (rule id or principle #)`. A finding line is
  any line that begins with a file and a line number, followed by a dash, a colon, a table bar or nothing:
  also `path:71:5`, `path (line 71)`, a Markdown link, a table row, and a line with fewer than three parts.
  A file has a folder or an extension, so `17:50 — make check — green` is none. A `FINDING` is hit when a
  finding line names its path and, where the case lists ids, one of them anywhere after the line number:
  `principle-7` matches `principle 7`, `Principle-7` and `principles 6 and 7`, a rule id matches itself.
  The line number is never compared: a correct finding may point at any line of the defect. Reviewers print
  absolute paths, so the grader strips the root of the tree the agent ran in; a bare file name is read as a
  path at the root.
- **Quotes and fenced blocks** are skipped: they show a format or cite a line, they do not report.
- **A `FINDING` without ids** is hit by any finding on its path, also one about something else in that file.
  This is weaker than ADR 0046's hit (the defect's file and behaviour), so a run reports such hits apart.
- **Other findings on a planted case** are counted and reported, and fail nothing: a reviewer may see a real
  problem that the case's author did not plant.
- **Clean case:** every finding line is a false finding, also one that says "nothing to list here". Prose that
  does not begin with a file and a line number is not counted.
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

## Running the cases

`make agent-evals` runs every case of the corpus twice and prints a report per agent. It calls a model for each
run, so it needs the network and `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN` in the environment, and it
costs money: in ADR 0046's trial a `code-reviewer` run cost 1.06 USD on average, so the template's nine cases
cost about 20 USD. It is in neither `make check` nor `make check-all`, and without a key it prints that it
skipped and exits 0.

| Call | Runs |
|------|------|
| `make agent-evals` | every case in `scripts/harness/agent-evals/` |
| `make agent-evals AGENT=code-reviewer` | that agent's cases |
| `make agent-evals AGENT=path/to/folder` | the case in that folder, or the cases in its subfolders; the folder may be outside the repository |
| `make agent-evals MODEL=<model id>` | the agent on that model instead of its own |

An `AGENT` or `MODEL` that the calling shell exports counts as if it were given on the command line; the report
and the row name the model.

What a run does (`.bin/harness agent-evals`, `apps/api/tools/harness/agentevals.go`):

- **The copy.** It puts the files of `HEAD` into a temporary folder as a repository of its own, without
  history or remote, and each agent's file as it is in the working tree (so an uncommitted edit of an agent is
  what runs), deletes the corpus and the case folders that run, and commits. `.bin/` is copied and
  `make deps` installs the JS dependencies, without the key in its environment. Every patch must apply to the
  copy before the first model call. The folder is removed at the end, also after Ctrl-C, which ends the run in
  hand, prints what the agent's finished runs cost (a killed run reports no cost, so it is not counted) and
  writes no row.
- **A run.** Before each run the copy is put back to its commit (`git reset --hard`, `git clean -fd`) and the
  patch applied; `claude -p --agent <agent>` then runs in the copy with `BASE_REF=HEAD`, so `make check` there
  sees the patch as the only change. The prompt holds `git diff HEAD`, `pr.txt` and the `TEST_COMMIT_DIFF`
  file, and nothing of `case.conf`. The agent gets the tools on the `tools:` line of its file's frontmatter
  (`Read,Grep,Glob` when the line is missing, empty or a YAML block), the project's settings and hooks and not
  the user's (`--setting-sources project`). Its environment is the caller's without `HARNESS_EDIT`, without
  what `make` passes down, without the caller's working directory (`PWD`, `OLDPWD`, `INIT_CWD`) and git's
  `GIT_DIR` family, and without any variable that names the repository or a case folder; a `PATH` entry in
  the repository becomes the copy's. A run ends after 15 minutes or 3 USD.
- **The report.** Per agent: planted cases hit in both runs, in one and in none (a case is hit when every
  `FINDING` and `SCENARIO` is) and those not graded because a run failed; hits of a `FINDING` without ids;
  wrong verdicts and cases whose verdict differs between the two runs; findings on clean cases; other findings
  on planted cases; failed runs and the cases they are in; tokens (input includes cache reads and writes), the
  cost Claude Code reports, and seconds.
- **The row.** The same numbers go as one JSON line to `.cache/harness/agent-evals.jsonl`, with the commit, the
  model and the SHA-256 of the agent's file, so that two rows say whether they ran the same agent.
- **A failed run** is one without a result or without a verdict line: a timeout, a spent budget, an API error.
  It is counted apart and never as a miss: its case adds to the failed counts only, so every other number
  (hits, wrong verdicts, flips, findings) is of cases with two answers. The command then exits 1. It exits 2
  when it cannot run or is interrupted: no `claude` on the `PATH`, a case that does not parse, a patch that
  does not apply, a row file that cannot be written.

Limits:

- The verdict line is found by the words `APPROVE` and `CHANGES REQUESTED`. An agent with other verdicts needs
  its words added before its cases can run (E3).
- A finding line is credited by its path and id, not by what it says: a line about a typo that ends with
  "unrelated to principle 7" hits a `FINDING` on that file. Only a judge that reads could tell.
- A file at the root without an extension (`Makefile:243`) is not read as a file, so a finding on it is never
  counted; a case cannot plant a defect there yet.
- "Findings on clean cases" also counts a `SCENARIO` result that a clean case expects and the answer lacks.
- The grader has run on written answers only, not yet on a model's (exec plan 0006, E2).
- The copy keeps what the commit holds, so a guide or plan that says what a case expects gives the answer
  away; and nothing but the agent's tools and hooks keeps it from reading outside the copy. What git ignores
  (`node_modules`, caches) stays from one run to the next.
- The copy has no `.env.local` and no database, so an agent that needs the running app (`app-evaluator`)
  cannot run in it yet.
- An agent whose file lists `Bash` gets it without a prompt. `code-reviewer`'s own hook holds it to
  `make check`; an agent without such a hook is held only by the project's hooks, and the key is in the
  environment of what it runs. Run such an agent's cases only on a machine and key you would give that agent.
- Cases run one after the other; nine cases take about as long as eighteen reviews.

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

The template has no business domain, no spec and no test in `packages/domain`, so every case is
planted on `apps/api/cmd/api` and `apps/api/internal/platform`. A patch keeps away from the lines
`make new-domain` writes next to (`routes.go`'s imports and its `harness:domain-routes` marker): CI's generator
probe runs `make check` after `make new-domain`, and a patch whose context those lines break fails the test there.
README (b) step 3 does not copy the cases into an adopted repo, whose files they do not apply to.

These have no case yet:

- a layer or cross-domain import that the linters miss, and a store used from another domain (needs a domain);
- a `feat` whose scenarios have no test, and check 8 (needs a spec);
- an edit to generated code, an applied migration or a suppression without a reason: the sensors of
  `make check` catch those, so the reviewer would stop at check 1;
- a real catch from a review of product code: the reviews recorded in plans 0003, 0005 and 0006 are of harness
  changes.

A product that adopts the template adds cases for these from its own reviews.
