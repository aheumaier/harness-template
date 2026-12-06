package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// harness coverage: coverage per Go package and JS workspace (exec plan 0003 P2.5), a trend, no gate. The cases
// of the bats file it replaces, one subtest each.

// runCoverage runs `harness coverage args...` in-process in dir, with env, and returns the exit code and both
// outputs.
func runCoverage(t *testing.T, dir string, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	w := testWorld(t, &out, env...)
	w.stderr, w.cwd = &errOut, dir
	code = commands.dispatch(w, append([]string{"coverage"}, args...))
	return code, out.String(), errOut.String()
}

// coverageTSV writes a coverage.tsv into dir, one "<package> <covered> <statements>" argument per row.
func coverageTSV(t *testing.T, dir, name string, rows ...string) string {
	t.Helper()
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.ReplaceAll(r, " ", "\t") + "\n")
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// wantOutput fails unless the run exited with code and every want is in got.
func wantOutput(t *testing.T, code, wantCode int, got string, want ...string) {
	t.Helper()
	if code != wantCode {
		t.Fatalf("exit %d, want %d; output:\n%s", code, wantCode, got)
	}
	for _, s := range want {
		if !strings.Contains(got, s) {
			t.Errorf("output lacks %q:\n%s", s, got)
		}
	}
}

func TestCoverageReport(t *testing.T) {
	t.Parallel()
	const head = "### Coverage per package (unit tests, statements; a trend, not a gate)\n\n"

	t.Run("report: statement coverage per package, workspaces without tests marked, no change column", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cur := coverageTSV(t, dir, "cur.tsv", "apps/api/... 3 4", "apps/api/x 3 4", "apps/web 4 11", "packages/domain - -")
		want := head + "| Package | Statements | Coverage |\n|---|---:|---:|\n" +
			"| apps/api/... | 4 | 75.0% |\n| apps/api/x | 4 | 75.0% |\n| apps/web | 11 | 36.4% |\n| packages/domain |  | no tests |\n"
		// make coverage passes an empty COVERAGE_PREVIOUS as an empty second argument.
		for _, args := range [][]string{{"report", cur}, {"report", cur, ""}} {
			if code, out, errOut := runCoverage(t, dir, nil, args...); code != 0 || out != want || errOut != "" {
				t.Errorf("%q: exit %d, stdout:\n%s\nwant:\n%s\nstderr: %s", args, code, out, want, errOut)
			}
		}
	})

	t.Run("report with a previous file: change in percentage points, new packages marked", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		prev := coverageTSV(t, dir, "prev.tsv", "apps/api/x 2 4", "apps/web 4 11")
		cur := coverageTSV(t, dir, "cur.tsv", "apps/api/x 3 4", "apps/api/y 1 2", "apps/web 4 11", "packages/domain - -")
		want := head + "| Package | Statements | Coverage | Change (pp) |\n|---|---:|---:|---:|\n" +
			"| apps/api/x | 4 | 75.0% | +25.0 |\n| apps/api/y | 2 | 50.0% | new |\n| apps/web | 11 | 36.4% | 0.0 |\n" +
			"| packages/domain |  | no tests |  |\n"
		if code, out, errOut := runCoverage(t, dir, nil, "report", cur, prev); code != 0 || out != want || errOut != "" {
			t.Errorf("exit %d, stdout:\n%s\nwant:\n%s\nstderr: %s", code, out, want, errOut)
		}
	})

	t.Run("report --fell: only the packages whose coverage fell, nothing when none did", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		prev := coverageTSV(t, dir, "prev.tsv", "apps/api/x 3 4", "apps/web 4 11", "packages/domain 1 2")
		cur := coverageTSV(t, dir, "cur.tsv", "apps/api/x 2 4", "apps/web 5 11", "packages/domain - -")
		want := "### Coverage fell since the last drift run (unit tests, statements)\n\n" +
			"| Package | Statements | Coverage | Change (pp) |\n|---|---:|---:|---:|\n" +
			"| apps/api/x | 4 | 50.0% | -25.0 |\n| packages/domain |  | no tests | -50.0 |\n"
		if code, out, errOut := runCoverage(t, dir, nil, "report", "--fell", cur, prev); code != 0 || out != want || errOut != "" {
			t.Errorf("exit %d, stdout:\n%s\nwant:\n%s\nstderr: %s", code, out, want, errOut)
		}
		if code, out, errOut := runCoverage(t, dir, nil, "report", "--fell", prev, prev); code != 0 || out != "" || errOut != "" {
			t.Errorf("none fell: exit %d, stdout:\n%s\nstderr: %s", code, out, errOut)
		}
	})

	t.Run("report fails closed on unparseable, empty or missing input and on bad usage", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		coverageTSV(t, dir, "ok.tsv", "apps/web 4 11")
		writeLines(t, dir, "bad.tsv", "apps/web 4 eleven")
		coverageTSV(t, dir, "empty.tsv")
		coverageTSV(t, dir, "over.tsv", "apps/web 12 11") // more covered than there are statements
		coverageTSV(t, dir, "name.tsv", "apps/web| 4 11") // a name that would break the Markdown table
		for _, c := range []struct {
			args []string
			code int
			want string
		}{
			{[]string{"report", "bad.tsv"}, 2, "harness coverage: unparseable coverage file bad.tsv (expected <package>\\t<covered>\\t<statements> per line)\n"},
			{[]string{"report", "ok.tsv", "bad.tsv"}, 2, "harness coverage: unparseable coverage file bad.tsv"},
			{[]string{"report", "empty.tsv"}, 2, "harness coverage: no coverage rows in empty.tsv\n"},
			{[]string{"report", "missing.tsv"}, 2, "harness coverage: no coverage rows in missing.tsv\n"},
			{[]string{"report", "ok.tsv", "over.tsv"}, 2, "harness coverage: unparseable coverage file over.tsv"},
			{[]string{"report", "ok.tsv", "name.tsv"}, 2, "harness coverage: unparseable coverage file name.tsv"},
			{[]string{"report", "--fell", "ok.tsv"}, 2, "harness coverage: report --fell needs a previous tsv\n"},
			{[]string{"report", "--fell", "ok.tsv", ""}, 2, "harness coverage: report --fell needs a previous tsv\n"},
			// A usage error exits 64 with the usage text (exec plan 0005, ADR 0045); the shell script exited 2.
			{[]string{"report"}, exitUsage, "harness coverage collect <dir> | harness coverage report [--fell] <tsv> [<previous tsv>]"},
			{[]string{"nope"}, exitUsage, "harness coverage collect <dir> | harness coverage report [--fell] <tsv> [<previous tsv>]"},
			// An empty <dir> would be the repo root, whose go.out, coverage.tsv and ws collect deletes.
			{[]string{"collect", ""}, exitUsage, "harness coverage collect <dir> | harness coverage report [--fell] <tsv> [<previous tsv>]"},
		} {
			code, out, errOut := runCoverage(t, dir, nil, c.args...)
			if out != "" {
				t.Errorf("%q: stdout %q, want none", c.args, out)
			}
			wantOutput(t, code, c.code, errOut, c.want)
		}
	})
}

func TestCoverageGoRows(t *testing.T) {
	t.Parallel()
	const block = "example.com/m/internal/a/a.go:3.1,4.2 3 1"
	for _, c := range []struct {
		name, api, profile string
		want               []string // nil when the profile is unparseable
	}{
		{"empty", "apps/api", "", nil},
		{"no mode line", "apps/api", block, nil},
		{"a block of another module", "apps/api", "mode: set\nexample.org/x/a.go:3.1,4.2 3 1", nil},
		{"no blocks", "apps/api", "mode: set", []string{}},
		// A block listed by two test binaries counts once, covered when either hit it, in either order.
		{"a block twice", "apps/api", "mode: count\n" + block + "\nexample.com/m/internal/a/a.go:3.1,4.2 3 0",
			[]string{"apps/api/...\t3\t3", "apps/api/internal/a\t3\t3"}},
		// API_DIR=.: the sum is ./..., and a file at the module root is its own package (as the shell script did).
		{"API_DIR at the root", ".", "mode: atomic\n" + block + "\nexample.com/m/main.go:1.1,2.2 2 0",
			[]string{"./...\t3\t5", "internal/a\t3\t3", "main.go\t0\t2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rows, ok := coverageGoRows([]byte(c.profile), "example.com/m", layout{values: map[string]string{"API_DIR": c.api}}, nil)
			slices.Sort(rows)
			if ok != (c.want != nil) || ok && !slices.Equal(rows, c.want) {
				t.Errorf("rows %q, ok %v; want %q", rows, ok, c.want)
			}
		})
	}
}

// coverageGoStub and coveragePnpmStub write the profile and json-summary the real tools would: the profile comes
// from $FAKE_PROFILE, a failing `go test` from GO_FAIL=1; pnpm appends its arguments to $PNPM_ARGS, fails with
// PNPM_FAIL=1 and writes $PNPM_SUMMARY as the json-summary when it is set (nothing when it is empty).
const (
	coverageGoStub = `#!/bin/sh
case "$1" in
  list) echo example.com/m ;;
  test)
    [ -z "$GO_FAIL" ] || { echo "--- FAIL: TestX"; exit 1; }
    for a in "$@"; do case "$a" in -coverprofile=*) cp "$FAKE_PROFILE" "${a#-coverprofile=}" ;; esac; done ;;
esac
`
	coveragePnpmStub = `#!/bin/sh
echo "$*" >>"$PNPM_ARGS"
[ -z "$PNPM_FAIL" ] || { echo "FAIL src/x.test.ts"; exit 1; }
for a in "$@"; do case "$a" in --coverage.reportsDirectory=*) dir="${a#--coverage.reportsDirectory=}" ;; esac; done
mkdir -p "$dir"
summary='{"total":{"statements":{"total":11,"covered":4,"skipped":0,"pct":36.36}}}'
[ -z "${PNPM_SUMMARY+set}" ] || summary=$PNPM_SUMMARY
[ -z "$summary" ] || printf '%s\n' "$summary" >"$dir/coverage-summary.json"
`
)

// coverageRepo is a repo with the template's layout (an adopter's paths differ from this repo's): a Go package a
// with a generated file, a package b, apps/web with a coverage script and packages/domain without tests. A
// package.json nested deeper than WEB_GLOBS or under node_modules/ is no workspace: listed, its test script would
// fail collect. Its profile lists one block of b twice, hit by one run only. It returns the repo, a directory for
// the output and the environment, with the stubs in bin on PATH.
func coverageRepo(t *testing.T, bin string) (root, tmp string, env []string) {
	t.Helper()
	root = linkRepo(t, map[string][]string{
		layoutFile:                           templateLayout,
		"apps/api/internal/a/a.go":           {"package a"},
		"apps/api/internal/a/api.gen.go":     {"// Code generated by oapi-codegen. DO NOT EDIT.", "", "package a"},
		"apps/api/internal/b/b.go":           {"package b"},
		"apps/web/package.json":              {`{"scripts":{"coverage":"vitest run --coverage"}}`},
		"packages/domain/package.json":       {`{"scripts":{"typecheck":"tsc"}}`},
		"apps/web/e2e/fixture/package.json":  {`{"scripts":{"test":"vitest run"}}`},
		"packages/node_modules/package.json": {`{"scripts":{"test":"vitest run"}}`},
	})
	tmp = t.TempDir()
	writeLines(t, tmp, "go.out",
		"mode: set",
		"example.com/m/internal/a/a.go:3.1,4.2 3 1",
		"example.com/m/internal/a/a.go:5.1,6.2 1 0",
		"example.com/m/internal/a/api.gen.go:3.1,9.2 50 0",
		"example.com/m/internal/b/b.go:3.1,4.2 2 0",
		"example.com/m/internal/b/b.go:3.1,4.2 2 1")
	env = []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE_PROFILE=" + filepath.Join(tmp, "go.out"), "PNPM_ARGS=" + filepath.Join(tmp, "pnpm.args")}
	return root, tmp, env
}

func TestCoverageCollect(t *testing.T) {
	t.Parallel()
	bin := t.TempDir() // the stubs, shared: each subtest passes its own files through the environment
	for name, body := range map[string]string{"go": coverageGoStub, "pnpm": coveragePnpmStub, "node": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("collect: Go packages without generated files, each block once, their sum, then the JS workspaces", func(t *testing.T) {
		t.Parallel()
		root, tmp, env := coverageRepo(t, bin)
		out := filepath.Join(tmp, "out")
		writeLines(t, out, "test.log", "stale: from the run before")
		if code, stdout, stderr := runCoverage(t, root, env, "collect", out); code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("exit %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		// Each run's tools append to test.log, so it starts empty.
		if log, err := os.ReadFile(filepath.Join(out, "test.log")); err != nil || strings.Contains(string(log), "stale") {
			t.Errorf("test.log: %q, %v; want this run's output only", log, err)
		}
		got, err := os.ReadFile(filepath.Join(out, "coverage.tsv"))
		if err != nil {
			t.Fatal(err)
		}
		want := "apps/api/...\t5\t6\napps/api/internal/a\t3\t4\napps/api/internal/b\t2\t2\napps/web\t4\t11\npackages/domain\t-\t-\n"
		if string(got) != want {
			t.Errorf("coverage.tsv:\n%s\nwant:\n%s", got, want)
		}
		// The measurement (provider, reporter) is fixed by harness coverage, not by the workspace's config.
		args, err := os.ReadFile(filepath.Join(tmp, "pnpm.args"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "run --silent coverage --coverage.provider=v8 --coverage.reporter=json-summary --coverage.reportsDirectory=" +
			filepath.Join(out, "ws", "apps_web") + "\n"; string(args) != want {
			t.Errorf("pnpm ran with:\n%s\nwant:\n%s", args, want)
		}
	})

	t.Run("collect fails with a remediation for a workspace with tests but no coverage script or a package.json it cannot read", func(t *testing.T) {
		t.Parallel()
		root, tmp, env := coverageRepo(t, bin)
		out := filepath.Join(tmp, "out")
		writeLines(t, root, "packages/api-client/package.json", `{"scripts":{"test":"vitest run"}}`)
		code, _, stderr := runCoverage(t, root, env, "collect", out)
		wantOutput(t, code, 2, stderr, "harness coverage: packages/api-client has a test script but no coverage script",
			`"coverage": "vitest run --coverage"`)
		// Invalid JSON is not "no tests", nor is JSON null (node threw on it).
		for _, body := range []string{`{"scripts":`, "null"} {
			writeLines(t, root, "packages/api-client/package.json", body)
			code, _, stderr = runCoverage(t, root, env, "collect", out)
			wantOutput(t, code, 2, stderr, "harness coverage: cannot read the scripts of packages/api-client/package.json: fix its JSON")
		}
	})

	t.Run("collect fails with the test output when go test fails, and closed on an unparseable profile", func(t *testing.T) {
		t.Parallel()
		root, tmp, env := coverageRepo(t, bin)
		out := filepath.Join(tmp, "out")
		code, _, stderr := runCoverage(t, root, append(env, "GO_FAIL=1"), "collect", out)
		wantOutput(t, code, 1, stderr, "--- FAIL: TestX", "harness coverage: go test failed in apps/api")
		writeLines(t, tmp, "go.out", "mode: set", "not a profile line")
		code, _, stderr = runCoverage(t, root, env, "collect", out)
		wantOutput(t, code, 2, stderr, "harness coverage: unparseable Go coverage profile")
		writeLines(t, tmp, "go.out", "mode: set")
		code, _, stderr = runCoverage(t, root, env, "collect", out)
		wantOutput(t, code, 2, stderr, "harness coverage: no Go packages in "+filepath.Join(out, "go.out"))
	})

	t.Run("collect fails with the test output when pnpm fails, and closed on a missing or bad json-summary", func(t *testing.T) {
		t.Parallel()
		root, tmp, env := coverageRepo(t, bin)
		out := filepath.Join(tmp, "out")
		code, _, stderr := runCoverage(t, root, append(env, "PNPM_FAIL=1"), "collect", out)
		wantOutput(t, code, 1, stderr, "FAIL src/x.test.ts", "harness coverage: pnpm run coverage failed in apps/web")
		for _, summary := range []string{
			"",                                       // none written
			`{"total":{"statements":{"total":11}}}`,  // no covered
			`{"total":{"statements":{"covered":4}}}`, // no total
			`{"total":{"statements":{"total":11,"covered":4.5}}}`,
			`{"total":{"statements":{"total":11.5,"covered":4}}}`,
			// node keeps the last "total", which has no statements; Go decodes the first and reports an error.
			`{"total":{"statements":{"total":11,"covered":4}},"total":5}`,
		} {
			code, _, stderr := runCoverage(t, root, append(env, "PNPM_SUMMARY="+summary), "collect", out)
			if code != 2 || !strings.Contains(stderr, "harness coverage: no istanbul json-summary at "+
				filepath.Join(out, "ws", "apps_web", "coverage-summary.json")) {
				t.Errorf("summary %s: exit %d, stderr:\n%s", summary, code, stderr)
			}
		}
	})

	t.Run("collect fails closed when a tool is missing", func(t *testing.T) {
		t.Parallel()
		root, tmp, _ := coverageRepo(t, bin)
		code, _, stderr := runCoverage(t, root, []string{"PATH=" + t.TempDir()}, "collect", filepath.Join(tmp, "out"))
		wantOutput(t, code, 2, stderr, "harness coverage: go not found: run make setup")
		noNode := t.TempDir()
		for _, tool := range []string{"go", "pnpm"} {
			if err := os.Symlink(filepath.Join(bin, tool), filepath.Join(noNode, tool)); err != nil {
				t.Fatal(err)
			}
		}
		code, _, stderr = runCoverage(t, root, []string{"PATH=" + noNode}, "collect", filepath.Join(tmp, "out"))
		wantOutput(t, code, 2, stderr, "harness coverage: node not found: run make setup")
	})

	t.Run("collect fails closed when git grep fails listing generated files", func(t *testing.T) {
		t.Parallel()
		root, tmp, env := coverageRepo(t, bin)
		git, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		// git fails on grep only (128: a bad pathspec, say), so an empty generated list is not taken for "none".
		failing := t.TempDir()
		writeLines(t, failing, "git", "#!/bin/sh", `for a; do [ "$a" = grep ] && exit 128; done`, `exec "`+git+`" "$@"`)
		if err := os.Chmod(filepath.Join(failing, "git"), 0o755); err != nil {
			t.Fatal(err)
		}
		env[0] = "PATH=" + failing + string(os.PathListSeparator) + strings.TrimPrefix(env[0], "PATH=")
		code, _, stderr := runCoverage(t, root, env, "collect", filepath.Join(tmp, "out"))
		wantOutput(t, code, 2, stderr, "harness coverage: git grep failed listing generated Go files")
	})
}
