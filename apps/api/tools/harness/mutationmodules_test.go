package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMutationCollectHarnessModule(t *testing.T) {
	t.Parallel()
	// The harness's own module is mutated as API_DIR is, in its own directory and with HARNESS_TEST_REPO: gremlins
	// runs its tests in a copy of the module, outside the repository they read (ADR 0052).
	root, dir, env := mutFake(t)
	writeLines(t, root, "apps/api/tools/harness/go.mod", "module example.com/harness")
	writeLines(t, root, "apps/api/tools/harness/crap.go", "package main")
	writeLines(t, root, "apps/api/tools/harness/main_test.go", "package main")
	commitAt(t, root, mutNew, "harness")
	writeLines(t, root, "apps/api/tools/harness/main.go", "package main")
	commitAt(t, root, "2021-06-01T00:00:00Z", "main")
	writeLines(t, dir, "harness.json", `{"go_module":"example.com/harness","files":[{"file_name":"main.go","mutations":[`,
		`{"type":"CONDITIONALS_NEGATION","status":"LIVED","line":3,"column":5}]}]}`)
	out := filepath.Join(dir, "out")
	wantMutation(t, append(env, "FAKE_GREMLINS="+filepath.Join(dir, "harness.json")), 0, nil, "collect", root, out, "2021-01-01")
	if got, want := readT(t, filepath.Join(out, "mutants.tsv")), "apps/api/tools/harness\tapps/api/tools/harness/main.go:3:5\tCONDITIONALS_NEGATION\tsurvived\n"; got != want {
		t.Errorf("mutants.tsv:\n%s\nwant:\n%s", got, want)
	}
	args := strings.Split(readT(t, filepath.Join(dir, "gremlins.args")), "\n")
	for _, e := range []string{`^crap\.go$`, `^main_test\.go$`} {
		if !slices.Contains(args, e) {
			t.Errorf("gremlins args lack the exclude %s: %q", e, args)
		}
	}
	if slices.Contains(args, `^main\.go$`) {
		t.Errorf("gremlins excludes the changed file: %q", args)
	}
	got, err := filepath.EvalSymlinks(readT(t, filepath.Join(dir, "gremlins.args.dir")))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := filepath.EvalSymlinks(filepath.Join(root, "apps/api/tools/harness")); err != nil || got != want {
		t.Errorf("gremlins ran in %s, want %s (%v)", got, want, err)
	}
	if got, want := readT(t, filepath.Join(dir, "gremlins.env")), "HARNESS_TEST_REPO="+root+"\nGOFLAGS=-short"; got != want {
		t.Errorf("gremlins env: %q, want %q", got, want)
	}
}

func TestMutationCollectBothGoModules(t *testing.T) {
	t.Parallel()
	// API_DIR and the harness are two gremlins runs into one output directory: their rows add up, and a run that
	// writes no report (gremlins v0.6.0 writes none when it makes no mutants) never reads the other module's.
	root, dir, env := mutFake(t)
	writeLines(t, root, "apps/api/tools/harness/go.mod", "module example.com/harness")
	writeLines(t, root, "apps/api/tools/harness/main.go", "package main")
	commitAt(t, root, mutNew, "harness")
	writeLines(t, dir, "harness.json", `{"go_module":"example.com/harness","files":[{"file_name":"main.go","mutations":[`,
		`{"type":"CONDITIONALS_NEGATION","status":"KILLED","line":3,"column":5}]}]}`)
	out := filepath.Join(dir, "out")
	wantMutation(t, append(env, "FAKE_GREMLINS_IN_harness="+filepath.Join(dir, "harness.json")), 0, nil, "collect", root, out, mutOld)
	tsv := readT(t, filepath.Join(out, "mutants.tsv"))
	for _, want := range []string{"apps/api\tapps/api/internal/a/a.go:3:5\tCONDITIONALS_NEGATION\tsurvived\n",
		"apps/api/tools/harness\tapps/api/tools/harness/main.go:3:5\tCONDITIONALS_NEGATION\tkilled\n"} {
		if !strings.Contains(tsv, want) {
			t.Errorf("mutants.tsv lacks %q:\n%s", want, tsv)
		}
	}
	wantMutation(t, append(env, "FAKE_GREMLINS_IN_harness="), 2, []string{"gremlins.json: open", "no such file"}, "collect", root, out, mutOld)
}

func TestRepoRootPrefersTheRepository(t *testing.T) { // not parallel: t.Setenv
	if os.Getenv("HARNESS_TEST_REPO") != "" {
		t.Skip("HARNESS_TEST_REPO is set: gremlins' copy of the module, which has no repository above it")
	}
	elsewhere := t.TempDir()
	t.Setenv("HARNESS_TEST_REPO", elsewhere)
	if got := repoRoot(t); got == elsewhere {
		t.Errorf("repoRoot is HARNESS_TEST_REPO %s inside the repository", got)
	}
}
