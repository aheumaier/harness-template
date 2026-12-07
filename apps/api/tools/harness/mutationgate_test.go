package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// harness mutation-gate: mutants on the lines a change adds (rule test-mutants-killed, ADR 0051), on the fake
// gremlins and pnpm of mutation_test.go.

// gateFake is mutFake with BASE_REF at a commit where a.go has seven lines and, in the working tree, its line 3
// changed, App.tsx rewritten and packages/domain (no tests) changed: the fake gremlins reports a survivor on a.go
// lines 3 and 4, and the fake Stryker a survivor on App.tsx line 7 and a killed mutant on line 8.
func gateFake(t *testing.T) (root, dir string, env []string) {
	t.Helper()
	root, dir, env = mutFake(t)
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 1", "var y = 2", "", "", "")
	commitAt(t, root, mutNew, "base")
	gitT(t, root, "branch", "-q", "base")
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 3", "var y = 2", "", "", "")
	writeLines(t, root, "apps/web/src/App.tsx", "1", "2", "3", "4", "5", "6", "7", "8")
	writeLines(t, root, "packages/domain/src/index.ts", "y")
	gremlinsJSON(t, dir, "a.go", `{"type":"INCREMENT_DECREMENT","status":"LIVED","line":3,"column":9}`,
		`{"type":"INCREMENT_DECREMENT","status":"LIVED","line":4,"column":9}`)
	return root, dir, append(env, "BASE_REF=base")
}

// gremlinsJSON is the fake gremlins' report: the mutations of internal/a/<file>.
func gremlinsJSON(t *testing.T, dir, file string, mutations ...string) {
	t.Helper()
	writeLines(t, dir, "gremlins.json", `{"files":[{"file_name":"internal/a/`+file+`","mutations":[`+strings.Join(mutations, ",")+`]}]}`)
}

func runGate(t *testing.T, env []string, code int, want []string, root string) string {
	t.Helper()
	return wantRun(t, env, code, want, "mutation-gate", root)
}

func TestMutationGate(t *testing.T) {
	t.Parallel()
	root, dir, env := gateFake(t)
	out := runGate(t, env, 1, []string{
		"apps/api/internal/a/a.go:3: a INCREMENT_DECREMENT mutant survived: a test runs this line, but none fails when it changes.",
		"Reproduce: make mutation-gate [test-mutants-killed]",
		"apps/web/src/App.tsx:7: a ConditionalExpression mutant survived",
		"notice: mutation-gate: on added lines, 0 mutants timed out (counted as killed); not judged: 0 mutants in Go packages without unit tests, 0 Go files whose directory does not end in their package name (gremlins cannot find their tests), 1 files in workspaces without tests",
	}, root)
	// Line 4 did not change: its survivor is not the change's.
	if strings.Contains(out, "a.go:4:") {
		t.Errorf("a survivor on an unchanged line is a finding:\n%s", out)
	}
	// gremlins mutates the added lines only: --diff with the merge base, its PATH led by gremlinsGit's git.
	base, err := testWorld(t, nil).git(root, "rev-parse", "base")
	if err != nil {
		t.Fatal(err)
	}
	if args := readT(t, filepath.Join(dir, "gremlins.args")); !strings.Contains(args, "--diff\n"+strings.TrimSpace(string(base))+"\n") {
		t.Errorf("gremlins args lack --diff %s: %q", base, args)
	}
	git := filepath.Join(root, mutationGateDir, "gremlins-git")
	path, _ := lookupIn(testEnv(env...))("PATH")
	if got, want := readT(t, filepath.Join(dir, "gremlins.args.path")), git+string(filepath.ListSeparator)+path; got != want {
		t.Errorf("gremlins PATH: %q, want %q", got, want)
	}
	// Stryker mutates the added lines only, incrementally, its file kept in the gate's directory.
	want := "--mutate src/App.tsx:1-8 --reporters json --cleanTempDir always --logLevel info --incremental --incrementalFile " +
		filepath.Join(root, mutationGateDir, "incremental", "apps_web.json")
	if got := readT(t, filepath.Join(dir, "pnpm.args")); !strings.Contains(got, want) {
		t.Errorf("pnpm args lack %q: %q", want, got)
	}
}

func TestMutationGateEquivalent(t *testing.T) {
	t.Parallel()
	// An equivalent mutant's line says why; a reason for another rule does not count.
	root, _, env := gateFake(t)
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 3 // reason: x never changes (rule: test-mutants-killed)", "var y = 2", "", "", "")
	writeLines(t, root, "apps/web/src/App.tsx", "1", "2", "3", "4", "5", "6", "7 // reason: style (rule: web-lint)", "8")
	if out := runGate(t, env, 1, []string{"App.tsx:7: a ConditionalExpression"}, root); strings.Contains(out, "a.go:3:") {
		t.Errorf("an equivalent mutant with its reason is a finding:\n%s", out)
	}
}

func TestMutationGateMovedLines(t *testing.T) {
	t.Parallel()
	// Lines moved or re-indented within a file are not added: here nothing is, so nothing is mutated.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "\tvar y = 2", "var x = 1", "", "", "")
	runGate(t, env, 0, nil, root)
	if got := readT(t, filepath.Join(root, mutationGateDir, "mutants.tsv")); got != "" {
		t.Errorf("mutants of moved lines: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "gremlins.args")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gremlins ran on moved lines (%v)", err)
	}

	// One removed line excuses one added copy, not every copy.
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var y = 2", "var x = 1", "var x = 1", "", "")
	gremlinsJSON(t, dir, "a.go", `{"type":"INCREMENT_DECREMENT","status":"LIVED","line":3,"column":9}`,
		`{"type":"INCREMENT_DECREMENT","status":"LIVED","line":4,"column":9}`,
		`{"type":"INCREMENT_DECREMENT","status":"LIVED","line":5,"column":9}`)
	if out := runGate(t, env, 1, nil, root); strings.Count(out, "mutant survived") != 1 {
		t.Errorf("want one survivor on the copied line, got:\n%s", out)
	}
}

func TestMutationGateNotCovered(t *testing.T) {
	t.Parallel()
	// No test runs an added line: a finding in a unit-tested package, a notice in one without unit tests.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 3", "var y = 2", "", "", "")
	writeLines(t, root, "apps/api/internal/a/c.go", "package a", "var z = 1")
	gremlinsJSON(t, dir, "a.go", `{"type":"ARITHMETIC_BASE","status":"NOT COVERED","line":3,"column":9},`+
		`{"type":"ARITHMETIC_BASE","status":"TIMED OUT","line":3,"column":11}`)
	runGate(t, env, 1, []string{"apps/api/internal/a/a.go:3: a ARITHMETIC_BASE mutant is never tested: no test runs this line.",
		"on added lines, 1 mutants timed out"}, root)

	gitT(t, root, "rm", "-q", "apps/api/internal/a/a_test.go")
	runGate(t, env, 0, []string{"1 mutants in Go packages without unit tests"}, root)
}

func TestMutationGateUntrackedFile(t *testing.T) {
	t.Parallel()
	// An untracked file is new in full.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/api/internal/a/c.go", "package a", "var z = 1")
	gremlinsJSON(t, dir, "c.go", `{"type":"INCREMENT_DECREMENT","status":"LIVED","line":2,"column":9}`)
	runGate(t, env, 1, []string{"apps/api/internal/a/c.go:2: a INCREMENT_DECREMENT mutant survived"}, root)
	// git diff leaves it out: gremlins' --diff would skip its every mutant, so its module is mutated in full.
	if args := readT(t, filepath.Join(dir, "gremlins.args")); strings.Contains(args, "--diff") {
		t.Errorf("gremlins runs with --diff on an untracked file: %q", args)
	}
	if path := readT(t, filepath.Join(dir, "gremlins.args.path")); strings.HasPrefix(path, filepath.Join(root, mutationGateDir)) {
		t.Errorf("gremlins runs with its git on an untracked file: %q", path)
	}
}

func TestMutationGateSkipped(t *testing.T) {
	t.Parallel()
	// A mutant gremlins skipped on an unchanged line passes; one on an added line means its diff and the gate's
	// disagree: it cannot measure.
	root, dir, env := gateFake(t)
	gremlinsJSON(t, dir, "a.go", `{"type":"INCREMENT_DECREMENT","status":"SKIPPED","line":4,"column":9}`)
	if out := runGate(t, env, 1, nil, root); strings.Contains(out, "a.go") {
		t.Errorf("a skipped mutant on an unchanged line is a finding:\n%s", out)
	}
	gremlinsJSON(t, dir, "a.go", `{"type":"INCREMENT_DECREMENT","status":"SKIPPED","line":3,"column":9}`)
	runGate(t, env, 2, []string{"gremlins skipped a INCREMENT_DECREMENT mutant on the added line apps/api/internal/a/a.go:3"}, root)
}

func TestMutationGateCannotMeasure(t *testing.T) {
	t.Parallel()
	root, _, env := gateFake(t)
	// Failing tests: it cannot measure, exit 2, not a finding.
	runGate(t, append(env, "FAKE_GREMLINS_FAIL=1"), 2, []string{"harness mutation-gate: gremlins failed in apps/api"}, root)
	runGate(t, append(env, "BASE_REF=nothere"), 2, []string{"nothere"}, root)
	wantRun(t, env, exitUsage, nil, "mutation-gate")
	wantRun(t, env, exitUsage, nil, "mutation-gate", root, root)
}

func TestMutationGateRenamedFile(t *testing.T) {
	t.Parallel()
	// A renamed file's lines, or lines moved to another file of the package, are not added.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	if err := os.Rename(filepath.Join(root, "apps/api/internal/a/a.go"), filepath.Join(root, "apps/api/internal/a/c.go")); err != nil {
		t.Fatal(err)
	}
	gremlinsJSON(t, dir, "c.go", `{"type":"INCREMENT_DECREMENT","status":"LIVED","line":3,"column":9}`)
	runGate(t, env, 0, nil, root)
	gitT(t, root, "add", "-A") // git mv alike
	runGate(t, env, 0, nil, root)
}

func TestMutationGateRemovedElsewhere(t *testing.T) {
	t.Parallel()
	// A line removed from a test, generated code (kept or deleted), a nested module or another package does not
	// excuse the same line added to a.go: only the mutable source of a.go's own package does.
	root, _, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	gen := "// Code generated by oapi-codegen. DO NOT EDIT."
	writeLines(t, root, "apps/api/internal/a/a_test.go", "package a", "var x = 3")
	writeLines(t, root, "apps/api/internal/a/api.gen.go", gen, "package a", "var x = 3")
	writeLines(t, root, "apps/api/internal/a/old.gen.go", gen, "package a", "var x = 3")
	writeLines(t, root, "apps/api/tools/x/go.mod", "module example.com/x")
	writeLines(t, root, "apps/api/tools/x/x.go", "package x", "var x = 3")
	writeLines(t, root, "packages/domain/src/old.ts", "var x = 3")
	commitAt(t, root, mutNew, "elsewhere")
	gitT(t, root, "branch", "-q", "-f", "base")
	writeLines(t, root, "apps/api/internal/a/a_test.go", "package a")
	writeLines(t, root, "apps/api/internal/a/api.gen.go", gen, "package a")
	writeLines(t, root, "apps/api/tools/x/x.go", "package x")
	for _, f := range []string{"apps/api/internal/a/old.gen.go", "packages/domain/src/old.ts"} {
		if err := os.Remove(filepath.Join(root, f)); err != nil {
			t.Fatal(err)
		}
	}
	writeLines(t, root, "packages/domain/src/index.ts", "y", "z") // its package in the change, so diffed
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 3", "var y = 2", "", "", "")
	runGate(t, env, 1, []string{"apps/api/internal/a/a.go:3: a INCREMENT_DECREMENT mutant survived"}, root)
}

func TestMutationGateForeignPackageName(t *testing.T) {
	t.Parallel()
	// gremlins would run another package's tests for a.go and read their failure as a kill: a.go is not mutated.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/api/internal/a/a.go", "package other", "", "var x = 3", "var y = 2", "", "", "")
	runGate(t, env, 0, []string{"1 Go files whose directory does not end in their package name"}, root)
	if _, err := os.Stat(filepath.Join(dir, "gremlins.args")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gremlins ran on a file whose tests it cannot find (%v)", err)
	}
}

func TestGremlinsTestsOwn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for f, tt := range map[string]struct {
		pkg string
		own bool
	}{
		"apps/api/main.go":                {"main", true},
		"apps/api/cmd/api/main.go":        {"main", false},
		"apps/api/internal/data/d.go":     {"a", true}, // gremlins matches the path's suffix, not its last element
		"apps/api/internal/x/store/s.go":  {"x", false},
		"apps/api/internal/x/store/s2.go": {"store", true},
		"apps/api/internal/x/store/s3.go": {"other", false},
	} {
		writeLines(t, root, f, "// x", "package "+tt.pkg+" // y")
		if got, err := gremlinsTestsOwn(root, "apps/api/", f); err != nil || got != tt.own {
			t.Errorf("gremlinsTestsOwn(%s, package %s) = %v, %v; want %v", f, tt.pkg, got, err, tt.own)
		}
	}
}

func TestMutationGateMutationScript(t *testing.T) {
	t.Parallel()
	// The harness reads Stryker's report: any other mutation script could write one of its own.
	root, _, env := gateFake(t)
	writeLines(t, root, "apps/web/package.json", `{"scripts":{"test":"vitest run","mutation":"stryker run && true"}}`)
	runGate(t, env, 2, []string{"apps/web/package.json's mutation script must be exactly `stryker run`"}, root)
	// pnpm runs a postmutation script after it, which could rewrite the report.
	writeLines(t, root, "apps/web/package.json", `{"scripts":{"test":"vitest run","mutation":"stryker run","postmutation":"node post.cjs"}}`)
	runGate(t, env, 2, []string{"apps/web/package.json has a premutation or postmutation script"}, root)
}

func TestMutationGateFileNotRead(t *testing.T) {
	t.Parallel()
	// A file Stryker does not read (under node_modules/) is in no report: no mutant would pass as no finding.
	root, _, env := gateFake(t)
	runGate(t, append(env, `FAKE_PNPM_OUT=WARN Glob pattern "src/node_modules/m.ts:1-6" did not result in any files.`), 2,
		[]string{"Stryker did not read src/node_modules/m.ts:1-6 in apps/web"}, root)
}

func TestMutationGateIgnored(t *testing.T) {
	t.Parallel()
	// Stryker's disable comment is a suppression without a reason.
	root, dir, env := gateFake(t)
	writeLines(t, dir, "stryker.json", `{"schemaVersion":"1","thresholds":{"high":80,"low":60},"files":{"src/App.tsx":{"language":"typescript","source":"","mutants":[`,
		`{"id":"1","mutatorName":"ConditionalExpression","status":"Ignored","location":{"start":{"line":7,"column":7},"end":{"line":7,"column":9}}}]}}}`)
	runGate(t, env, 1, []string{"apps/web/src/App.tsx:7: a ConditionalExpression mutant is ignored"}, root)
}

func TestMutationGateGoOnlyNeedsNoPnpm(t *testing.T) {
	t.Parallel()
	// A Go-only change (or a STACK without web) needs gremlins, not pnpm or node.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/api/internal/a/a.go", "package a", "", "var x = 3", "var y = 2", "", "", "")
	if err := os.Remove(filepath.Join(dir, "bin", "pnpm")); err != nil {
		t.Fatal(err)
	}
	env[0] = "PATH=" + filepath.Join(dir, "bin") + string(os.PathListSeparator) + gitOnly(t)
	runGate(t, env, 1, []string{"apps/api/internal/a/a.go:3: a INCREMENT_DECREMENT mutant survived"}, root)
	// A changed workspace file does need them.
	writeLines(t, root, "apps/web/src/App.tsx", "y")
	runGate(t, env, 2, []string{"pnpm not found: run make setup"}, root)
}

func TestMutationGateLineRanges(t *testing.T) {
	t.Parallel()
	// Stryker gets each run of added lines as its own range.
	root, dir, env := gateFake(t)
	gitT(t, root, "checkout", "-q", "--", ".")
	writeLines(t, root, "apps/web/src/App.tsx", "1", "2", "3", "4", "5", "6")
	commitAt(t, root, mutNew, "six lines")
	gitT(t, root, "branch", "-q", "-f", "base")
	writeLines(t, root, "apps/web/src/App.tsx", "1", "two", "3", "4", "five", "six")
	runGate(t, env, 0, nil, root)
	if got, want := readT(t, filepath.Join(dir, "pnpm.args")), "--mutate src/App.tsx:2-2,src/App.tsx:5-6 "; !strings.Contains(got, want) {
		t.Errorf("pnpm args lack %q: %q", want, got)
	}
}

func TestMutationGateIncrementalFingerprint(t *testing.T) {
	t.Parallel()
	// Stryker's incremental file is kept only while the workspace is as it was: it would trust a mutant's old
	// result after a change to a helper, a config or a dependency.
	root, _, env := gateFake(t)
	inc := filepath.Join(root, mutationGateDir, "incremental", "apps_web.json")
	kept := func(want bool) {
		t.Helper()
		writeLines(t, root, filepath.Join(mutationGateDir, "incremental", "apps_web.json"), "{}")
		runGate(t, env, 1, nil, root)
		if _, err := os.Stat(inc); (err == nil) != want {
			t.Errorf("incremental file kept: %v, want %v", err == nil, want)
		}
	}
	kept(false) // no fingerprint yet
	kept(true)
	for _, f := range []string{"apps/web/tsconfig.json", "tsconfig.base.json", "packages/domain/src/helper.ts"} {
		writeLines(t, root, f, "{}")
		kept(false)
		kept(true)
	}
	writeLines(t, root, "apps/api/internal/a/b.go", "package a") // Go is not the workspaces'
	kept(true)
}

func TestMutationGateSymlink(t *testing.T) {
	t.Parallel()
	root, _, env := gateFake(t)
	if err := os.Symlink("App.tsx", filepath.Join(root, "apps/web/src/link.tsx")); err != nil {
		t.Fatal(err)
	}
	runGate(t, env, 2, []string{"apps/web/src/link.tsx is not a regular file"}, root)
}

func TestGremlinsGit(t *testing.T) {
	t.Parallel()
	// gremlins' one git diff gets module-relative paths and hunks of added lines only, whatever the user's git
	// settings; every other git call, its tests' too, goes to git unchanged.
	root := sandbox(t)
	writeLines(t, root, "m/x.go", "1", "2", "3", "4", "5", "6", "7", "8")
	commitAt(t, root, mutOld, "x")
	writeLines(t, root, "m/x.go", "1", "two", "3", "4", "5", "six", "7", "8")
	w := testWorld(t, nil)
	b, err := w.git(root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(string(b))
	dir, err := gremlinsGit(w, t.TempDir(), base)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		code, out := execIn(t, filepath.Join(root, "m"), []string{"GIT_DIFF_OPTS=--unified=3", "GIT_CONFIG_COUNT=3",
			"GIT_CONFIG_KEY_0=diff.dstPrefix", "GIT_CONFIG_VALUE_0=x/y/", "GIT_CONFIG_KEY_1=color.diff", "GIT_CONFIG_VALUE_1=always",
			"GIT_CONFIG_KEY_2=diff.interHunkContext", "GIT_CONFIG_VALUE_2=9"}, filepath.Join(dir, "git"), args...)
		if code != 0 {
			t.Fatalf("git %q: exit %d: %s", args, code, out)
		}
		return out
	}
	diff := git("diff", "--merge-base", base)
	for _, want := range []string{"+++ b/x.go\n", "@@ -2 +2 @@\n-2\n+two\n@@ -6 +6 @@\n-6\n+six\n"} {
		if !strings.Contains(diff, want) {
			t.Errorf("gremlins' diff lacks %q:\n%s", want, diff)
		}
	}
	for _, args := range [][]string{{"diff", "--merge-base", base, "--", "x.go"}, {"diff", "--merge-base", "HEAD"}} {
		if got := git(args...); !strings.Contains(got, "+++ x/y/m/x.go") || !strings.Contains(got, "@@ -1,8 +1,8 @@") {
			t.Errorf("git %q is changed:\n%s", args, got)
		}
	}
	// A git of an outer gate run first on PATH is not taken for the real one.
	w = testWorld(t, nil, "PATH="+dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	if inner, err := gremlinsGit(w, t.TempDir(), base); err != nil || strings.Contains(readT(t, filepath.Join(inner, "git")), dir) {
		t.Errorf("gremlinsGit under %s: %v", dir, err)
	}
}
