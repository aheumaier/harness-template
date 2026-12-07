package main

import (
	"strings"
	"testing"
)

// baseRepo is a repo with one commit on main.
func baseRepo(t *testing.T) string {
	t.Helper()
	dir := linkRepo(t, map[string][]string{"x": {"x"}})
	commitAll(t, dir, "base")
	return dir
}

func TestMergeBaseRefPrefersOriginMain(t *testing.T) {
	t.Parallel()
	dir := baseRepo(t)
	if code, out, _ := runAt(t, dir, []string{"merge-base", "--ref"}); code != 0 || out != "main\n" {
		t.Fatalf("no origin/main: exit %d, %q; want main", code, out)
	}
	gitT(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if code, out, _ := runAt(t, dir, []string{"merge-base", "--ref"}); code != 0 || out != "origin/main\n" {
		t.Fatalf("with origin/main: exit %d, %q; want origin/main", code, out)
	}
}

func TestMergeBasePrintsTheMergeBase(t *testing.T) {
	t.Parallel()
	dir := baseRepo(t)
	gitT(t, dir, "checkout", "-qb", "feature")
	writeLines(t, dir, "y", "y")
	commitAll(t, dir, "feature")
	code, out, stderr := runAt(t, dir, []string{"merge-base"}, "BASE_REF=main")
	want, err := testWorld(t, nil).git(dir, "rev-parse", "main")
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) {
		t.Fatalf("exit %d, %q (stderr %q); want %q", code, out, stderr, want)
	}
}

func TestMergeBaseFailsClosed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, ref, want string
		orphan          bool
	}{
		{name: "BASE_REF does not resolve", ref: "nope", want: "BASE_REF 'nope' is not a commit in this clone"},
		{name: "no merge base (unrelated or shallow history)", ref: "main", orphan: true,
			want: "HEAD and BASE_REF 'main' have no merge base: fetch full history"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := baseRepo(t)
			if tt.orphan {
				gitT(t, dir, "checkout", "-q", "--orphan", "other")
				commitAll(t, dir, "other")
			}
			code, out, stderr := runAt(t, dir, []string{"merge-base"}, "BASE_REF="+tt.ref)
			if code != 2 || out != "" || !strings.Contains(stderr, tt.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit 2 and %q", code, out, stderr, tt.want)
			}
		})
	}
}

func TestMergeBaseUsage(t *testing.T) {
	t.Parallel()
	dir := baseRepo(t)
	for _, args := range [][]string{{"--ref", "x"}, {"main"}} {
		code, _, stderr := runAt(t, dir, append([]string{"merge-base"}, args...))
		if code != exitUsage || !strings.Contains(stderr, "harness merge-base [--ref]") {
			t.Errorf("%v: exit %d, stderr %q; want %d and the usage", args, code, stderr, exitUsage)
		}
	}
}

// The Makefile spells the default BASE_REF in plain git (make expands it before it can build the binary): it must
// stay the rule of merge-base --ref.
func TestMakeBaseRefIsMergeBaseRef(t *testing.T) {
	t.Parallel()
	dir := makeSandbox(t)
	writeLines(t, dir, "base.mk", "print-base: ; @echo $(BASE_REF)")
	for _, origin := range []bool{false, true} {
		if origin {
			gitT(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
		}
		_, want, _ := runAt(t, dir, []string{"merge-base", "--ref"})
		if code, out, _ := execInput(t, dir, noOuterMake, "", "make", "-s", "-f", "Makefile", "-f", "base.mk", "print-base"); code != 0 || out != want {
			t.Errorf("origin/main %v: make printed %q (exit %d); merge-base --ref %q", origin, out, code, want)
		}
	}
}
