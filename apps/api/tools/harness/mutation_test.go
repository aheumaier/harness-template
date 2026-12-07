package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// harness mutation: mutation score of the recently changed files (ADR 0023), a trend, no gate. Commits get fixed
// dates and every call a fixed <since>, so no test reads the clock.
const (
	mutOld   = "2020-01-01T00:00:00Z"
	mutSince = "2020-03-01"
	mutNew   = "2020-06-01T00:00:00Z"
)

func init() {
	fakeTools["gremlins"] = func(args []string) int { return fakeTool("gremlins", args) }
	fakeTools["pnpm"] = func(args []string) int { return fakeTool("pnpm", args) }
}

// fakeTool is the test binary run as gremlins or pnpm (TestMain): it writes the json report the real one would
// (from FAKE_GREMLINS, or FAKE_GREMLINS_IN_<base of its directory> when set, none when empty, and FAKE_STRYKER) and
// records its arguments, directory, PATH, the GREMLINS_* variables, HARNESS_TEST_REPO and GOFLAGS it sees;
// FAKE_GREMLINS_FAIL=1 / FAKE_PNPM_FAIL=<output> fail it; FAKE_PNPM_OUT=<output> is printed by a pnpm that passes. Its own variables are not GREMLINS_*: collect drops those.
func fakeTool(name string, args []string) int {
	try := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
	}
	if name == "gremlins" {
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GREMLINS_") || strings.HasPrefix(kv, "HARNESS_TEST_REPO=") {
				env = append(env, kv)
			}
		}
		cwd, err := os.Getwd()
		try(err)
		try(os.WriteFile(os.Getenv("FAKE_GREMLINS_ARGS"), []byte(strings.Join(args, "\n")+"\n"), 0o644))
		try(os.WriteFile(os.Getenv("FAKE_GREMLINS_ENV"), []byte(strings.Join(append(env, "GOFLAGS="+os.Getenv("GOFLAGS")), "\n")), 0o644))
		try(os.WriteFile(os.Getenv("FAKE_GREMLINS_ARGS")+".dir", []byte(cwd), 0o644))
		try(os.WriteFile(os.Getenv("FAKE_GREMLINS_ARGS")+".path", []byte(os.Getenv("PATH")), 0o644))
		if os.Getenv("FAKE_GREMLINS_FAIL") != "" {
			fmt.Println("--- FAIL: TestA")
			return 1
		}
		report := os.Getenv("FAKE_GREMLINS")
		if r, ok := os.LookupEnv("FAKE_GREMLINS_IN_" + filepath.Base(cwd)); ok {
			report = r
		}
		if i := slices.Index(args, "--output"); i >= 0 && i+1 < len(args) && report != "" {
			try(copyFile(report, args[i+1], 0o644))
		}
		return 0
	}
	f, err := os.OpenFile(os.Getenv("FAKE_PNPM_ARGS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	try(err)
	_, err = fmt.Fprintln(f, strings.Join(args, " "))
	try(err)
	try(f.Close())
	if out := os.Getenv("FAKE_PNPM_FAIL"); out != "" {
		fmt.Println(out)
		return 1
	}
	fmt.Print(os.Getenv("FAKE_PNPM_OUT"))
	try(os.MkdirAll("reports/mutation", 0o755))
	try(copyFile(os.Getenv("FAKE_STRYKER"), "reports/mutation/mutation.json", 0o644))
	return 0
}

// commitAt commits everything in root as of date.
func commitAt(t *testing.T, root, date, msg string) {
	t.Helper()
	gitT(t, root, "add", "-A")
	gitEnvT(t, root, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, "commit", "-q", "--no-verify", "-m", msg)
}

// wantMutation is wantRun for `harness mutation args...`.
func wantMutation(t *testing.T, env []string, code int, want []string, args ...string) string {
	t.Helper()
	return wantRun(t, env, code, want, append([]string{"mutation"}, args...)...)
}

// mutTSV writes a mutants.tsv, one "<package> <location> <mutator> <status>" row per argument.
func mutTSV(t *testing.T, dir, name string, rows ...string) string {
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

// mutSandbox is a sandbox with the template's layout, not the repo's own: an adopter's paths differ from the tests'.
func mutSandbox(t *testing.T) string {
	t.Helper()
	root := sandbox(t, gremlinsConfig)
	writeLines(t, root, layoutFile, templateLayout...)
	return root
}

// mutFake is a sandbox with the fake tools on PATH (fakeTool): a changed Go file next to an unchanged one, a test
// and a generated file; apps/web with a mutation script, packages/domain without tests. It returns the sandbox,
// the directory of the fakes' files and the environment to run in.
func mutFake(t *testing.T) (root, dir string, env []string) {
	t.Helper()
	root = mutSandbox(t)
	dir = t.TempDir()
	env = []string{fakesOnPath(t, dir, "gremlins", "pnpm"),
		"FAKE_GREMLINS=" + filepath.Join(dir, "gremlins.json"), "FAKE_STRYKER=" + filepath.Join(dir, "stryker.json"),
		"FAKE_GREMLINS_ARGS=" + filepath.Join(dir, "gremlins.args"), "FAKE_GREMLINS_ENV=" + filepath.Join(dir, "gremlins.env"),
		"FAKE_PNPM_ARGS=" + filepath.Join(dir, "pnpm.args")}
	writeLines(t, root, "apps/api/go.mod", "module example.com/m")
	writeLines(t, root, "apps/api/internal/b/b.go", "package b")
	commitAt(t, root, mutOld, "old")
	writeLines(t, root, "apps/api/internal/a/a.go", "package a")
	writeLines(t, root, "apps/api/internal/a/a_test.go", "package a")
	writeLines(t, root, "apps/api/internal/a/api.gen.go", "// Code generated by oapi-codegen. DO NOT EDIT.", "", "package a")
	writeLines(t, root, "apps/web/package.json", `{"scripts":{"test":"vitest run","mutation":"stryker run"}}`)
	writeLines(t, root, "apps/web/stryker.config.json", `{"testRunner":"vitest"}`)
	writeLines(t, root, "apps/web/src/App.tsx", "x")
	writeLines(t, root, "packages/domain/package.json", `{"scripts":{"typecheck":"tsc"}}`)
	writeLines(t, root, "packages/domain/src/index.ts", "x")
	commitAt(t, root, mutNew, "new")
	writeLines(t, dir, "gremlins.json", `{"go_module":"example.com/m","files":[{"file_name":"internal/a/a.go","mutations":[`,
		`{"type":"CONDITIONALS_NEGATION","status":"LIVED","line":3,"column":5},`,
		`{"type":"ARITHMETIC_BASE","status":"KILLED","line":4,"column":2},`,
		`{"type":"INCREMENT_DECREMENT","status":"NOT COVERED","line":5,"column":1},`,
		`{"type":"INVERT_NEGATIVES","status":"NOT VIABLE","line":6,"column":1}]}]}`)
	writeLines(t, dir, "stryker.json", `{"schemaVersion":"1","thresholds":{"high":80,"low":60},"files":{"src/App.tsx":{"language":"typescript","source":"","mutants":[`,
		`{"id":"1","mutatorName":"ConditionalExpression","status":"Survived","location":{"start":{"line":7,"column":7},"end":{"line":7,"column":9}}},`,
		`{"id":"2","mutatorName":"StringLiteral","status":"Killed","location":{"start":{"line":8,"column":1},"end":{"line":8,"column":3}}}]}}}`)
	return root, dir, env
}

// gitOnly is a directory for PATH with git in it and nothing else.
func gitOnly(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(git, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readT(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMutationFilesMutableSourceOnly(t *testing.T) {
	t.Parallel()
	root := mutSandbox(t)
	writeLines(t, root, "apps/api/go.mod", "module example.com/m")
	writeLines(t, root, "apps/api/internal/old/old.go", "package old")
	commitAt(t, root, mutOld, "old")
	for _, f := range []string{"apps/api/internal/a/a.go", "apps/api/internal/a/a_test.go", "apps/api/internal/a/testdata/t.go",
		"apps/api/tools/harness/main.go", "apps/api/tools/harness/main_test.go", "apps/api/tools/harness/testdata/t.go",
		"apps/api/tools/analyzers/a.go", "apps/web/src/App.tsx", "apps/web/src/App.test.tsx", "apps/web/src/vite-env.d.ts",
		"apps/web/src/journey.e2e.ts",
		"apps/web/src/gone.ts", "apps/web/vite.config.ts", "packages/api-client/src/client.ts",
		"packages/api-client/src/gen/schema.ts", "packages/domain/src/index.spec.ts", "README.md"} {
		writeLines(t, root, f, "package x")
	}
	writeLines(t, root, "apps/api/internal/a/api.gen.go", "// Code generated by oapi-codegen. DO NOT EDIT.", "", "package a")
	writeLines(t, root, "apps/api/tools/harness/gen.go", "// Code generated by hand. DO NOT EDIT.", "", "package main")
	writeLines(t, root, "apps/api/tools/harness/go.mod", "module example.com/tools")
	writeLines(t, root, "apps/api/tools/analyzers/go.mod", "module example.com/analyzers")
	commitAt(t, root, mutNew, "new")
	if err := os.Remove(filepath.Join(root, "apps/web/src/gone.ts")); err != nil {
		t.Fatal(err)
	}
	commitAt(t, root, mutNew, "delete")
	out := wantMutation(t, nil, 0, nil, "files", root, mutSince)
	// The harness's own module is mutable source (ADR 0052), a generated header there included; the other nested
	// module is not.
	if want := "apps/api\tapps/api/internal/a/a.go\napps/api/tools/harness\tapps/api/tools/harness/gen.go\n" +
		"apps/api/tools/harness\tapps/api/tools/harness/main.go\n" +
		"apps/web\tapps/web/src/App.tsx\npackages/api-client\tpackages/api-client/src/client.ts\n"; out != want {
		t.Errorf("files:\n%s\nwant:\n%s", out, want)
	}
	// A file deleted in the working tree but not committed drops out of scope, Go as TypeScript: nothing reads it.
	if err := os.Remove(filepath.Join(root, "apps/api/internal/a/a.go")); err != nil {
		t.Fatal(err)
	}
	if got, want := wantMutation(t, nil, 0, nil, "files", root, mutSince), strings.TrimPrefix(out, "apps/api\tapps/api/internal/a/a.go\n"); got != want {
		t.Errorf("files after an uncommitted delete:\n%s\nwant:\n%s", got, want)
	}
	// The window: before the first commit, all of HEAD is in scope.
	wantMutation(t, nil, 0, []string{"apps/api/internal/old/old.go"}, "files", root, "2019-01-01")
}

func TestMutationFilesFirstParentTreeDiff(t *testing.T) {
	t.Parallel()
	// A branch committed before <since> and merged after it is in scope.
	root := mutSandbox(t)
	writeLines(t, root, "README.md", "x")
	commitAt(t, root, "2019-06-01T00:00:00Z", "base")
	gitT(t, root, "checkout", "-qb", "feature")
	writeLines(t, root, "apps/web/src/feature.ts", "x")
	commitAt(t, root, mutOld, "one")
	writeLines(t, root, "apps/web/src/other.ts", "x")
	commitAt(t, root, mutOld, "two")
	gitT(t, root, "checkout", "-q", "main")
	gitEnvT(t, root, []string{"GIT_AUTHOR_DATE=" + mutNew, "GIT_COMMITTER_DATE=" + mutNew}, "merge", "-q", "--no-ff", "--no-verify", "-m", "merge", "feature")
	out := wantMutation(t, nil, 0, nil, "files", root, mutSince)
	if want := "apps/web\tapps/web/src/feature.ts\napps/web\tapps/web/src/other.ts\n"; out != want {
		t.Errorf("files:\n%s\nwant:\n%s", out, want)
	}
}

func TestMutationFilesFailsClosed(t *testing.T) {
	t.Parallel()
	// On a shallow clone and on an unexpected source file name, not on other names.
	root := mutSandbox(t)
	writeLines(t, root, "apps/web/src/App.tsx", "x")
	commitAt(t, root, mutNew, "one")
	writeLines(t, root, "apps/web/src/b.ts", "x")
	commitAt(t, root, mutNew, "two")
	shallow := filepath.Join(t.TempDir(), "shallow")
	gitT(t, root, "clone", "-q", "--depth", "1", "file://"+root, shallow)
	wantMutation(t, nil, 2, []string{"shallow clone", "fetch-depth: 0"}, "files", shallow, mutSince)
	// Route files of the web app ($ and [] in their names) and a non-source file with a space are fine.
	writeLines(t, root, "apps/web/src/routes/$id.tsx", "x")
	writeLines(t, root, "apps/web/src/routes/[slug].tsx", "x")
	writeLines(t, root, "docs/a b.md", "x")
	commitAt(t, root, mutNew, "routes")
	out := wantMutation(t, nil, 0, []string{"apps/web/src/routes/$id.tsx", "apps/web/src/routes/[slug].tsx"}, "files", root, mutSince)
	if strings.Contains(out, "a b.md") {
		t.Errorf("files lists a non-source file:\n%s", out)
	}
	writeLines(t, root, "apps/web/src/a b.ts", "x")
	commitAt(t, root, mutNew, "space")
	wantMutation(t, nil, 2, []string{"unexpected file name apps/web/src/a b.ts: rename it"}, "files", root, mutSince)
	gitT(t, root, "rm", "-q", "apps/web/src/a b.ts")
	writeLines(t, root, "apps/web/src/a\nb.ts", "x")
	commitAt(t, root, mutNew, "newline")
	wantMutation(t, nil, 2, []string{"unexpected file name apps/web/src/a\nb.ts: rename it"}, "files", root, mutSince)
}

func TestMutationFilesRefusesLinks(t *testing.T) {
	t.Parallel()
	// A changed Go source that is a link fails: reading /dev/zero or a FIFO would hang, and a link to a
	// generated file would drop the change.
	root := mutSandbox(t)
	writeLines(t, root, "apps/api/go.mod", "module example.com/m")
	writeLines(t, root, "apps/api/internal/gen/g.go", "// Code generated by x. DO NOT EDIT.", "", "package gen")
	commitAt(t, root, mutOld, "old")
	for name, target := range map[string]string{"zero.go": os.DevNull, "alias.go": "../gen/g.go"} {
		link := filepath.Join(root, "apps/api/internal/x", name)
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	commitAt(t, root, mutNew, "links")
	wantMutation(t, nil, 2, []string{"apps/api/internal/x/alias.go is not a regular file"}, "files", root, mutSince)
}

func TestMutationReport(t *testing.T) {
	t.Parallel()
	// Score per package, workspaces without tests marked, invalid mutants not counted, survivors listed.
	dir := t.TempDir()
	tsv := mutTSV(t, dir, "m.tsv",
		"apps/api apps/api/a.go:3:5 CONDITIONALS_NEGATION survived",
		"apps/api apps/api/a.go:4:2 ARITHMETIC_BASE killed",
		"apps/api apps/api/b.go:1:1 ARITHMETIC_BASE timeout",
		"apps/api apps/api/b.go:2:1 INVERT_NEGATIVES nocoverage",
		"apps/api apps/api/b.go:3:1 INVERT_NEGATIVES invalid",
		"apps/web apps/web/src/x.ts:1:1 StringLiteral invalid",
		"packages/domain packages/domain/src/index.ts - notests")
	header := "### Mutation testing of the files changed since " + mutSince + " (a trend, not a gate)"
	api := "| apps/api | 2 | 4 | 1 | 1 | 1 | 1 | 50.0% |"
	domain := "| packages/domain |  |  |  |  |  |  | no tests (1 files) |"
	wantMutation(t, nil, 0, []string{header, "| Package | Files with mutants | Mutants | Killed | Timed out | Survived | No coverage | Score |",
		api, "| apps/web | 1 | 0 | 0 | 0 | 0 | 0 | no mutants |", domain, "#### Surviving mutants (1)",
		"- `apps/api/a.go:3:5`: CONDITIONALS_NEGATION"}, "report", tsv, mutSince)
	// --scores (drift.yml's issue entry): the same header and table, no survivors.
	if out := wantMutation(t, nil, 0, []string{header, api, domain}, "report", "--scores", tsv, mutSince); strings.Contains(out, "Surviving") ||
		strings.Contains(out, "CONDITIONALS_NEGATION") {
		t.Errorf("--scores lists survivors:\n%s", out)
	}
	dead := mutTSV(t, dir, "dead.tsv", "apps/web apps/web/src/x.ts:1:1 StringLiteral killed")
	if out := wantMutation(t, nil, 0, nil, "report", dead, mutSince); strings.Contains(out, "Surviving") {
		t.Errorf("a report without survivors lists them:\n%s", out)
	}
	wantMutation(t, nil, 0, []string{"No mutable Go or TypeScript source file changed."}, "report", mutTSV(t, dir, "empty.tsv"), mutSince)
}

func TestMutationReportFailsClosed(t *testing.T) {
	t.Parallel()
	// On unparseable or missing input and on bad usage.
	dir := t.TempDir()
	ok := mutTSV(t, dir, "ok.tsv", "apps/web apps/web/src/x.ts:1:1 StringLiteral killed")
	status := mutTSV(t, dir, "status.tsv", "apps/web apps/web/src/x.ts:1:1 StringLiteral dead")
	wantMutation(t, nil, 2, []string{"unparseable mutants file"}, "report", status, mutSince)
	wantMutation(t, nil, 2, []string{"unparseable mutants file"}, "report", mutTSV(t, dir, "cols.tsv", "apps/web apps/web/src/x.ts:1:1 killed"), mutSince)
	wantMutation(t, nil, 2, []string{"unparseable mutants file"}, "report", mutTSV(t, dir, "name.tsv", "apps/web apps/web/src/a$(x).ts:1:1 StringLiteral killed"), mutSince)
	// A mutant needs its line, and a notests row has none.
	for name, row := range map[string]string{"noline.tsv": "apps/web apps/web/src/x.ts StringLiteral killed",
		"zero.tsv": "apps/web apps/web/src/x.ts:0:1 StringLiteral killed", "notests.tsv": "apps/web apps/web/src/x.ts:1:1 - notests"} {
		wantMutation(t, nil, 2, []string{"unparseable mutants file"}, "report", mutTSV(t, dir, name, row), mutSince)
	}
	wantMutation(t, nil, 2, []string{"run make mutation"}, "report", filepath.Join(dir, "missing.tsv"), mutSince)
	wantMutation(t, nil, 2, []string{"unparseable mutants file"}, "report", "--scores", status, mutSince)
	for _, args := range [][]string{{"report", ok}, {"report", "--scores", ok}, {"files", dir}, {"collect", dir, dir}, {"nope"}} {
		wantMutation(t, nil, exitUsage, []string{"harness mutation files <root> <since>"}, args...)
	}
}

func TestMutationCollect(t *testing.T) {
	t.Parallel()
	// gremlins on the changed Go files with the protected config, Stryker on the changed TS files, one sorted
	// mutants.tsv.
	root, dir, env := mutFake(t)
	out := filepath.Join(dir, "out")
	if got := wantMutation(t, append(env, "GREMLINS_UNLEASH_THRESHOLD_EFFICACY=99", "GOFLAGS=-race", "HARNESS_TEST_REPO=/elsewhere"), 0, nil, "collect", root, out, mutSince); got != "" {
		t.Errorf("collect printed:\n%s", got)
	}
	want := "apps/api\tapps/api/internal/a/a.go:3:5\tCONDITIONALS_NEGATION\tsurvived\n" +
		"apps/api\tapps/api/internal/a/a.go:4:2\tARITHMETIC_BASE\tkilled\n" +
		"apps/api\tapps/api/internal/a/a.go:5:1\tINCREMENT_DECREMENT\tnocoverage\n" +
		"apps/api\tapps/api/internal/a/a.go:6:1\tINVERT_NEGATIVES\tinvalid\n" +
		"apps/web\tapps/web/src/App.tsx:7:7\tConditionalExpression\tsurvived\n" +
		"apps/web\tapps/web/src/App.tsx:8:1\tStringLiteral\tkilled\n" +
		"packages/domain\tpackages/domain/src/index.ts\t-\tnotests\n"
	if got := readT(t, filepath.Join(out, "mutants.tsv")); got != want {
		t.Errorf("mutants.tsv:\n%s\nwant:\n%s", got, want)
	}
	// gremlins mutates a module: every other Go file of it is excluded, as an anchored, escaped regex. What it
	// measures comes from scripts/harness/gremlins.yaml alone, with the test set of make test-go.
	args := strings.Split(readT(t, filepath.Join(dir, "gremlins.args")), "\n")
	if i := slices.Index(args, "--config"); i < 0 || args[i+1] != filepath.Join(root, gremlinsConfig) {
		t.Errorf("gremlins args lack --config %s: %q", filepath.Join(root, gremlinsConfig), args)
	}
	for _, e := range []string{`^internal/b/b\.go$`, `^internal/a/a_test\.go$`, `^internal/a/api\.gen\.go$`} {
		if !slices.Contains(args, e) {
			t.Errorf("gremlins args lack the exclude %s: %q", e, args)
		}
	}
	if slices.Contains(args, `^internal/a/a\.go$`) {
		t.Errorf("gremlins excludes the changed file: %q", args)
	}
	if got, want := readT(t, filepath.Join(dir, "gremlins.env")), "HARNESS_TEST_REPO="+root+"\nGOFLAGS=-short"; got != want {
		t.Errorf("gremlins env: %q, want only %q", got, want)
	}
	if got := readT(t, filepath.Join(dir, "pnpm.args")); got != "run --silent mutation stryker.config.json --mutate src/App.tsx --reporters json --cleanTempDir always --logLevel info\n" {
		t.Errorf("pnpm args: %q", got)
	}
	// The report is moved out of the workspace.
	if _, err := os.Stat(filepath.Join(out, "ws", "apps_web.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/web/reports")); !os.IsNotExist(err) {
		t.Errorf("apps/web/reports is left: %v", err)
	}
	wantMutation(t, nil, 0, []string{"| apps/api | 1 | 3 | 1 | 0 | 1 | 1 | 33.3% |", "| apps/web | 1 | 2 | 1 | 0 | 1 | 0 | 50.0% |"},
		"report", filepath.Join(out, "mutants.tsv"), mutSince)
}

func TestMutationCollectMutateListAndNothingChanged(t *testing.T) {
	t.Parallel()
	// Several TS files are one comma-separated --mutate with [ ] escaped; nothing changed runs no tool.
	root, dir, env := mutFake(t)
	writeLines(t, root, "apps/web/src/b.ts", "x")
	writeLines(t, root, "apps/web/src/routes/[id].tsx", "x")
	commitAt(t, root, mutNew, "more")
	wantMutation(t, env, 0, nil, "collect", root, filepath.Join(dir, "out"), mutSince)
	if got := readT(t, filepath.Join(dir, "pnpm.args")); !strings.Contains(got, `--mutate src/App.tsx,src/b.ts,src/routes/\[id\].tsx `) {
		t.Errorf("pnpm args: %q", got)
	}
	for _, f := range []string{"gremlins.args", "pnpm.args"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	later := filepath.Join(dir, "later")
	wantMutation(t, env, 0, nil, "collect", root, later, "2021-01-01")
	if got := readT(t, filepath.Join(later, "mutants.tsv")); got != "" {
		t.Errorf("mutants.tsv of an unchanged window: %q", got)
	}
	for _, f := range []string{"gremlins.args", "pnpm.args"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("a tool ran on an unchanged window: %s (%v)", f, err)
		}
	}
}

func TestMutationCollectSetupRemediation(t *testing.T) {
	t.Parallel()
	// A missing tool and a workspace not set up for Stryker fail with a remediation.
	root, dir, env := mutFake(t)
	out := filepath.Join(dir, "out")
	// A failed run leaves no earlier report behind for make mutation-scores to show as current.
	writeLines(t, out, "mutants.tsv", "stale")
	wantMutation(t, []string{"PATH=" + gitOnly(t)}, 2, []string{"gremlins not found: run make setup"}, "collect", root, out, mutSince)
	if _, err := os.Stat(filepath.Join(out, "mutants.tsv")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a stale mutants.tsv survives a failed run: %v", err)
	}
	writeLines(t, root, "packages/api-client/package.json", `{"scripts":{"test":"vitest run"}}`)
	writeLines(t, root, "packages/api-client/src/client.ts", "x")
	commitAt(t, root, mutNew, "client")
	wantMutation(t, env, 2, []string{"packages/api-client has a test script but no mutation script", `"mutation": "stryker run"`,
		"@stryker-mutator/vitest-runner", "stryker.config.json copied from apps/web"}, "collect", root, out, mutSince)
	if err := os.Remove(filepath.Join(root, "packages/api-client/package.json")); err != nil {
		t.Fatal(err)
	}
	wantMutation(t, append(env, "FAKE_PNPM_FAIL=sh: stryker: command not found"), 2,
		[]string{`apps/web cannot run stryker: add "mutation": "stryker run"`}, "collect", root, out, mutSince)
	if err := os.Remove(filepath.Join(root, "apps/web/stryker.config.json")); err != nil {
		t.Fatal(err)
	}
	wantMutation(t, env, 2, []string{"apps/web has no stryker.config.json"}, "collect", root, out, mutSince)
}

func TestMutationCollectLoosenedConfig(t *testing.T) {
	t.Parallel()
	// A loosened stryker config and a package.json it cannot read fail closed.
	root, dir, env := mutFake(t)
	out := filepath.Join(dir, "out")
	writeLines(t, root, "apps/web/stryker.config.json", `{"thresholds":{"break":50},"excludedMutations":["StringLiteral"]}`)
	wantMutation(t, env, 2, []string{"apps/web/stryker.config.json sets thresholds.break, excludedMutations"}, "collect", root, out, mutSince)
	// Keys match exactly, as in JavaScript: a second key that differs in case does not hide the first.
	writeLines(t, root, "apps/web/stryker.config.json",
		`{"thresholds":{"break":50,"Break":null},"excludedMutations":["StringLiteral"],"ExcludedMutations":null}`)
	wantMutation(t, env, 2, []string{"apps/web/stryker.config.json sets thresholds.break, excludedMutations"}, "collect", root, out, mutSince)
	writeLines(t, root, "apps/web/stryker.config.json", `{"thresholds":"x","excludedMutations":null,"mutator":{"excludedMutations":null}}`)
	wantMutation(t, env, 0, nil, "collect", root, out, mutSince)
	writeLines(t, root, "apps/web/stryker.config.json", `{`)
	wantMutation(t, env, 2, []string{"unparseable apps/web/stryker.config.json: unexpected end of JSON input"}, "collect", root, out, mutSince)
	writeLines(t, root, "apps/web/stryker.config.json", `null`)
	wantMutation(t, env, 2, []string{"unparseable apps/web/stryker.config.json: not an object"}, "collect", root, out, mutSince)
	writeLines(t, root, "apps/web/stryker.config.json", `{"testRunner":"vitest"}`)
	writeLines(t, root, "packages/domain/package.json", `{"scripts":`)
	wantMutation(t, env, 2, []string{"cannot read packages/domain/package.json: unexpected end of JSON input"}, "collect", root, out, mutSince)
	// A package.json that is not an object, or whose scripts are, fails; null scripts are no tests.
	for _, pkg := range []string{`null`, `{"scripts":"x"}`, `{"scripts":[]}`} {
		writeLines(t, root, "packages/domain/package.json", pkg)
		wantMutation(t, env, 2, []string{`packages/domain/package.json is not an object with an object or null "scripts"`}, "collect", root, out, mutSince)
	}
	writeLines(t, root, "packages/domain/package.json", `{"scripts":null}`)
	wantMutation(t, env, 0, nil, "collect", root, out, mutSince)
}

func TestMutationCollectRunFails(t *testing.T) {
	t.Parallel()
	// A failing run fails with the test output; an unparseable report or a file outside the selection fails closed.
	root, dir, env := mutFake(t)
	out := filepath.Join(dir, "out")
	got := wantMutation(t, append(env, "FAKE_GREMLINS_FAIL=1"), 1, []string{"--- FAIL: TestA",
		"gremlins failed in apps/api (cd apps/api && go test -short ./... shows a test failure; otherwise run make setup)\n"},
		"collect", root, out, mutSince)
	if strings.Contains(got, "tests fail") {
		t.Errorf("the exit-1 marker leaks into the message:\n%s", got)
	}
	if got := readT(t, filepath.Join(out, "run.log")); got != "--- FAIL: TestA\n" {
		t.Errorf("run.log: %q", got)
	}
	// run.log is new per run and keeps every tool's output.
	wantMutation(t, append(env, "FAKE_PNPM_FAIL=FAIL src/App.test.tsx"), 1, []string{"FAIL src/App.test.tsx",
		"pnpm run mutation failed in apps/web"}, "collect", root, out, mutSince)
	if got := readT(t, filepath.Join(out, "run.log")); got != "FAIL src/App.test.tsx\n" {
		t.Errorf("run.log: %q", got)
	}
	writeLines(t, dir, "gremlins.json", `{"files":[{"file_name":"internal/b/b.go","mutations":[]}]}`)
	wantMutation(t, env, 2, []string{"unparseable gremlins report", "a file outside the selection: apps/api/internal/b/b.go"},
		"collect", root, out, mutSince)
	writeLines(t, dir, "gremlins.json", `{"files":[{"file_name":"internal/a/a.go","mutations":[{"type":"X","status":"MAYBE","line":1,"column":1}]}]}`)
	wantMutation(t, env, 2, []string{"unparseable gremlins report", `"line":1,"column":1`}, "collect", root, out, mutSince)
	writeLines(t, dir, "stryker.json", "not json")
	writeLines(t, dir, "gremlins.json", `{"files":[]}`)
	wantMutation(t, env, 2, []string{"unparseable Stryker report"}, "collect", root, out, mutSince)
}
