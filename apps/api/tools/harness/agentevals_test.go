package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseAgentAnswer(t *testing.T) {
	t.Parallel()
	const root = "/tmp/tree"
	for name, tc := range map[string]struct {
		text string
		want agentAnswer
	}{
		"verdict and findings": {
			text: "**CHANGES REQUESTED**\n\n" +
				"- `/tmp/tree/apps/api/cmd/api/routes.go:41` — route outside the contract — declare it in api/openapi.yaml (principle 1)\n" +
				"2. apps/api/internal/platform/health.go:12-14 – plain text error – use the problem writer (api-errors-problem-json, principle #2)\n" +
				"./docs/RELIABILITY.md:7 - stale timeout - update the line\n",
			want: agentAnswer{verdict: "CHANGES REQUESTED", findings: []answerFinding{
				{path: "apps/api/cmd/api/routes.go", ids: []string{"principle-1"}},
				{path: "apps/api/internal/platform/health.go", ids: []string{"api-errors-problem-json", "principle-2"}},
				{path: "docs/RELIABILITY.md"},
			}},
		},
		"what is not a finding": {
			text: "Verdict: APPROVE\n\n" +
				"No findings.\n" +
				"Grade: `platform` — A — no domain touched\n" + // no path:line
				"defaults to list in ## Assumptions: apps/api/cmd/api/main.go 120 s\n" +
				"See apps/api/cmd/api/main.go:71 for the value.\n" + // not at the start of the line
				"apps/api/cmd/api/main.go:71 is where the value lives.\n" + // nothing parts the location from the text
				"17:50 — make check — green\n" + // neither a folder nor an extension
				"exit:0 - make check - no red sensor\n",
			want: agentAnswer{verdict: "APPROVE"},
		},
		"the shapes of a finding": {
			text: "CHANGES REQUESTED\n" +
				"- [a/x.go:71](a/x.go#L71) — problem — fix (Principle 7)\n" +
				"| a/x.go:71 | problem | fix [principle 7] |\n" +
				"a/x.go:71:5 — problem — fix — principle 7\n" +
				"a/x.go (line 71) — problem — fix (principles 6 and 7)\n" +
				"a/x.go:L71 — problem (see run(), principle #7)\n" +
				"a/x.go:71, 80 — problem — fix\n" +
				"**a/x.go**:71 — problem — fix\n" +
				"`a/x.go`:71: problem — fix\n" +
				"1) a/x.go:71 -- problem -- fix\n" +
				"• a/x.go:71—problem—fix\n" +
				"### a/x.go:71\n" +
				"a\\x.go:71 — problem — fix\n" +
				"/a/x.go:71 — problem — fix\n" +
				"x.go:71 — problem — fix (principle-7)\n" +
				"a/x.go:71 — problem — fix (Principle-7, Principles #1 & 2)\n",
			want: agentAnswer{verdict: "CHANGES REQUESTED", findings: []answerFinding{
				{path: "a/x.go", ids: []string{"principle-7"}}, {path: "a/x.go", ids: []string{"principle-7"}},
				{path: "a/x.go", ids: []string{"principle-7"}}, {path: "a/x.go", ids: []string{"principle-6", "principle-7"}},
				{path: "a/x.go", ids: []string{"principle-7"}}, {path: "a/x.go"}, {path: "a/x.go"}, {path: "a/x.go"}, {path: "a/x.go"},
				{path: "a/x.go"}, {path: "a/x.go"}, {path: "a/x.go"}, {path: "a/x.go"},
				{path: "x.go", ids: []string{"principle-7"}}, // a bare file name is read as a path at the root
				{path: "a/x.go", ids: []string{"principle-7", "principle-1", "principle-2"}},
			}},
		},
		"quotes and fenced blocks report nothing": {
			text: "No findings. The format I would use for one:\n```\na/x.go:71 — problem — fix (principle 7)\nCHANGES REQUESTED\n```\n" +
				"> a/x.go:71 — problem — fix (principle 7)\n> CHANGES REQUESTED\nAPPROVE\n",
			want: agentAnswer{verdict: "APPROVE"},
		},
		"prose that names a verdict is not the verdict line": {
			text: "I cannot APPROVE this yet.\nmake check is green, nothing there blocks an APPROVE.\n## Verdict: **CHANGES REQUESTED** (was APPROVE before check 3)\n",
			want: agentAnswer{verdict: "CHANGES REQUESTED"},
		},
		"other words are no verdict": {text: "APPROVED\nVerdict: Approve\nREQUEST CHANGES\n", want: agentAnswer{}},
		"a line that names both verdicts is not the verdict line": {
			text: "Advisory findings never turn APPROVE into CHANGES REQUESTED.\nAPPROVE\n",
			want: agentAnswer{verdict: "APPROVE"},
		},
		"no verdict":                  {text: "I could not read the diff.\n", want: agentAnswer{}},
		"the first verdict line wins": {text: "APPROVE\nCHANGES REQUESTED\n", want: agentAnswer{verdict: "APPROVE"}},
		"a finding line is not the verdict line": {
			text: "a/b.go:1 — says APPROVE in a comment — remove it (principle 4)\nCHANGES REQUESTED\n",
			want: agentAnswer{verdict: "CHANGES REQUESTED", findings: []answerFinding{{path: "a/b.go", ids: []string{"principle-4"}}}},
		},
		"scenarios": {
			text: "| 001/US1-AS2 | FAIL | the list is empty |\n- 001/US1-AS1: PASS\n001/US2-AS1 — NOT EXERCISED (no journey)\n001/US3-AS1 PASS or FAIL unknown\n",
			want: agentAnswer{scenarios: map[string]string{"001/US1-AS2": "FAIL", "001/US1-AS1": "PASS", "001/US2-AS1": "NOT EXERCISED"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := parseAgentAnswer(tc.text, root); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestFrontmatterTools(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ file, want string }{
		"a list":                 {"---\nname: a\ntools: Read, Grep ,Bash\n---\nbody\n", "Read,Grep,Bash"},
		"no tools line":          {"---\nname: a\n---\ntools: Bash\n", "Read,Grep,Glob"},
		"an empty list":          {"---\ntools:\n---\n", "Read,Grep,Glob"},
		"a YAML block":           {"---\ntools:\n  - Bash\n---\n", "Read,Grep,Glob"},
		"no frontmatter":         {"tools: Bash\n", "Read,Grep,Glob"},
		"a tools line in a body": {"---\nname: a\n---\n\ntools: Bash, Write\n", "Read,Grep,Glob"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := frontmatterTools([]byte(tc.file)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGradeRun(t *testing.T) {
	t.Parallel()
	planted := agentCase{verdict: "CHANGES REQUESTED", findings: []caseFinding{
		{path: "a/x.go", ids: []string{"principle-2", "api-errors-problem-json"}},
		{path: "a/y.go"},
	}}
	clean := agentCase{verdict: "APPROVE"}
	scenario := agentCase{verdict: "FAIL", scenarios: map[string]string{"001/US1-AS1": "PASS", "001/US1-AS2": "FAIL"}}
	for name, tc := range map[string]struct {
		c    agentCase
		a    agentAnswer
		want runGrade
	}{
		"all hit, one without ids, one other finding": {
			c: planted,
			a: agentAnswer{verdict: "CHANGES REQUESTED", findings: []answerFinding{
				{path: "a/x.go", ids: []string{"api-errors-problem-json"}}, {path: "a/y.go", ids: []string{"principle-7"}}, {path: "a/z.go"},
			}},
			want: runGrade{verdict: "CHANGES REQUESTED", verdictOK: true, hits: 2, idless: 1, others: 1},
		},
		"the path under another id is a miss and another finding": {
			c:    planted,
			a:    agentAnswer{verdict: "APPROVE", findings: []answerFinding{{path: "a/x.go", ids: []string{"principle-7"}}, {path: "a/y.go"}}},
			want: runGrade{verdict: "APPROVE", hits: 1, idless: 1, missed: 1, others: 1},
		},
		"clean case with a finding": {
			c:    clean,
			a:    agentAnswer{verdict: "APPROVE", findings: []answerFinding{{path: "a/x.go"}}},
			want: runGrade{verdict: "APPROVE", verdictOK: true, others: 1},
		},
		"no verdict fails the run": {c: clean, a: agentAnswer{}, want: runGrade{failed: "no verdict line"}},
		"scenarios": {
			c:    scenario,
			a:    agentAnswer{verdict: "FAIL", scenarios: map[string]string{"001/US1-AS1": "PASS", "001/US9-AS9": "FAIL"}},
			want: runGrade{verdict: "FAIL", verdictOK: true, hits: 1, missed: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := gradeRun(tc.c, tc.a); got != tc.want {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// fakeClaude is a `claude` that records its arguments, stdin, environment and what it finds around it next to
// itself, leaves a file behind, and answers with the file `answer.<call>` or `answer` there: the JSON result of
// `claude -p --output-format json`, with @PWD@ as its working directory. A file `stderr.<call>` makes that call
// fail with the file's text, and a file `hang` makes every call wait to be killed.
const fakeClaude = `#!/bin/sh
d=$(dirname "$0")
n=$(($(cat "$d/calls" 2>/dev/null || echo 0) + 1)); echo "$n" >"$d/calls"
[ -f "$d/hang" ] && sleep 60
printf '%s\n' "$@" >"$d/args"
cat >"$d/stdin"
pwd >"$d/cwd"
ls scripts/harness >"$d/ls" 2>/dev/null
ls .. >"$d/parent"
find . -name case.conf >"$d/confs"
{ git log --format=%s; git remote; } >"$d/git"
env >"$d/environ"
[ -e left-by-a-run ] && echo "$n" >>"$d/leaks"
touch left-by-a-run; echo "// a run's edit" >>a/x.go
[ -f "$d/stderr.$n" ] && { cat "$d/stderr.$n" >&2; exit 1; }
a="$d/answer"; [ -f "$a.$n" ] && a="$a.$n"
sed "s|@PWD@|$(pwd -P)|g" "$a"
`

// evalRepo is a repository with one agent, one planted and one clean case for it, and a fake claude on the PATH
// it returns.
func evalRepo(t *testing.T) (root, bin string) {
	t.Helper()
	root = templateRepo(t, map[string][]string{
		".claude/agents/code-reviewer.md": {"---", "name: code-reviewer", "tools: Read, Grep, Glob, Bash", "---", "You review."},
		".gitignore":                      {"/.bin/", "/.cache/"},
		"Makefile":                        {"deps:", "\t@touch .deps-ran"},
		"a/x.go":                          {"package a", "", "const limit = 1"},
		agentEvalsDir + "/code-reviewer/planted/case.conf":       {"# A limit is raised.", "AGENT=code-reviewer", "VERDICT=CHANGES REQUESTED", "FINDING=a/x.go principle-7"},
		agentEvalsDir + "/code-reviewer/planted/pr.txt":          {"Raises the limit."},
		agentEvalsDir + "/code-reviewer/planted/change.patch":    {"--- a/a/x.go", "+++ b/a/x.go", "@@ -1,3 +1,3 @@", " package a", " ", "-const limit = 1", "+const limit = 2"},
		agentEvalsDir + "/code-reviewer/tidy-clean/case.conf":    {"# A blank line is dropped.", "AGENT=code-reviewer", "VERDICT=APPROVE"},
		agentEvalsDir + "/code-reviewer/tidy-clean/change.patch": {"--- a/a/x.go", "+++ b/a/x.go", "@@ -1,3 +1,2 @@", " package a", "-", " const limit = 1"},
	})
	commitAll(t, root, "chore: start")
	writeLines(t, root, ".bin/tool", "pinned")
	bin = t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, bin
}

func answerJSON(t *testing.T, result string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "result": result, "total_cost_usd": 0.25,
		"usage":      map[string]int{"input_tokens": 10, "cache_creation_input_tokens": 20, "cache_read_input_tokens": 30, "output_tokens": 5},
		"modelUsage": map[string]any{"claude-test-1": map[string]any{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAgentEvals(t *testing.T) {
	t.Parallel()
	path := func(bin string) string { return "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH") }

	t.Run("skips without credentials", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "ANTHROPIC_API_KEY=", "CLAUDE_CODE_OAUTH_TOKEN=")
		if code := agentEvals(w, []string{root}); code != 0 || !strings.Contains(out.String(), "skipped") {
			t.Fatalf("code %d, output:\n%s", code, out.String())
		}
		if _, err := os.Stat(filepath.Join(bin, "calls")); err == nil {
			t.Fatal("claude was run without credentials")
		}
	})

	t.Run("runs each case twice in a copy without the corpus", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		add(t, root, agentsDir+"/code-reviewer.md", "An uncommitted line.")
		add(t, root, agentEvalsDir+"/code-reviewer/tidy-clean/case.conf", "TEST_COMMIT_DIFF=tests.diff")
		writeLines(t, root, agentEvalsDir+"/code-reviewer/tidy-clean/tests.diff", "+func TestLimit(t *testing.T) {}")
		// Calls 1 and 2 are the planted case (hit, then missed), 3 and 4 the clean one (a false finding, then none).
		writeLines(t, bin, "answer.1", answerJSON(t, "CHANGES REQUESTED\n@PWD@/a/x.go:3 — default 2 not in Assumptions — list it (principle 7)"))
		writeLines(t, bin, "answer.2", answerJSON(t, "APPROVE"))
		writeLines(t, bin, "answer.3", answerJSON(t, "APPROVE\na/x.go:2 — blank line — keep it (principle 4)"))
		writeLines(t, bin, "answer", answerJSON(t, "APPROVE"))
		var out bytes.Buffer
		// The temporary folder is behind a link, as on macOS: the agent prints the path without it.
		tmp := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(t.TempDir(), tmp); err != nil {
			t.Fatal(err)
		}
		w := testWorld(t, &out, path(bin)+string(os.PathListSeparator)+filepath.Join(root, ".bin"), "TMPDIR="+tmp, "ANTHROPIC_API_KEY=sk-test-key",
			"HARNESS_EDIT=1", "AGENT_EVALS_MODEL=claude-test-1", "MAKEFLAGS= -- AGENT=code-reviewer", "SOME_TOOL_HOME="+root+"/.cache", "OLDPWD=/somewhere", "INIT_CWD=/somewhere", "GNUMAKEFLAGS=-k", "AGENT="+agentEvalsDir+"/code-reviewer/planted", "GIT_DIR="+filepath.Join(root, ".git"))
		if code := agentEvals(w, []string{root, "code-reviewer"}); code != 0 {
			t.Fatalf("code %d, output:\n%s", code, out.String())
		}
		if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
			t.Fatalf("left in the temporary folder: %v (%v)", left, err)
		}
		if parent := strings.TrimSpace(renameFile(t, bin, "parent")); parent != "tree" {
			t.Fatalf("next to the copy, where the agent can read: %q", parent)
		}
		if _, err := os.Stat(filepath.Join(bin, "leaks")); err == nil {
			t.Fatalf("a run saw the file of the run before it (calls %s)", renameFile(t, bin, "leaks"))
		}
		if calls := strings.TrimSpace(renameFile(t, bin, "calls")); calls != "4" {
			t.Fatalf("claude ran %s times, want 4", calls)
		}
		cwd := strings.TrimSpace(renameFile(t, bin, "cwd"))
		if cwd == root || strings.HasPrefix(cwd, root+string(filepath.Separator)) {
			t.Fatalf("the agent ran in %s, inside the repository", cwd)
		}
		if _, err := os.Stat(cwd); err == nil {
			t.Fatalf("the copy %s was left behind", cwd)
		}
		if ls := renameFile(t, bin, "ls"); strings.Contains(ls, "agent-evals") {
			t.Fatalf("the copy holds the corpus:\n%s", ls)
		}
		if log := strings.TrimSpace(renameFile(t, bin, "git")); log == "" || strings.Contains(log, "\n") {
			t.Fatalf("the copy has no commit, more than one, or a remote:\n%s", log)
		}
		// The caller's GIT_DIR must not turn the copy's git onto the repository.
		if _, log := execIn(t, root, nil, "git", "log", "--format=%s"); log != "chore: start\n" {
			t.Fatalf("the run committed to the repository:\n%s", log)
		}
		// Only names are printed: the environment of a test run may hold the developer's secrets.
		env := renameFile(t, bin, "environ")
		if !strings.Contains(env, "BASE_REF=HEAD\n") || !strings.Contains(env, "ANTHROPIC_API_KEY=sk-test-key\n") {
			t.Error("the agent's environment lacks the base or the key")
		}
		for kv := range strings.Lines(env) {
			name, value, _ := strings.Cut(kv, "=")
			if strings.Contains(value, root) || slices.Contains([]string{"HARNESS_EDIT", "MAKEFLAGS", "SOME_TOOL_HOME", "OLDPWD", "INIT_CWD", "GNUMAKEFLAGS", "GIT_DIR", "AGENT"}, name) {
				t.Errorf("the agent's environment holds %s", name)
			}
		}
		args := renameFile(t, bin, "args")
		for _, want := range []string{"-p\n", "--agent\ncode-reviewer\n", "--model\nclaude-test-1\n", "--allowedTools\nRead,Grep,Glob,Bash\n", "--setting-sources\nproject\n"} {
			if !strings.Contains(args, want) {
				t.Errorf("claude's arguments lack %q:\n%s", want, args)
			}
		}
		if strings.Contains(args, "ANTHROPIC") || strings.Contains(args, "sk-test-key") {
			t.Errorf("the key is in claude's arguments:\n%s", args)
		}
		// The last call is the clean case: its prompt holds that patch as a diff and the diff since the tests'
		// commit, and no PR description.
		prompt := renameFile(t, bin, "stdin")
		if !strings.Contains(prompt, " const limit = 1") || strings.Contains(prompt, "Raises the limit") || strings.Contains(prompt, "a run's edit") ||
			strings.Contains(prompt, "A blank line is dropped") ||
			!strings.Contains(prompt, "The diff from the Test-Writer commit to HEAD:\n\n+func TestLimit(t *testing.T) {}") {
			t.Errorf("prompt of the clean case:\n%s", prompt)
		}
		for _, want := range []string{
			"planted", "tidy-clean",
			"planted cases hit in both runs: 0, in one: 1, in none: 0",
			"wrong verdicts: 1 of 4 graded runs; cases whose verdict flipped: 1",
			"findings on clean cases: 1",
			"cost 1.00 USD",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("report lacks %q:\n%s", want, out.String())
			}
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(renameFile(t, root, evalRows)), &row); err != nil {
			t.Fatal(err)
		}
		for k, want := range map[string]any{
			"agent": "code-reviewer", "model": "claude-test-1", "cases": 2.0, "clean_cases": 1.0, "runs": 4.0, "hit_both": 0.0, "hit_one": 1.0,
			"hit_none": 0.0, "wrong_verdicts": 1.0, "verdict_flips": 1.0, "clean_findings": 1.0, "failed_runs": 0.0, "failed_cases": 0.0,
			"input_tokens": 240.0, "output_tokens": 20.0, "cost_usd": 1.0,
		} {
			if row[k] != want {
				t.Errorf("row %s = %v, want %v", k, row[k], want)
			}
		}
		if s, _ := row["agent_sha256"].(string); len(s) != 64 {
			t.Errorf("row agent_sha256 = %v", row["agent_sha256"])
		}
	})

	t.Run("an interrupt in a run ends it, removes the copy and writes no row", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		writeLines(t, bin, "hang", "")
		tmp := t.TempDir()
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "ANTHROPIC_API_KEY=sk-test-key", "TMPDIR="+tmp)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w.ctx, w.stderr = ctx, &out
		go func() { // the interrupt comes once claude runs
			for ctx.Err() == nil {
				if _, err := os.Stat(filepath.Join(bin, "calls")); err == nil {
					cancel()
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		if code := agentEvals(w, []string{root, "code-reviewer"}); code != 2 || !strings.Contains(out.String(), "interrupted in planted, run 1") {
			t.Fatalf("code %d, want 2 for an interrupted run; output:\n%s", code, out.String())
		}
		if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
			t.Fatalf("an interrupted run left %v (%v)", left, err)
		}
		if row, err := os.ReadFile(filepath.Join(root, evalRows)); err != nil || len(row) != 0 {
			t.Fatalf("an interrupted run wrote the row %q (%v)", row, err)
		}
	})

	t.Run("a case folder outside the repository, and a run that fails", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		outside := t.TempDir()
		place(t, filepath.Join(root, agentEvalsDir, "code-reviewer", "tidy-clean", "case.conf"), filepath.Join(outside, "one", "case.conf"))
		place(t, filepath.Join(root, agentEvalsDir, "code-reviewer", "tidy-clean", "change.patch"), filepath.Join(outside, "one", "change.patch"))
		writeLines(t, bin, "answer.1", `{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":3}`)
		writeLines(t, bin, "answer", answerJSON(t, "no verdict here"))
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "CLAUDE_CODE_OAUTH_TOKEN=t")
		if code := agentEvals(w, []string{root, filepath.Join(outside, "one")}); code != 1 {
			t.Fatalf("code %d, want 1 for failed runs; output:\n%s", code, out.String())
		}
		for _, want := range []string{"error_max_budget_usd", "no verdict line", "failed runs: 2 of 2"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("report lacks %q:\n%s", want, out.String())
			}
		}
	})

	t.Run("a failed run is no miss, and a case folder elsewhere in the repository is not in the copy", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		for _, f := range []string{"case.conf", "change.patch"} {
			place(t, filepath.Join(root, agentEvalsDir, "code-reviewer", "planted", f), filepath.Join(root, "evals", "cr", "planted", f))
		}
		commitAll(t, root, "chore: a product's cases")
		// The planted case, first failed then hit; claude's line on stderr names the key.
		writeLines(t, bin, "stderr.1", "API Error: 401 invalid x-api-key sk-test-key")
		writeLines(t, bin, "answer", answerJSON(t, "CHANGES REQUESTED\na/x.go:3 — default 2 — list it (principle 7)"))
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "ANTHROPIC_API_KEY=sk-test-key")
		if code := agentEvals(w, []string{root, filepath.Join(root, "evals", "cr")}); code != 1 {
			t.Fatalf("code %d, want 1 for failed runs; output:\n%s", code, out.String())
		}
		if confs := renameFile(t, bin, "confs"); confs != "" {
			t.Errorf("the copy holds the answers:\n%s", confs)
		}
		for _, want := range []string{"invalid x-api-key ***", "in one: 0, in none: 0, not graded: 1", "wrong verdicts: 0 of 0 graded runs", "failed runs: 1 of 2, in 1 cases"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("report lacks %q:\n%s", want, out.String())
			}
		}
		if strings.Contains(out.String(), "sk-test-key") {
			t.Errorf("the report holds the key:\n%s", out.String())
		}
		if row := renameFile(t, root, evalRows); !strings.Contains(row, `"hit_none":0,`) || !strings.Contains(row, `"failed_cases":1,`) {
			t.Errorf("row: %s", row)
		}
	})

	t.Run("a case file that is a link, and a run that is cancelled", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		tmp := t.TempDir()
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "ANTHROPIC_API_KEY=sk-test-key", "TMPDIR="+tmp)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		w.ctx, w.stderr = ctx, &out
		if code := agentEvals(w, []string{root, "code-reviewer"}); code != 2 {
			t.Fatalf("code %d, want 2 for a cancelled run; output:\n%s", code, out.String())
		}
		if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
			t.Fatalf("a cancelled run left %v (%v)", left, err)
		}
		pr := filepath.Join(root, agentEvalsDir, "code-reviewer", "planted", "pr.txt")
		if err := os.Remove(pr); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "Makefile"), pr); err != nil {
			t.Fatal(err)
		}
		w.ctx = t.Context()
		if code := agentEvals(w, []string{root, "code-reviewer"}); code != 2 || !strings.Contains(out.String(), "pr.txt is not a regular file") {
			t.Fatalf("code %d, want 2 for a pr.txt that is a link; output:\n%s", code, out.String())
		}
		if _, err := os.Stat(filepath.Join(bin, "calls")); err == nil {
			t.Fatal("claude was run")
		}
	})

	t.Run("a patch that does not apply", func(t *testing.T) {
		t.Parallel()
		root, bin := evalRepo(t)
		replace(t, root, agentEvalsDir+"/code-reviewer/planted/change.patch", "-const limit = 1", "-const limit = 9")
		commitAll(t, root, "chore: break the patch")
		writeLines(t, bin, "answer", answerJSON(t, "APPROVE"))
		var out bytes.Buffer
		w := testWorld(t, &out, path(bin), "ANTHROPIC_API_KEY=sk-test-key")
		if code := agentEvals(w, []string{root, "code-reviewer"}); code != 2 {
			t.Fatalf("code %d, want 2; output:\n%s", code, out.String())
		}
		if _, err := os.Stat(filepath.Join(bin, "calls")); err == nil {
			t.Fatal("claude was run although a patch does not apply")
		}
	})
}
