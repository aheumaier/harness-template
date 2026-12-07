package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cases of scripts/test/check-specs.bats (same names, inputs, finding lines and exit codes), then the cases the
// port adds: the config/tree split of HARNESS_ROOT, the grep -r details and each fail-closed branch.

// checkSpecsProtected is the part of protected-paths.txt the cases rely on: harness files under apps/.
var checkSpecsProtected = []string{"# harness files", "*.golangci.yml config", "apps/api/tools/analyzers/* config", "scripts/harness/* config"}

// checkSpecsStep changes the sandbox, then runs check-specs on it with BASE_REF=main and env, and wants code, exactly
// the stdout lines out and a stderr holding errs ("": empty).
type checkSpecsStep struct {
	do   func(t *testing.T, dir string)
	env  []string
	code int
	out  []string
	errs string
}

// checkSpecsRepo is the bats setup: the template layout (layout given, else templateLayout), the protected paths,
// apps/web/x and docs/x committed on main, and branch work checked out.
func checkSpecsRepo(t *testing.T, layout ...string) string {
	t.Helper()
	if layout == nil {
		layout = templateLayout
	}
	dir := gitRepo(t, "main")
	writeLines(t, dir, layoutFile, layout...)
	writeLines(t, dir, protectedPathsFile, checkSpecsProtected...)
	writeLines(t, dir, "apps/web/x", "x")
	writeLines(t, dir, "docs/x", "x")
	commitAll(t, dir, "base")
	gitT(t, dir, "checkout", "-qb", "work")
	return dir
}

// checkSpecsRun runs the steps one after another in dir, with own as <root> ("" is dir itself).
func checkSpecsRun(t *testing.T, dir, own string, steps []checkSpecsStep) {
	t.Helper()
	if own == "" {
		own = "."
	}
	for i, s := range steps {
		if s.do != nil {
			s.do(t, dir)
		}
		code, stdout, stderr := runAt(t, dir, []string{"check-specs", own}, append([]string{"BASE_REF=main"}, s.env...)...)
		want := ""
		if s.out != nil {
			want = strings.Join(s.out, "\n") + "\n"
		}
		if code != s.code || stdout != want || (s.errs == "") != (stderr == "") || !strings.Contains(stderr, s.errs) {
			t.Fatalf("step %d: exit %d, want %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s\nwant it to hold %q", i, code, s.code, stdout, want, stderr, s.errs)
		}
	}
}

// checkSpecsAdd appends lines to the sandbox file p; checkSpecsCommit commits everything with subject.
func checkSpecsAdd(p string, lines ...string) func(*testing.T, string) {
	return func(t *testing.T, dir string) { t.Helper(); add(t, dir, p, lines...) }
}

func checkSpecsCommit(subject string, then ...func(*testing.T, string)) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		for _, f := range then {
			f(t, dir)
		}
		commitAll(t, dir, subject)
	}
}

const (
	checkSpecsFeatLine = "a feat change touches product code (apps/* api/*) but adds or changes no committed specs/<NNN-slug>/ " +
		"(write it with /speckit-specify and commit it, or label the PR no-spec-needed) [specs-required-for-features]"
	checkSpecsOpenMsg = ": open NEEDS CLARIFICATION (resolve it with /speckit-clarify) [specs-structure]"
)

func TestCheckSpecs(t *testing.T) {
	t.Parallel()
	banner := checkSpecsCommit("feat(web): add banner", checkSpecsAdd("apps/web/y", "y"))
	tests := []struct {
		name   string
		layout []string
		steps  []checkSpecsStep
	}{
		{name: "passes without specs", steps: []checkSpecsStep{{}}},
		{name: "passes a complete spec", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			add(t, dir, "specs/001-user-signup/spec.md", "# Spec")
			add(t, dir, "specs/001-user-signup/plan.md", "# Plan")
			add(t, dir, "specs/001-user-signup/tasks.md", "# Tasks")
		}}}},
		{name: "flags a bad name, a duplicate number, a missing spec.md and tasks.md without plan.md", steps: []checkSpecsStep{{
			do: func(t *testing.T, dir string) {
				add(t, dir, "specs/Signup/spec.md", "# Spec")
				add(t, dir, "specs/001-a/spec.md", "# Spec")
				add(t, dir, "specs/001-b/tasks.md", "# Tasks")
			}, code: 1, out: []string{
				"specs/001-b: number 001 is used by another spec [specs-structure]",
				"specs/001-b: no spec.md [specs-structure]",
				"specs/001-b: tasks.md without plan.md [specs-structure]",
				"specs/Signup: name is not NNN-kebab-slug (create it with /speckit-specify) [specs-structure]",
			}}}},
		{name: "flags an open NEEDS CLARIFICATION with file and line", steps: []checkSpecsStep{{
			do: func(t *testing.T, dir string) {
				add(t, dir, "specs/002-x/spec.md", "# Spec", "- FR-1: [NEEDS CLARIFICATION: which auth?]")
				add(t, dir, "specs/002-x/plan.md", "# Plan", "**Testing**: NEEDS CLARIFICATION")
			}, code: 1, out: []string{"specs/002-x/plan.md:2" + checkSpecsOpenMsg, "specs/002-x/spec.md:2" + checkSpecsOpenMsg}}}},
		{name: "the /speckit-specify checklist and a resolved research note are not open clarifications", steps: []checkSpecsStep{{
			do: func(t *testing.T, dir string) {
				add(t, dir, "specs/002-x/spec.md", "# Spec")
				add(t, dir, "specs/002-x/checklists/requirements.md", "- [x] No [NEEDS CLARIFICATION] markers remain")
				add(t, dir, "specs/002-x/research.md", "Resolves every NEEDS CLARIFICATION in plan.md.")
			}}}},
		{name: "a feat commit touching apps/ needs a spec", steps: []checkSpecsStep{{do: banner, code: 1, out: []string{checkSpecsFeatLine}}}},
		{name: "product code is layout.env's PRODUCT_GLOBS", layout: withLayout("PRODUCT_GLOBS", "services/*"), steps: []checkSpecsStep{
			{do: banner},
			{do: checkSpecsCommit("feat(core): add thing", checkSpecsAdd("services/core/y", "y")), code: 1,
				out: []string{strings.Replace(checkSpecsFeatLine, "(apps/* api/*)", "(services/*)", 1)}},
		}},
		{name: "a feat commit touching apps/ passes with a spec, or with NO_SPEC_NEEDED=1", steps: []checkSpecsStep{
			{do: banner, env: []string{"NO_SPEC_NEEDED=1"}},
			{do: checkSpecsAdd("specs/003-banner/spec.md", "# Spec"), code: 1, out: []string{checkSpecsFeatLine}}, // CI sees only committed files
			{do: checkSpecsCommit("docs(specs): banner spec")},
		}},
		{name: "a feat touching api/ needs a spec; deleting a spec does not count", steps: []checkSpecsStep{{
			do: func(t *testing.T, dir string) {
				checkSpecsCommit("docs(specs): old", checkSpecsAdd("specs/001-old/spec.md", "# Spec"))(t, dir)
				gitT(t, dir, "branch", "-f", "main")
				add(t, dir, "api/openapi.yaml", "openapi: 3.1.0")
				gitT(t, dir, "rm", "-rq", "specs/001-old")
				commitAll(t, dir, "feat(api): add orders")
			}, code: 1, out: []string{checkSpecsFeatLine}}}},
		{name: "a feat PR title counts as a feat", steps: []checkSpecsStep{
			{do: checkSpecsCommit("fix(web): banner", checkSpecsAdd("apps/web/y", "y"))},
			{env: []string{"PR_TITLE=feat(web): banner"}, code: 1, out: []string{checkSpecsFeatLine}},
		}},
		{name: "feat outside apps/ and api/, and fix inside, need no spec", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			checkSpecsCommit("feat(docs): new guide", checkSpecsAdd("docs/y", "y"))(t, dir)
			checkSpecsCommit("fix(web): typo", checkSpecsAdd("apps/web/y", "y"))(t, dir)
		}}}},
		{name: "flags a symlinked spec dir and an OpenAPI document in a spec", steps: []checkSpecsStep{{
			do: func(t *testing.T, dir string) {
				checkSpecsLink(t, "/", filepath.Join(dir, "specs/004-x"))
				add(t, dir, "specs/005-y/spec.md", "# Spec")
				add(t, dir, "specs/005-y/contracts/api.yaml", "openapi: 3.1.0")
				add(t, dir, "specs/005-y/contracts/notes.yaml", "operations: [listOrders]")
			}, code: 1, out: []string{
				"specs/004-x: is a symlink, not a directory [specs-structure]",
				"specs/005-y/contracts/api.yaml: is an OpenAPI document: change api/openapi.yaml instead and describe the change here [specs-structure]",
			}}}},
		{name: "a feat touching only harness files under apps/ needs no spec", steps: []checkSpecsStep{
			{do: checkSpecsCommit("feat(analyzers): add a linter", checkSpecsAdd("apps/api/.golangci.yml", "linters: {}"),
				checkSpecsAdd("apps/api/tools/analyzers/x.go", "package x"))},
			{do: checkSpecsCommit("feat(web): banner", checkSpecsAdd("apps/web/y", "y")), code: 1, out: []string{checkSpecsFeatLine}},
		}},
		{name: "exits 2 without a base", steps: []checkSpecsStep{{env: []string{"BASE_REF=nope"}, code: 2,
			errs: "harness check-specs: BASE_REF 'nope' is not a commit in this clone"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkSpecsRun(t, checkSpecsRepo(t, tt.layout...), "", tt.steps)
		})
	}
}

// dropObject removes the loose object rev names from the repository dir, so git fails to read it.
func dropObject(t *testing.T, dir, rev string) {
	t.Helper()
	code, sha := execIn(t, dir, nil, "git", "rev-parse", rev)
	if code != 0 {
		t.Fatalf("git rev-parse %s: %s", rev, sha)
	}
	sha = strings.TrimSpace(sha)
	if err := os.Remove(filepath.Join(dir, ".git/objects", sha[:2], sha[2:])); err != nil {
		t.Fatal(err)
	}
}

// checkSpecsLock takes away all access to the sandbox path p. Root reads it anyway, so the test is skipped there.
func checkSpecsLock(t *testing.T, dir, p string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a path without permissions")
	}
	if err := os.Chmod(filepath.Join(dir, p), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, p), 0o755) }) // else t.TempDir cannot remove a directory
}

// checkSpecsLink makes the symlink link to target, its directory first.
func checkSpecsLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// TestCheckSpecsHarnessRoot: the config (layout.env, protected-paths.txt) comes from <root>, the specs and the commits
// from HARNESS_ROOT, as CI runs the base branch's binary against the PR head.
func TestCheckSpecsHarnessRoot(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		layout []string
		pr     []string // more lines for the PR head's protected-paths.txt
		steps  []checkSpecsStep
	}{
		// bats: "reads the tree in HARNESS_ROOT, not the script's own checkout"
		{name: "reads the tree in HARNESS_ROOT, not the script's own checkout", layout: templateLayout,
			steps: []checkSpecsStep{{code: 1, out: []string{checkSpecsFeatLine}}}},
		{name: "reads layout.env from <root>, not from HARNESS_ROOT", layout: withLayout("PRODUCT_GLOBS", "services/*"),
			steps: []checkSpecsStep{{}}},
		{name: "reads protected-paths.txt from <root>, not from HARNESS_ROOT", layout: templateLayout, pr: []string{"apps/web/* config"},
			steps: []checkSpecsStep{{code: 1, out: []string{checkSpecsFeatLine}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pr := checkSpecsRepo(t)
			checkSpecsCommit("feat(web): add banner", checkSpecsAdd("apps/web/y", "y"), checkSpecsAdd(protectedPathsFile, tt.pr...))(t, pr)
			own := t.TempDir() // no git and a bad spec dir: neither may be read
			writeLines(t, own, layoutFile, tt.layout...)
			writeLines(t, own, protectedPathsFile, checkSpecsProtected...)
			writeLines(t, own, "specs/Bad/spec.md", "# Spec")
			for i := range tt.steps {
				tt.steps[i].env = append(tt.steps[i].env, "HARNESS_ROOT="+pr)
			}
			checkSpecsRun(t, own, own, tt.steps)
		})
	}
}

// TestCheckSpecsGrep: the specs/*/ glob and the two grep -r calls, link for link and directory for directory.
func TestCheckSpecsGrep(t *testing.T) {
	t.Parallel()
	dir := checkSpecsRepo(t)
	outside := t.TempDir()
	writeLines(t, outside, "x.md", "[NEEDS CLARIFICATION: outside]")
	writeLines(t, outside, "api.yaml", "openapi: 3.1.0")
	writeLines(t, dir, "specs/.hidden/x.md", "[NEEDS CLARIFICATION: hidden]")               // the glob skips hidden entries
	checkSpecsLink(t, filepath.Join(outside, "x.md"), filepath.Join(dir, "specs/006-file")) // a link to a file: not matched
	checkSpecsLink(t, filepath.Join(dir, "gone"), filepath.Join(dir, "specs/007-gone"))     // a dangling link: not matched
	writeLines(t, dir, "specs/0001-a/spec.md", "# Spec")                                    // 0001 is not 001
	writeLines(t, dir, "specs/001-a/spec.md", "# Spec", "x", "a: NEEDS CLARIFICATION \r")
	writeLines(t, dir, "specs/001-a/.notes/x.md", "[NEEDS CLARIFICATION: in a hidden dir]")
	writeLines(t, dir, "specs/001-a/sub/checklists/y.md", "[NEEDS CLARIFICATION: listed]") // checklists at any depth
	writeLines(t, dir, "specs/001-a/checklists/api.json", `  "openapi" : "3.1.0"`)         // but not for OpenAPI
	writeLines(t, dir, "specs/001-a/c.yml", "x: 1", "  openapi: 3.1.0")                    // indented YAML key: not a document
	writeLines(t, dir, "specs/001-a/n.txt", "[NEEDS CLARIFICATION: not markdown]")
	checkSpecsLink(t, filepath.Join(outside, "x.md"), filepath.Join(dir, "specs/001-a/link.md"))
	checkSpecsLink(t, filepath.Join(outside, "api.yaml"), filepath.Join(dir, "specs/001-a/link.yaml"))
	checkSpecsLink(t, outside, filepath.Join(dir, "specs/001-a/linkdir"))
	checkSpecsLink(t, filepath.Join(outside, "x.md"), filepath.Join(dir, "specs/008-z/spec.md")) // -f follows links
	writeLines(t, dir, "specs/010-d/spec.md/x", "x")                                             // -f: a directory is no spec.md
	writeLines(t, dir, "specs/011-a_b/spec.md", "# Spec")                                        // the name is anchored at its end
	writeLines(t, dir, "specs/x012-a/spec.md", "# Spec")                                         // and at its start
	checkSpecsRun(t, dir, "", []checkSpecsStep{{code: 1, out: []string{
		"specs/001-a/.notes/x.md:1" + checkSpecsOpenMsg,
		"specs/001-a/spec.md:3" + checkSpecsOpenMsg,
		"specs/001-a/checklists/api.json: is an OpenAPI document: change api/openapi.yaml instead and describe the change here [specs-structure]",
		"specs/010-d: no spec.md [specs-structure]",
		"specs/011-a_b: name is not NNN-kebab-slug (create it with /speckit-specify) [specs-structure]",
		"specs/x012-a: name is not NNN-kebab-slug (create it with /speckit-specify) [specs-structure]",
	}}})
}

// TestCheckSpecsFeat: what counts as a feat, and a feat PR title over no product code.
func TestCheckSpecsFeat(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		steps []checkSpecsStep
	}{
		{name: "a feat PR title over no product code needs no spec", steps: []checkSpecsStep{
			{do: checkSpecsCommit("docs: guide", checkSpecsAdd("docs/y", "y")), env: []string{"PR_TITLE=feat(docs): guide"}},
		}},
		{name: "any line of PR_TITLE counts, as for grep", steps: []checkSpecsStep{
			{do: checkSpecsCommit("fix(web): banner", checkSpecsAdd("apps/web/y", "y")), env: []string{"PR_TITLE= feat: x\nfix: y"}},
			{env: []string{"PR_TITLE=fix: y\nfeat!: x"}, code: 1, out: []string{checkSpecsFeatLine}},
		}},
		{name: "a breaking feat without a scope and a subject after blanks count", steps: []checkSpecsStep{
			{do: checkSpecsCommit("feat!: banner", checkSpecsAdd("apps/web/y", "y")), code: 1, out: []string{checkSpecsFeatLine}},
			{do: checkSpecsCommit("docs(specs): x", checkSpecsAdd("specs/009-x/spec.md", "# Spec"))},
			{do: checkSpecsCommit("\tfeat(web): more", checkSpecsAdd("apps/web/z", "z")), env: []string{"BASE_REF=HEAD~1"}, code: 1, out: []string{checkSpecsFeatLine}},
		}},
		{name: "NO_SPEC_NEEDED skips the feature rule only", steps: []checkSpecsStep{
			{do: checkSpecsCommit("feat(web): banner", checkSpecsAdd("apps/web/y", "y"), checkSpecsAdd("specs/Bad/spec.md", "# Spec")),
				env: []string{"NO_SPEC_NEEDED=1"}, code: 1, out: []string{"specs/Bad: name is not NNN-kebab-slug (create it with /speckit-specify) [specs-structure]"}},
		}},
		// An evil merge: the merge commit itself changes product code, so only --no-merges keeps it out.
		{name: "a feat merge commit is not read", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			gitT(t, dir, "checkout", "-qb", "side", "main")
			checkSpecsCommit("docs: side", checkSpecsAdd("docs/z", "z"))(t, dir)
			gitT(t, dir, "checkout", "-q", "work")
			checkSpecsCommit("docs: work", checkSpecsAdd("docs/y", "y"))(t, dir)
			gitT(t, dir, "merge", "-q", "--no-ff", "--no-commit", "side")
			checkSpecsCommit("feat(web): merge side", checkSpecsAdd("apps/web/y", "y"))(t, dir)
		}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkSpecsRun(t, checkSpecsRepo(t), "", tt.steps)
		})
	}
}

// TestCheckSpecsFails: each branch that fails closed (exit 2), and the two the script failed open on.
func TestCheckSpecsFails(t *testing.T) {
	t.Parallel()
	drop := func(rev string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { t.Helper(); dropObject(t, dir, rev) }
	}
	fix := checkSpecsCommit("fix(web): banner", checkSpecsAdd("apps/web/y", "y"))
	tests := []struct {
		name  string
		steps []checkSpecsStep
	}{
		{name: "no layout.env", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, layoutFile)); err != nil {
				t.Fatal(err)
			}
		}, env: []string{"NO_SPEC_NEEDED=1"}, code: 2, errs: "harness check-specs: open "}}},
		{name: "no HARNESS_ROOT", steps: []checkSpecsStep{{env: []string{"NO_SPEC_NEEDED=1", "HARNESS_ROOT=/nonexistent/pr-head"},
			code: 2, errs: "harness check-specs: /nonexistent/pr-head is not a directory to check"}}},
		{name: "structure findings stay when the base is missing", steps: []checkSpecsStep{{do: checkSpecsAdd("specs/Bad/spec.md", "x"),
			env: []string{"BASE_REF=nope"}, code: 2, out: []string{"specs/Bad: name is not NNN-kebab-slug (create it with /speckit-specify) [specs-structure]"},
			errs: "BASE_REF 'nope'"}}},
		{name: "git show cannot read a feat commit", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			checkSpecsCommit("feat(web): banner", checkSpecsAdd("apps/web/y", "y"))(t, dir)
			checkSpecsCommit("docs(specs): banner", checkSpecsAdd("specs/003-banner/spec.md", "# Spec"))(t, dir)
			drop("HEAD~1^{tree}")(t, dir)
		}, code: 2, errs: "harness check-specs: git show: exit status 128"}}},
		{name: "git diff cannot read the change", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			fix(t, dir)
			drop("HEAD^{tree}")(t, dir)
		}, code: 2, errs: "harness check-specs: git diff: exit status 128"}}},
		// A bad pathspec fails only the diffs that take the product pathspecs, not the later diff of all names.
		{name: "git diff cannot read the change of a feat PR title", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			fix(t, dir)
			add(t, dir, protectedPathsFile, "../outside config")
		}, env: []string{"PR_TITLE=feat: x"}, code: 2, errs: "harness check-specs: git diff: exit status 128"}}},
		// The commit-graph lets merge-base walk past a commit whose object is gone; git log needs its subject.
		{name: "git log cannot read a commit", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			fix(t, dir)
			checkSpecsCommit("docs: x", checkSpecsAdd("docs/y", "y"))(t, dir)
			gitT(t, dir, "commit-graph", "write", "--reachable")
			drop("HEAD~1")(t, dir)
		}, code: 2, errs: "harness check-specs: git log: exit status 128"}}},
		// Fail open, as the script: no protected paths means no exclusions, so harness files count as product code.
		{name: "no protected-paths.txt", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			checkSpecsCommit("feat(analyzers): x", checkSpecsAdd("apps/api/tools/analyzers/x.go", "package x"))(t, dir)
			if err := os.Remove(filepath.Join(dir, protectedPathsFile)); err != nil {
				t.Fatal(err)
			}
		}, code: 1, out: []string{checkSpecsFeatLine}, errs: "harness check-specs: open "}}},
		// Fail open, as grep -r with `|| true`: a file or directory it cannot read is reported on stderr and skipped.
		{name: "an unreadable spec file", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			add(t, dir, "specs/002-x/spec.md", "[NEEDS CLARIFICATION: x]")
			add(t, dir, "specs/002-x/plan.md", "[NEEDS CLARIFICATION: y]")
			checkSpecsLock(t, dir, "specs/002-x/spec.md")
		}, code: 1, out: []string{"specs/002-x/plan.md:1" + checkSpecsOpenMsg}, errs: "spec.md: permission denied"}}},
		{name: "an unreadable spec directory", steps: []checkSpecsStep{{do: func(t *testing.T, dir string) {
			add(t, dir, "specs/002-x/spec.md", "# Spec")
			add(t, dir, "specs/002-x/notes/n.md", "[NEEDS CLARIFICATION: x]")
			add(t, dir, "specs/002-x/plan.md", "[NEEDS CLARIFICATION: y]")
			checkSpecsLock(t, dir, "specs/002-x/notes")
		}, code: 1, out: []string{"specs/002-x/plan.md:1" + checkSpecsOpenMsg}, errs: "notes: permission denied"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkSpecsRun(t, checkSpecsRepo(t), "", tt.steps)
		})
	}
}
