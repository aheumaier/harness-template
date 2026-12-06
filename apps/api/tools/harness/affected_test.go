package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func init() { fakeTools["turbo"] = fakeTurbo }

// fakeTurbo is a turbo that knows the workspaces apps/web, packages/api-client (apps/web depends on it) and
// packages/domain, answers `ls` with their paths in turbo's JSON lines (all of them, or those a --filter names
// with their dependents). It fails when TURBO_FAIL is set, or TURBO_FAIL_FILTER and a --filter is given, and names
// no workspace when TURBO_NO_PATHS is set.
func fakeTurbo(args []string) int {
	filtered := slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--filter=") })
	switch {
	case os.Getenv("TURBO_FAIL") != "", os.Getenv("TURBO_FAIL_FILTER") != "" && filtered:
		return 1
	case os.Getenv("TURBO_NO_PATHS") != "":
		fmt.Println(`{"packageManager": "pnpm", "packages": {"count": 0, "items": []}}`)
		return 0
	}
	var paths []string
	for _, a := range args {
		if a == "--filter=...{./packages/api-client}" {
			paths = append(paths, "packages/api-client", "apps/web")
		} else if ws, ok := strings.CutPrefix(a, "--filter=...{./"); ok {
			paths = append(paths, strings.TrimSuffix(ws, "}"))
		}
	}
	if len(paths) == 0 {
		paths = []string{"apps/web", "packages/api-client", "packages/domain"}
	}
	for _, p := range paths {
		fmt.Printf("    \"path\": \"%s\",\n", p)
	}
	return 0
}

// affectedTree is a sandbox for `harness affected`, on branch feature off main.
type affectedTree struct {
	t     *testing.T
	dir   string // the repo
	api   string // API_DIR's prefix of a repo path: "" or "<API_DIR>/"
	turbo string // PATH= with fakeTurbo first
}

// affectedRepo builds the sandbox with API_DIR=apiDir: a module example.com/api in it where model ← service ← cmd,
// other imports model only in its external test, and lone imports nothing; a workspace packages/domain; and a
// Markdown file. All of it is main; HEAD is a new branch feature. The real Makefile and protected-paths.txt come
// along, a sandboxed .bin/ is never committed.
func affectedRepo(t *testing.T, apiDir string) affectedTree {
	t.Helper()
	dir := sandbox(t, protectedPathsFile, "scripts/tool-versions.env")
	writeLines(t, dir, layoutFile, withLayout("API_DIR", apiDir)...)
	writeLines(t, dir, ".git/info/exclude", "/.bin/")
	a := affectedTree{t: t, dir: dir}
	if apiDir != "." {
		a.api = apiDir + "/"
	}
	files := map[string][]string{
		"go.mod":              {"module example.com/api", "", "go 1.21"},
		"model/model.go":      {"package model", "", "func Answer() int { return 42 }"},
		"service/service.go":  {"package service", "", `import "example.com/api/model"`, "", "var V = model.Answer()"},
		"cmd/main.go":         {"package main", "", `import "example.com/api/service"`, "", "func main() { _ = service.V }"},
		"other/other.go":      {"package other"},
		"other/other_test.go": {"package other_test", "", "import (", `	"testing"`, "", `	"example.com/api/model"`, ")", "", "func TestX(t *testing.T) { _ = model.Answer() }"},
		"lone/lone.go":        {"package lone"},
	}
	for p, lines := range files {
		writeLines(t, dir, a.api+p, lines...)
	}
	writeLines(t, dir, "packages/domain/src/index.ts", "export const x = 1;")
	writeLines(t, dir, "packages/domain/package.json", "{}")
	writeLines(t, dir, "docs/x.md", "# docs")
	commitAll(t, dir, "base")
	gitT(t, dir, "checkout", "-qb", "feature")
	a.turbo = fakesOnPath(t, t.TempDir(), "turbo")
	return a
}

// want runs `harness affected <kind>` with BASE_REF=main (not the caller's: make check BASE_REF=HEAD would hide
// committed changes), fakeTurbo and env, and fails unless it exits with code and prints exactly out.
func (a affectedTree) want(kind string, code int, out string, env ...string) {
	a.t.Helper()
	got, stdout, stderr := runAt(a.t, a.dir, []string{"affected", kind}, append([]string{"BASE_REF=main", a.turbo}, env...)...)
	if got != code || stdout != out {
		a.t.Fatalf("affected %s %v: exit %d, stdout %q (stderr %q); want exit %d, stdout %q", kind, env, got, stdout, stderr, code, out)
	}
}

// remove deletes a file or directory of the sandbox.
func (a affectedTree) remove(p string) {
	a.t.Helper()
	if err := os.RemoveAll(filepath.Join(a.dir, p)); err != nil {
		a.t.Fatal(err)
	}
}

// restore puts the working tree back to HEAD (untracked files stay).
func (a affectedTree) restore() {
	a.t.Helper()
	gitT(a.t, a.dir, "checkout", "-q", "--", ".")
}

func TestAffectedListsNothingWhenNothingItReadsChanged(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	add(t, a.dir, "docs/x.md", "more") // Markdown feeds no scoped sensor
	a.want("go", 0, "")
	a.want("web", 0, "")
	add(t, a.dir, a.api+"lone/lone.go", "// x") // a file of the other kind
	a.want("web", 0, "")
}

func TestAffectedGoListsAChangedPackageAndItsDependentsThroughTestsSorted(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	add(t, a.dir, a.api+"model/model.go", "// x")
	a.want("go", 0, "./cmd\n./model\n./other\n./service\n") // other imports model in its external test only
	a.restore()
	writeLines(t, a.dir, a.api+"lone/new.go", "package lone") // untracked
	a.want("go", 0, "./lone\n")
}

func TestAffectedGoRunsEverythingOnANonGoFileOrAGoFileInNoPackage(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	writeLines(t, a.dir, a.api+"q.sql", "select 1;") // under API_DIR: an embedded file, a migration
	a.want("go", 1, "")
	a.remove(a.api + "q.sql")
	writeLines(t, a.dir, "libs/shared/shared.go", "package shared") // outside API_DIR: a replace directory
	a.want("go", 1, "")
	a.remove("libs")
	writeLines(t, a.dir, a.api+"tools/shared/shared.go", "package shared") // tools/ outside the harness: the module's
	a.want("go", 0, "./tools/shared\n")
	a.remove(a.api + "tools")
	a.remove(a.api + "lone") // deleted: its .go file is in no current package
	a.want("go", 1, "")
}

func TestAffectedGoReadsTheModuleFromLayoutAPIDir(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, ".") // the module at the repo root
	add(t, a.dir, "service/service.go", "// x")
	a.want("go", 0, "./cmd\n./service\n")
	a.want("web", 0, "") // Go files of a root module are no workspace's
	add(t, a.dir, "packages/domain/src/index.ts", "// x")
	a.want("web", 0, "packages/domain\n") // under API_DIR=. too, but web code
}

func TestAffectedGoRunsEverythingWhenGoListFails(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	writeLines(t, a.dir, a.api+"service/broken.go", "package service", "", `import "example.com/api/nope"`)
	a.want("go", 1, "")
}

func TestAffectedWebListsAChangedWorkspaceAndItsDependents(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	writeLines(t, a.dir, "packages/api-client/src/index.ts", "export {};")
	add(t, a.dir, "packages/domain/src/index.ts", "// x")
	a.want("web", 0, "apps/web\npackages/api-client\npackages/domain\n")
}

func TestAffectedWebRunsEverythingOnCodeOutsideAWorkspaceOrWhenTurboFails(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	// eslint.config.mjs is a harness file too; the others are only code outside a workspace.
	for _, f := range []string{"eslint.config.mjs", "vite.config.ts", "scripts/foo.mjs", "scripts/foo.mts"} {
		writeLines(t, a.dir, f, "export default [];")
		a.want("web", 1, "")
		a.remove(f)
	}
	a.want("web", 1, "", "TURBO_NO_PATHS=1") // turbo names no workspace
	add(t, a.dir, "packages/domain/src/index.ts", "// x")
	a.want("web", 1, "", "TURBO_FAIL=1")
	a.want("web", 1, "", "TURBO_FAIL_FILTER=1") // only its listing of the dependents fails
}

func TestAffectedWebSkipsTheIOSAssetCatalogsOnly(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	l, err := loadLayout(testWorld(t, io.Discard), a.dir)
	if err != nil {
		t.Fatal(err)
	}
	iosDir := l.get("IOS_DIR")
	writeLines(t, a.dir, iosDir+"/Assets.xcassets/Contents.json", "{}")
	writeLines(t, a.dir, iosDir+"/App/Media.xcassets/AppIcon.appiconset/Contents.json", "{}") // `*` spans `/`, as in bash
	a.want("web", 0, "")
	a.want("web", 1, "", "HARNESS_STACK=go,web") // without ios in STACK, IOS_DIR is unchecked and means nothing
	for _, f := range []string{
		iosDir + "/strings.json",    // web code may import it
		iosDir + "/a.js",            // eslint . lints it in scope full: changed must run everything too
		"apps/mobile/Contents.json", // outside IOS_DIR: a JSON file in no workspace
	} {
		writeLines(t, a.dir, f, "{}")
		a.want("web", 1, "")
		a.remove(f)
	}
}

func TestAffectedRunsEverythingOnAnInputOfAllOrScopeFullOrNoMergeBase(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	add(t, a.dir, a.api+"go.mod", "")
	a.want("go", 1, "")
	a.want("web", 1, "")
	a.restore()
	add(t, a.dir, "packages/domain/package.json", " ")
	a.want("go", 1, "")
	a.restore()
	add(t, a.dir, "Makefile", "check:") // a harness file
	a.want("go", 1, "")
	a.restore()
	a.want("go", 1, "", "HARNESS_SCOPE=full")
	a.want("go", 1, "", "BASE_REF=no-such-ref")
}

// A go.work, even untracked, can replace any module the API builds with: everything runs.
func TestAffectedGoRunsEverythingWithAGoWork(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	add(t, a.dir, a.api+"lone/lone.go", "// x")
	a.want("go", 0, "./lone\n")
	writeLines(t, a.dir, "go.work", "go 1.21", "", "use ./apps/api")
	a.want("go", 1, "")
}

func TestAffectedNeedsGoOrWeb(t *testing.T) {
	t.Parallel()
	a := affectedRepo(t, "apps/api")
	for _, args := range [][]string{{"affected"}, {"affected", "js"}, {"affected", "go", "web"}} {
		code, stdout, stderr := runAt(t, a.dir, args, "BASE_REF=main", a.turbo)
		if code != exitUsage || stdout != "" || !strings.Contains(stderr, "harness affected go|web") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want %d and the usage", args, code, stdout, stderr, exitUsage)
		}
	}
}

func TestAffectedMakeScoped(t *testing.T) {
	t.Parallel()
	// The real Makefile (its scoped macro) with a recipe from this test, run in the sandbox on the code under test.
	a := affectedRepo(t, "apps/api")
	linkHarness(t, a.dir)
	mk := t.TempDir()
	include := "include " + filepath.Join(repoRoot(t), "Makefile")
	writeLines(t, mk, "s.mk", include, `t: ; @$(call scoped,go,./...) echo ran $$scope # unquoted, as the sensors take it`)
	writeLines(t, mk, "f.mk", include, `t: ; @$(call scoped,go,./...) false`)
	run := func(file string, env ...string) (int, string) {
		t.Helper()
		env = append(append([]string{"BASE_REF=main", a.turbo}, noOuterMake...), env...)
		return execIn(t, a.dir, env, "make", "-s", "-C", a.dir, "-f", filepath.Join(mk, file), "t")
	}
	for _, step := range []struct {
		name, file, want string
		code             int
		env              []string
		change           func()
	}{
		{name: "nothing affected: skipped", file: "s.mk", want: "t: skipped, nothing it checks is affected (make check-all runs it)"},
		{name: "a change: its set", file: "s.mk", want: "ran ./cmd ./service",
			change: func() { add(t, a.dir, a.api+"service/service.go", "// x") }},
		{name: "scope full: everything", file: "s.mk", want: "ran ./...", env: []string{"HARNESS_SCOPE=full"}},
		{name: "the command's failure fails the target", file: "f.mk", code: 2},
	} {
		if step.change != nil {
			step.change()
		}
		code, out := run(step.file, step.env...)
		if code != step.code || !strings.Contains(out, step.want) {
			t.Fatalf("%s: exit %d, want %d; output, want %q in it:\n%s", step.name, code, step.code, step.want, out)
		}
	}
}
