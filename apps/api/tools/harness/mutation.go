package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Mutation testing of the Go and TS source files changed recently (docs/adr/0023-mutation-testing-is-a-drift-report.md,
// docs/harness/ci.md#mutation-testing): gremlins for each Go module (goModules), Stryker for each JS workspace. A
// trend, never a gate: it fails only when it cannot measure (missing tool, failing tests, shallow history, unparseable
// input, a loosened config), never on a score. A report, not a sensor: no rule id, never in make check (slow, and
// the window reads the clock) nor in make check-all; drift.yml runs it weekly. The gate on the lines a change adds
// is harness mutation-gate (mutationgate.go), which selects and mutates files the same way (mutateFiles),
// narrowed to the added lines (gremlinsDiff, strykerOpts).
//
//	harness mutation files <root> <since>
//	    the files in scope, "<package>\t<path>" per line: the mutable source (below) that differs between HEAD
//	    and the newest first-parent commit of HEAD at or before <since> (any date git rev-list --before takes;
//	    no such commit: all of HEAD). A tree diff, not git log: a branch committed before <since> and merged
//	    after it is in scope.
//	harness mutation collect <root> <dir> <since>                   (make mutation)
//	    mutates them and writes <dir>/mutants.tsv
//	harness mutation report [--scores] <tsv> <since>
//	    Markdown: score per package, then every surviving mutant. --scores prints the score table only, without
//	    the surviving mutants (make mutation-scores: drift.yml's weekly issue entry; the job summary has them).
//
// Mutable source:
//   - package <API_DIR> and package <API_DIR>/tools/harness (the harness's own module, ADR 0052): the *.go files
//     of each module (not those of another nested module, such as tools/analyzers), except *_test.go, testdata/
//     and, in API_DIR, files marked "Code generated ... DO NOT EDIT." (in the harness such a file is mutated: it
//     has no generated code). A changed file that is not a regular file, such as a symlink, fails the run: it is not read;
//     one deleted in the working tree is not in scope. Mutated by gremlins with scripts/harness/gremlins.yaml
//     (what is measured is fixed in protected config: no other config file and no GREMLINS_* variable is read),
//     GOFLAGS=-short (the test set of make test-go and make coverage) and HARNESS_TEST_REPO=<root> (the
//     harness's tests find the repository by it: gremlins runs them in a copy of the module). A file
//     whose directory (from the module) does not end in its package name is not mutated: gremlins would run the
//     tests of the first parent directory that does, or of the module root, and read their failure as a kill;
//   - package <workspace> (WEB_GLOBS): <workspace>/src/**/*.{ts,tsx}, except *.test.*, *.spec.*,
//     *.e2e.*, *.d.ts and src/gen/ (generated), and a changed one that is not a regular file fails the run;
//     mutated by the workspace's `mutation` script, which must be exactly `stryker run` with no premutation or
//     postmutation script, run as `pnpm run mutation stryker.config.json --mutate <files> --reporters json
//     --cleanTempDir always --logLevel info` (Stryker; the report is read from
//     <workspace>/reports/mutation/mutation.json, and a file Stryker does not read, such as one under
//     node_modules/, fails the run). A workspace with neither a `test` nor a `mutation`
//     script reads "no tests"; one with `test` only fails: its mutants would be missing, not survived. Its
//     stryker.config.json (protected) must set neither thresholds.break nor excludedMutations (keys match
//     exactly, as in JavaScript; null is unset).
//
// File names in scope are limited to letters, digits and _.@+$[]/- (they become regexes, globs and a
// comma-separated list); any other name of a mutable source file fails the run.
//
// mutants.tsv, one mutant per line, sorted: "<package>\t<path>:<line>:<column>\t<mutator>\t<status>", status
// killed|timeout|survived|nocoverage|invalid (a mutant that does not compile or run: not counted)|ignored (a mutant
// a disable comment of Stryker's or an ignorer keeps from running: not counted)|skipped (gremlins, mutation-gate
// only: a mutant on a line outside the change, not run) or, for a file in a workspace without
// tests, "<package>\t<path>\t-\tnotests".
//
// Each tool's output goes to <dir>/run.log as it runs, and to stderr when the tool fails.
//
// Exit 1 when tests fail, 2 when it cannot measure (a missing tool the files in scope need, shallow history, unparseable input or a
// loosened config), 64 on bad usage.

const gremlinsConfig = "scripts/harness/gremlins.yaml"

var (
	// mutableNameRE is an allowed file name in scope.
	mutableNameRE = regexp.MustCompile(`^[A-Za-z0-9_.@+$\[\]/-]+$`)
	// (?s): a name with a newline is in scope, so the name check fails it rather than dropping it.
	workspaceSrcRE = regexp.MustCompile(`(?s)^[^/]+/[^/]+/src/.+\.tsx?$`)
	tsNotMutableRE = regexp.MustCompile(`\.d\.ts$|^[^/]+/[^/]+/src/gen/`)
)

// testsFail is the error of a run whose tests fail: exit 1, not 2. Its message is all it prints.
type testsFail string

func (e testsFail) Error() string { return string(e) }

func init() {
	commands.register(command{name: "mutation",
		usage: "harness mutation files <root> <since> | harness mutation collect <root> <dir> <since> | " +
			"harness mutation report [--scores] <tsv> <since>",
		about: "mutation score of the files changed since <since>, a trend, no gate (make mutation, make mutation-scores: drift.yml)",
		run: func(w world, args []string) int {
			err := mutation(w, args)
			switch {
			case err == nil:
				return 0
			case errors.Is(err, errUsage):
				return exitBadArgs
			}
			fmt.Fprintf(w.stderr, "harness mutation: %v\n", err)
			if errors.As(err, new(testsFail)) {
				return 1
			}
			return 2
		}})
}

func mutation(w world, args []string) error {
	switch {
	case len(args) == 3 && args[0] == "files":
		root, err := w.abs(args[1])
		if err != nil {
			return err
		}
		l, err := loadLayout(w, root)
		if err != nil {
			return err
		}
		sel, err := mutableFiles(w, root, l, args[2])
		for _, m := range sel {
			fmt.Fprintf(w.stdout, "%s\t%s\n", m.pkg, m.path)
		}
		return err
	case len(args) == 4 && args[0] == "collect":
		root, err := w.abs(args[1])
		if err != nil {
			return err
		}
		out, err := w.abs(args[2])
		if err != nil {
			return err
		}
		return collectMutants(w, root, out, args[3])
	case len(args) == 3 && args[0] == "report" && args[1] != "--scores":
		return mutationReport(w, args[1], args[2], false)
	case len(args) == 4 && args[0] == "report" && args[1] == "--scores":
		return mutationReport(w, args[2], args[3], true)
	}
	return errUsage
}

// mutable is one file in scope and its package: a Go module (goModules) or a workspace.
type mutable struct{ pkg, path string }

// mutableFiles is `files`: see the header. File names come from history, so they are checked, not trusted.
func mutableFiles(w world, root string, l layout, since string) ([]mutable, error) {
	shallow, err := w.git(root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(shallow)) != "false" {
		return nil, fmt.Errorf("shallow clone: the history before %s is incomplete (CI: actions/checkout with fetch-depth: 0; locally: git fetch --unshallow)", since)
	}
	base, err := w.git(root, "rev-list", "-1", "--first-parent", "--before="+since, "HEAD")
	if err != nil {
		return nil, err
	}
	if len(base) == 0 { // no commit that old: every file of HEAD is new
		if base, err = w.git(root, "hash-object", "-t", "tree", os.DevNull); err != nil {
			return nil, err
		}
	}
	changed, err := changedFiles(w, root, strings.TrimSpace(string(base)), "HEAD")
	if err != nil {
		return nil, err
	}
	return selectMutable(w, root, l, changed)
}

// changedFiles lists the files changed and not deleted between two revisions, or one and the working tree.
func changedFiles(w world, root string, revs ...string) ([]string, error) {
	out, err := w.git(root, append([]string{"diff", "-z", "--name-only", "--no-renames", "--diff-filter=d"}, revs...)...)
	return strings.Split(string(out), "\x00"), err
}

// selectMutable keeps the mutable source among the repo paths changed, sorted by package and path.
func selectMutable(w world, root string, l layout, changed []string) ([]mutable, error) {
	nested, err := nestedModules(w, root, l)
	if err != nil {
		return nil, err
	}
	var sel []mutable
	for _, f := range changed {
		pkg := mutablePkg(l, nested, f)
		if pkg == "" {
			continue
		}
		ok, err := isRegular(root, f)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted, not committed
		}
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%s is not a regular file: commit the source itself, not a link to it", f)
		}
		if pkg == l.get("API_DIR") {
			gen, err := generatedGo(root, f)
			if err != nil {
				return nil, err
			}
			if gen {
				continue
			}
		}
		if !mutableNameRE.MatchString(f) {
			return nil, fmt.Errorf("unexpected file name %s: rename it to letters, digits and _.@+$[]/- only (gremlins and Stryker get it as a regex, a glob and a comma-separated list)", f)
		}
		sel = append(sel, mutable{pkg, f})
	}
	slices.SortFunc(sel, func(a, b mutable) int { return strings.Compare(a.pkg+"\t"+a.path, b.pkg+"\t"+b.path) })
	return sel, nil
}

// goModules are the Go modules gremlins mutates, each a package of mutable: API_DIR and the harness's own (ADR
// 0052). tools/analyzers, the other nested module, is not one.
func goModules(l layout) []string { return []string{l.get("API_DIR"), l.apiPath("tools/harness")} }

// nestedModules lists the nested Go modules below API_DIR (tools/analyzers, tools/harness), which are not its
// module, each as a path prefix.
func nestedModules(w world, root string, l layout) ([]string, error) {
	var nested []string
	if info, err := os.Stat(filepath.Join(root, l.get("API_DIR"))); err != nil || !info.IsDir() {
		return nil, nil
	}
	mods, err := w.gitKnown(root, l.apiPrefix()+"*/go.mod")
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		nested = append(nested, strings.TrimSuffix(m, "go.mod"))
	}
	return nested, nil
}

// mutablePkg is the package (a Go module or a workspace) of the repo path f when its name makes it mutable source,
// and "" when not; selectMutable then checks the file itself (regular, not generated).
func mutablePkg(l layout, nested []string, f string) string {
	switch {
	case f == "":
	case strings.HasPrefix(f, l.apiPrefix()) && strings.HasSuffix(f, ".go"):
		return goModuleOf(l, nested, f)
	case workspaceSrcRE.MatchString(f) && inWorkspace(l, f) && !testFileRE.MatchString(f) && !tsNotMutableRE.MatchString(f):
		return strings.Join(strings.SplitN(f, "/", 3)[:2], "/")
	}
	return ""
}

// goModuleOf is the Go module (goModules) of the Go file f below API_DIR, or "" for a test, testdata and a file of
// another nested module.
func goModuleOf(l layout, nested []string, f string) string {
	harness := l.apiPath("tools/harness")
	inHarness := strings.HasPrefix(f, harness+"/") // not a case: go test -cover counts no block for one
	switch {
	case testFileRE.MatchString(f) || strings.Contains(f, "/testdata/"):
		return ""
	case inHarness:
		return harness
	case slices.ContainsFunc(nested, func(m string) bool { return strings.HasPrefix(f, m) }):
		return ""
	}
	return l.get("API_DIR")
}

// inWorkspace reports whether the first directory of f is one of WEB_GLOBS' (each entry without its `/*`). Not
// matchesAny: its regex `.` stops at a newline, so a file name with one would drop out instead of failing.
func inWorkspace(l layout, f string) bool {
	first, _, _ := strings.Cut(f, "/")
	return slices.ContainsFunc(l.list("WEB_GLOBS"), func(g string) bool { return strings.TrimSuffix(g, "/*") == first })
}

// collectMutants is `collect`: it mutates the files in scope and writes <out>/mutants.tsv.
func collectMutants(w world, root, out, since string) error {
	if err := mutationOut(w, out); err != nil {
		return err
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return err
	}
	sel, err := mutableFiles(w, root, l, since)
	if err != nil {
		return err
	}
	return mutateFiles(w, root, out, l, sel, strykerOpts{})
}

// mutationOut empties out of a previous run's results.
func mutationOut(w world, out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, f := range []string{"mutants.tsv", "gremlins.json", "ws", "run.log"} {
		if err := os.RemoveAll(filepath.Join(out, f)); err != nil {
			return err
		}
	}
	return nil
}

// needTools fails on the first tool not on PATH. Each run looks up its own: a STACK without web has no pnpm.
func needTools(w world, tools ...string) error {
	for _, tool := range tools {
		if _, err := lookPath(tool, w.environ); err != nil {
			return fmt.Errorf("%s not found: run make setup", tool)
		}
	}
	return nil
}

// strykerOpts narrows a run: ranges limits a file's mutants to those lines ([first, last], from 1; a file
// without ranges is mutated in full; for gremlins, gremlinsDiff), and incremental, when set, is the directory of Stryker's incremental files,
// kept while fingerprint (strykerFingerprint) is the same.
type strykerOpts struct {
	ranges      map[string][][2]int
	incremental string
	fingerprint string
}

// mutateFiles mutates sel and writes <out>/mutants.tsv.
func mutateFiles(w world, root, out string, l layout, sel []mutable, opts strykerOpts) error {
	files := map[string][]string{}
	for _, m := range sel {
		files[m.pkg] = append(files[m.pkg], m.path)
	}
	var rows []string
	for _, pkg := range slices.Sorted(maps.Keys(files)) {
		var pkgRows []string
		var err error
		if slices.Contains(goModules(l), pkg) {
			pkgRows, err = runGremlins(w, root, out, pkg, files[pkg], opts.ranges)
		} else {
			pkgRows, err = runStryker(w, root, out, pkg, files[pkg], opts)
		}
		if err != nil {
			return err
		}
		rows = append(rows, pkgRows...)
	}
	slices.Sort(rows)
	var tsv strings.Builder
	for _, r := range rows {
		tsv.WriteString(r + "\n")
	}
	return os.WriteFile(filepath.Join(out, "mutants.tsv"), []byte(tsv.String()), 0o644)
}

// runGremlins mutates the files mine (repo paths) of the Go module mod (goModules) and returns their mutants.tsv
// rows. A file gremlins cannot find the tests of (gremlinsTestsOwn) is not mutated.
func runGremlins(w world, root, out, mod string, mine []string, ranges map[string][][2]int) ([]string, error) {
	if err := needTools(w, "gremlins"); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, gremlinsConfig)); err != nil {
		return nil, fmt.Errorf("no %s: restore it (git checkout -- %s)", filepath.Join(root, gremlinsConfig), gremlinsConfig)
	}
	prefix := strings.TrimPrefix(mod+"/", "./")
	mine, err := gremlinsOwn(root, prefix, mine)
	if err != nil || len(mine) == 0 {
		return nil, err
	}
	cmd, err := gremlinsCmd(w, root, out, mod, mine, ranges)
	if err != nil {
		return nil, err
	}
	if _, failed, err := runLogged(w, cmd, filepath.Join(out, "run.log")); err != nil {
		return nil, err
	} else if failed {
		return nil, testsFail(fmt.Sprintf("gremlins failed in %s (cd %s && go test -short ./... shows a test failure; otherwise run make setup)", mod, mod))
	}
	report := filepath.Join(out, "gremlins.json")
	rows, err := gremlinsRows(report, prefix, mod, mine)
	if err != nil {
		return nil, fmt.Errorf("unparseable gremlins report %s: %v", report, err)
	}
	return rows, gremlinsSkipped(rows, ranges)
}

// gremlinsOwn keeps the files of mine (repo paths below prefix, their module's) whose own package's tests gremlins
// runs (gremlinsTestsOwn).
func gremlinsOwn(root, prefix string, mine []string) ([]string, error) {
	var own []string
	for _, f := range mine {
		ok, err := gremlinsTestsOwn(root, prefix, f)
		if err != nil {
			return nil, err
		}
		if ok {
			own = append(own, f)
		}
	}
	return own, nil
}

// gremlinsCmd is gremlins on the files mine of the module mod. gremlins takes a module, not a file list: every other
// Go file of it is excluded. What it measures comes from gremlinsConfig alone, with the test set of make test-go.
func gremlinsCmd(w world, root, out, mod string, mine []string, ranges map[string][][2]int) (*exec.Cmd, error) {
	module, prefix := filepath.Join(root, mod), strings.TrimPrefix(mod+"/", "./")
	gofiles, err := w.gitKnown(module, "*.go")
	if err != nil {
		return nil, err
	}
	report := filepath.Join(out, "gremlins.json")
	if err := os.RemoveAll(report); err != nil { // a run with no mutants writes none: not the last module's report
		return nil, err
	}
	diff, path, err := gremlinsDiff(w, root, out, mine, ranges)
	if err != nil {
		return nil, err
	}
	args := append([]string{"unleash", "--config", filepath.Join(root, gremlinsConfig), "--output", report}, diff...)
	for _, f := range gofiles {
		if !slices.Contains(mine, prefix+f) {
			args = append(args, "-E", "^"+regexp.QuoteMeta(f)+"$")
		}
	}
	cmd := w.command("gremlins", append(args, ".")...)
	cmd.Dir = module
	// The harness's tests find the repository by HARNESS_TEST_REPO (helpers_test.go): gremlins runs them in a copy
	// of the module outside it. Other modules' tests do not read it.
	cmd.Env = []string{"GOFLAGS=-short", "HARNESS_TEST_REPO=" + root, "PATH=" + path}
	for _, kv := range w.environ {
		if !slices.ContainsFunc(gremlinsEnvSet, func(p string) bool { return strings.HasPrefix(kv, p) }) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd, nil
}

// gremlinsEnvSet are the variables gremlinsCmd sets and does not inherit: gremlins' settings come from gremlinsConfig
// alone, and PATH may lead with gremlinsDiff's git.
var gremlinsEnvSet = []string{"GREMLINS_", "GOFLAGS=", "HARNESS_TEST_REPO=", "PATH="}

// gremlinsTestsOwn reports whether gremlins runs the tests of the Go file f's own package (gremlins v0.6.0's
// Engine.pkgName): it tests the first directory, from f's up to the module root, whose path from the module root
// ends in f's package name, else the module root. A file at the root is its own; package main in cmd/api is not.
func gremlinsTestsOwn(root, prefix, f string) (bool, error) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, f), nil, parser.PackageClauseOnly)
	if err != nil {
		return false, fmt.Errorf("cannot read the package clause of %s: %v", f, err)
	}
	dir := filepath.Dir(strings.TrimPrefix(f, prefix))
	return dir == "." || strings.HasSuffix(dir, file.Name.Name), nil
}

// runLogged runs cmd with its output appended to the file log as it comes, and returns that output. failed is a
// run that did not succeed; its output then also goes to the world's stderr. err is a log that could not be
// written.
func runLogged(w world, cmd *exec.Cmd, log string) (out []byte, failed bool, err error) {
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, false, err
	}
	var buf bytes.Buffer
	cmd.Stdout = io.MultiWriter(f, &buf)
	cmd.Stderr = cmd.Stdout
	runErr := cmd.Run()
	if err := f.Close(); err != nil {
		return nil, false, err
	}
	if runErr != nil {
		_, _ = w.stderr.Write(buf.Bytes())
	}
	return buf.Bytes(), runErr != nil, nil
}

// moveFile renames src to dst, or copies and removes it when they are on different filesystems.
func moveFile(src, dst string) error {
	if os.Rename(src, dst) == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		return err
	}
	return os.Remove(src)
}
