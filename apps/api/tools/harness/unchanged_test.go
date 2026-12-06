package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scopeRepo is a repo on branch feature whose main holds the real protected-paths.txt, a script, a Go file and
// a Makefile (a harness file). BASE_REF=main goes with it: not the caller's (make check BASE_REF=HEAD would hide
// committed changes).
func scopeRepo(t *testing.T) string {
	t.Helper()
	dir := sandbox(t, protectedPathsFile)
	writeLines(t, dir, "scripts/tool.sh", "echo hi")
	writeLines(t, dir, "apps/api/a.go", "package api")
	writeLines(t, dir, "Makefile", "check:")
	commitAll(t, dir, "base")
	gitT(t, dir, "checkout", "-qb", "feature")
	return dir
}

func TestUnchangedSkipsWhenOnlyOtherFilesChanged(t *testing.T) {
	t.Parallel()
	dir := scopeRepo(t)
	add(t, dir, "apps/api/a.go", "// x")
	commitAll(t, dir, "change")
	add(t, dir, "apps/api/a.go", "// y")               // unstaged
	writeLines(t, dir, "apps/api/b.go", "package api") // untracked
	// HARNESS_SCOPE unset (make check) or set to changed (the ci.yml gen-check gate)
	for _, scope := range []string{"", "changed"} {
		if code, _, stderr := runAt(t, dir, []string{"unchanged", "*.sh"}, "BASE_REF=main", "HARNESS_SCOPE="+scope); code != 0 {
			t.Fatalf("HARNESS_SCOPE=%q: exit %d, stderr %q; want 0 (skip)", scope, code, stderr)
		}
	}
}

func TestUnchangedRuns(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(t *testing.T, dir string)
		env    []string
	}{
		{name: "a matching file changed, committed", change: func(t *testing.T, dir string) {
			add(t, dir, "scripts/tool.sh", "echo 1")
			commitAll(t, dir, "change")
		}},
		{name: "a matching file changed, staged", change: func(t *testing.T, dir string) {
			add(t, dir, "scripts/tool.sh", "echo 2")
			gitT(t, dir, "add", "scripts/tool.sh")
		}},
		{name: "a matching file changed, unstaged", change: func(t *testing.T, dir string) {
			add(t, dir, "scripts/tool.sh", "echo 3")
		}},
		{name: "a matching file is untracked", change: func(t *testing.T, dir string) {
			writeLines(t, dir, "apps/new.sh", "echo new")
		}},
		{name: "a harness file changed, whatever the pathspecs", change: func(t *testing.T, dir string) {
			writeLines(t, dir, "Makefile", "check:", "\t@true")
		}},
		{name: "scope full (make check-all, CI)", env: []string{"HARNESS_SCOPE=full"}},
		{name: "no merge base (fails closed)", env: []string{"BASE_REF=no-such-ref"}},
		{name: "no protected-paths.txt (fails closed)", change: func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, protectedPathsFile)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := scopeRepo(t)
			if tt.change != nil {
				tt.change(t, dir)
			}
			env := append([]string{"BASE_REF=main"}, tt.env...)
			// The gate prints nothing: git's own error here would mean a failed step went unchecked.
			if code, _, stderr := runAt(t, dir, []string{"unchanged", "*.sh"}, env...); code != 1 || stderr != "" {
				t.Fatalf("exit %d, stderr %q; want 1 (run) and no stderr", code, stderr)
			}
		})
	}
}

// From a subdirectory that ships its own (empty) protected-paths.txt, like a fixture's files/, the gate still
// judges the repo's top level: a changed Makefile there means run.
func TestUnchangedJudgesTheTopLevelFromASubdirectory(t *testing.T) {
	t.Parallel()
	dir := scopeRepo(t)
	gitT(t, dir, "checkout", "-q", "main")
	writeLines(t, dir, "fixture/"+protectedPathsFile, "# none")
	commitAll(t, dir, "fixture")
	gitT(t, dir, "checkout", "-q", "feature")
	gitT(t, dir, "merge", "-q", "main")
	writeLines(t, dir, "Makefile", "check:", "\t@true")
	if code, _, stderr := runAt(t, filepath.Join(dir, "fixture"), []string{"unchanged", "*.sh"}, "BASE_REF=main"); code != 1 {
		t.Fatalf("exit %d, stderr %q; want 1 (run)", code, stderr)
	}
}

func TestUnchangedNeedsAPathspec(t *testing.T) {
	t.Parallel()
	dir := scopeRepo(t)
	code, _, stderr := runAt(t, dir, []string{"unchanged"}, "BASE_REF=main")
	if code != exitUsage || !strings.Contains(stderr, "harness unchanged <pathspec>...") {
		t.Fatalf("exit %d, stderr %q; want %d and the usage", code, stderr, exitUsage)
	}
}

// makeWith runs make in the repo on the real Makefile plus lines (make 3.81 has no --eval) and returns its
// output; a failing make fails the test.
func makeWith(t *testing.T, env []string, target string, lines ...string) string {
	t.Helper()
	root := repoRoot(t)
	mk := filepath.Join(t.TempDir(), "scope.mk")
	writeLines(t, filepath.Dir(mk), filepath.Base(mk), append([]string{"include " + filepath.Join(root, "Makefile")}, lines...)...)
	code, out := execIn(t, root, env, "make", "-C", root, "-f", mk, target)
	if code != 0 {
		t.Fatalf("make %s: exit %d\n%s", target, code, out)
	}
	return out
}

func TestMakeCheckAllRunsInScopeFull(t *testing.T) {
	t.Parallel()
	echo := []string{
		`check: ; @echo "scope=$${HARNESS_SCOPE-}. count=$(GO_TEST_COUNT). dc=$(DEPCRUISE_CACHE). turbo=$(TURBO_FORCE)."`,
		"check-all: ; @true",
	}
	for _, tt := range []struct {
		name, target string
		env          []string
		want         string
	}{
		{"check-all exports HARNESS_SCOPE=full to check, which then runs uncached", "check-all", nil,
			"scope=full. count=-count=1. dc=. turbo=--force."},
		{"check alone runs cached", "check", nil, "scope=. count=. dc=--cache node_modules/.cache/depcruise. turbo=."},
		{"check in scope changed runs cached", "check", []string{"HARNESS_SCOPE=changed"}, "count=. dc=--cache"},
		{"check in any other scope runs uncached", "check", []string{"HARNESS_SCOPE=ful"}, "count=-count=1. dc=. turbo=--force."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if out := makeWith(t, tt.env, tt.target, echo...); !strings.Contains(out, tt.want) {
				t.Fatalf("output %q; want it to contain %q", out, tt.want)
			}
		})
	}
}

func TestMakeHarnessDeterminismRunsInScopeFull(t *testing.T) {
	t.Parallel()
	out := makeWith(t, nil, "harness-determinism", `harness-determinism: ; @echo "scope=$${HARNESS_SCOPE-}."`)
	if !strings.Contains(out, "scope=full.") {
		t.Fatalf("output %q; want scope=full.", out)
	}
}
