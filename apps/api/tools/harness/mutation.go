package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Mutation testing of the Go and TS source files changed recently (docs/adr/0023-mutation-testing-is-a-drift-report.md,
// docs/harness/ci.md#mutation-testing): gremlins for API_DIR (layout.env), Stryker for each JS workspace. A trend,
// never a gate: it fails only when it cannot measure (missing tool, failing tests, shallow history, unparseable
// input, a loosened config), never on a score. A report, not a sensor: no rule id, never in make check (slow, and
// the window reads the clock) nor in make check-all; drift.yml runs it weekly.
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
//   - package <API_DIR>: <API_DIR>/**/*.go of that module (not a nested module such as tools/harness),
//     except *_test.go, testdata/ and files marked "Code generated ... DO NOT EDIT." (a changed one that is not a
//     regular file, such as a symlink, fails the run: it is not read); mutated by gremlins with
//     scripts/harness/gremlins.yaml (what is measured is fixed in protected config: no other config file and
//     no GREMLINS_* variable is read) and GOFLAGS=-short (the test set of make test-go and make coverage);
//   - package <workspace> (WEB_GLOBS): <workspace>/src/**/*.{ts,tsx}, except *.test.*, *.spec.*,
//     *.e2e.*, *.d.ts and src/gen/ (generated); mutated by the workspace's `mutation` script, run as `pnpm run mutation
//     stryker.config.json --mutate <files> --reporters json --cleanTempDir always` (Stryker; the report is read
//     from <workspace>/reports/mutation/mutation.json). A workspace with neither a `test` nor a `mutation`
//     script reads "no tests"; one with `test` only fails: its mutants would be missing, not survived. Its
//     stryker.config.json (protected) must set neither thresholds.break nor excludedMutations (keys match
//     exactly, as in JavaScript; null is unset).
//
// File names in scope are limited to letters, digits and _.@+$[]/- (they become regexes, globs and a
// comma-separated list); any other name of a mutable source file fails the run.
//
// mutants.tsv, one mutant per line, sorted: "<package>\t<path>:<line>:<column>\t<mutator>\t<status>", status
// killed|timeout|survived|nocoverage|invalid (a mutant that does not compile or run: not counted) or, for a
// file in a workspace without tests, "<package>\t<path>\t-\tnotests".
//
// Each tool's output goes to <dir>/run.log as it runs, and to stderr when the tool fails.
//
// Exit 1 when tests fail, 2 when it cannot measure (a missing tool, shallow history, unparseable input or a
// loosened config), 64 on bad usage.

const gremlinsConfig = "scripts/harness/gremlins.yaml"

var (
	// mutableNameRE is an allowed file name in scope.
	mutableNameRE = regexp.MustCompile(`^[A-Za-z0-9_.@+$\[\]/-]+$`)
	generatedGoRE = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)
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

// mutable is one file in scope and its package: API_DIR or a workspace.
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
	changed, err := w.git(root, "diff", "-z", "--name-only", "--no-renames", "--diff-filter=d", strings.TrimSpace(string(base)), "HEAD")
	if err != nil {
		return nil, err
	}
	return selectMutable(w, root, l, strings.Split(string(changed), "\x00"))
}

// selectMutable keeps the mutable source among the repo paths changed, sorted by package and path.
func selectMutable(w world, root string, l layout, changed []string) ([]mutable, error) {
	api, prefix := l.get("API_DIR"), l.apiPrefix()
	var nested []string // nested Go modules below API_DIR (tools/analyzers, tools/harness) are not its module
	if info, err := os.Stat(filepath.Join(root, api)); err == nil && info.IsDir() {
		mods, err := w.gitKnown(root, prefix+"*/go.mod")
		if err != nil {
			return nil, err
		}
		for _, m := range mods {
			nested = append(nested, strings.TrimSuffix(m, "go.mod"))
		}
	}
	var sel []mutable
	for _, f := range changed {
		pkg := ""
		switch {
		case f == "":
		case strings.HasPrefix(f, prefix) && strings.HasSuffix(f, ".go"):
			if testFileRE.MatchString(f) || strings.Contains(f, "/testdata/") ||
				slices.ContainsFunc(nested, func(m string) bool { return strings.HasPrefix(f, m) }) {
				break
			}
			gen, err := generatedGo(root, f)
			if err != nil {
				return nil, err
			}
			if !gen {
				pkg = api
			}
		case workspaceSrcRE.MatchString(f) && inWorkspace(l, f) && !testFileRE.MatchString(f) && !tsNotMutableRE.MatchString(f):
			pkg = strings.Join(strings.SplitN(f, "/", 3)[:2], "/")
		}
		if pkg == "" {
			continue
		}
		if !mutableNameRE.MatchString(f) {
			return nil, fmt.Errorf("unexpected file name %s: rename it to letters, digits and _.@+$[]/- only (gremlins and Stryker get it as a regex, a glob and a comma-separated list)", f)
		}
		sel = append(sel, mutable{pkg, f})
	}
	slices.SortFunc(sel, func(a, b mutable) int { return strings.Compare(a.pkg+"\t"+a.path, b.pkg+"\t"+b.path) })
	return sel, nil
}

// generatedGo reports whether the working-tree file f carries the "Code generated ... DO NOT EDIT." line. A file
// that is not regular fails: reading a link could hang on a device or a FIFO, or vouch for another file.
func generatedGo(root, f string) (bool, error) {
	ok, err := isRegular(root, f)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // deleted, not committed: gremlins finds no mutants in it, as before the port
	}
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("%s is not a regular file: commit the source itself, not a link to it", f)
	}
	b, err := os.ReadFile(filepath.Join(root, f))
	if err != nil {
		return false, err
	}
	return generatedGoRE.Match(b), nil
}

// inWorkspace reports whether the first directory of f is one of WEB_GLOBS' (each entry without its `/*`). Not
// matchesAny: its regex `.` stops at a newline, so a file name with one would drop out instead of failing.
func inWorkspace(l layout, f string) bool {
	first, _, _ := strings.Cut(f, "/")
	return slices.ContainsFunc(l.list("WEB_GLOBS"), func(g string) bool { return strings.TrimSuffix(g, "/*") == first })
}

// collectMutants is `collect`: it mutates the files in scope and writes <out>/mutants.tsv.
func collectMutants(w world, root, out, since string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, f := range []string{"mutants.tsv", "gremlins.json", "ws", "run.log"} {
		if err := os.RemoveAll(filepath.Join(out, f)); err != nil {
			return err
		}
	}
	for _, tool := range []string{"gremlins", "pnpm", "node"} { // pnpm runs on node
		if _, err := lookPath(tool, w.environ); err != nil {
			return fmt.Errorf("%s not found: run make setup", tool)
		}
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return err
	}
	sel, err := mutableFiles(w, root, l, since)
	if err != nil {
		return err
	}
	api := l.get("API_DIR")
	var rows []string
	var mine []string
	for _, m := range sel {
		if m.pkg == api {
			mine = append(mine, m.path)
		}
	}
	if len(mine) > 0 {
		if rows, err = runGremlins(w, root, out, l, mine); err != nil {
			return err
		}
	}
	for _, ws := range workspacesOf(sel, api) {
		var files []string
		for _, m := range sel {
			if m.pkg == ws {
				files = append(files, m.path)
			}
		}
		wsRows, err := runStryker(w, root, out, ws, files)
		if err != nil {
			return err
		}
		rows = append(rows, wsRows...)
	}
	slices.Sort(rows)
	var tsv strings.Builder
	for _, r := range rows {
		tsv.WriteString(r + "\n")
	}
	return os.WriteFile(filepath.Join(out, "mutants.tsv"), []byte(tsv.String()), 0o644)
}

// workspacesOf lists the packages of sel other than api, sorted and once each.
func workspacesOf(sel []mutable, api string) []string {
	var ws []string
	for _, m := range sel {
		if m.pkg != api {
			ws = append(ws, m.pkg)
		}
	}
	slices.Sort(ws)
	return slices.Compact(ws)
}

// runGremlins mutates the files mine (repo paths) of the module API_DIR and returns their mutants.tsv rows.
func runGremlins(w world, root, out string, l layout, mine []string) ([]string, error) {
	config := filepath.Join(root, gremlinsConfig)
	if _, err := os.Stat(config); err != nil {
		return nil, fmt.Errorf("no %s: restore it (git checkout -- %s)", config, gremlinsConfig)
	}
	api, prefix := l.get("API_DIR"), l.apiPrefix()
	module := filepath.Join(root, api)
	// gremlins takes a module, not a file list: exclude every other Go file of the module.
	gofiles, err := w.lsFiles(module, "-co", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, err
	}
	args := []string{"unleash", "--config", config, "--output", filepath.Join(out, "gremlins.json")}
	for _, f := range gofiles {
		if !slices.Contains(mine, prefix+f) {
			args = append(args, "-E", "^"+regexp.QuoteMeta(f)+"$")
		}
	}
	cmd := w.command("gremlins", append(args, ".")...)
	cmd.Dir = module
	cmd.Env = []string{"GOFLAGS=-short"}
	for _, kv := range w.environ {
		if !strings.HasPrefix(kv, "GREMLINS_") && !strings.HasPrefix(kv, "GOFLAGS=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if _, failed, err := runLogged(w, cmd, filepath.Join(out, "run.log")); err != nil {
		return nil, err
	} else if failed {
		return nil, testsFail(fmt.Sprintf("gremlins failed in %s (cd %s && go test -short ./... shows a test failure; otherwise run make setup)", api, api))
	}
	report := filepath.Join(out, "gremlins.json")
	rows, err := gremlinsRows(report, prefix, api, mine)
	if err != nil {
		return nil, fmt.Errorf("unparseable gremlins report %s: %v", report, err)
	}
	return rows, nil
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

// strykerSetup is what a workspace with tests needs for Stryker.
func strykerSetup(ws string) string {
	return fmt.Sprintf(`add "mutation": "stryker run" to %[1]s/package.json, the devDependencies @stryker-mutator/core and`+
		` @stryker-mutator/vitest-runner at the versions apps/web/package.json pins (pnpm -C %[1]s add -D --save-exact ...)`+
		` and a stryker.config.json copied from apps/web (apps/web/AGENTS.md)`, ws)
}

var strykerNotFoundRE = regexp.MustCompile(`stryker: (command )?not found`)

// runStryker mutates the files (repo paths) of the workspace ws with its mutation script and returns their
// mutants.tsv rows; a workspace without tests gives a notests row per file.
func runStryker(w world, root, out, ws string, files []string) ([]string, error) {
	// Keys match exactly, as in JavaScript: encoding/json's struct fields would take "Scripts" too.
	var pkg map[string]any
	if err := readJSON(filepath.Join(root, ws, "package.json"), &pkg); err != nil {
		return nil, fmt.Errorf("cannot read %s/package.json: %w", ws, err)
	}
	scripts, ok := pointer(pkg, "/scripts").(map[string]any)
	if pkg == nil || (!ok && pointer(pkg, "/scripts") != nil) {
		return nil, fmt.Errorf("%s/package.json is not an object with an object or null \"scripts\": fix its JSON", ws)
	}
	switch {
	case truthy(scripts["mutation"]):
	case truthy(scripts["test"]):
		return nil, fmt.Errorf("%s has a test script but no mutation script: %s", ws, strykerSetup(ws))
	default:
		var rows []string
		for _, f := range files {
			rows = append(rows, ws+"\t"+f+"\t-\tnotests")
		}
		return rows, nil
	}
	if err := strykerConfigOK(root, ws); err != nil {
		return nil, err
	}
	// Stryker reads --mutate as globs: [ and ] are escaped.
	var mutate []string
	for _, f := range files {
		mutate = append(mutate, strings.NewReplacer("[", `\[`, "]", `\]`).Replace(strings.TrimPrefix(f, ws+"/")))
	}
	reports := filepath.Join(root, ws, "reports")
	report := filepath.Join(reports, "mutation", "mutation.json")
	if err := os.Remove(report); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cmd := w.command("pnpm", "run", "--silent", "mutation", "stryker.config.json", "--mutate", strings.Join(mutate, ","),
		"--reporters", "json", "--cleanTempDir", "always")
	cmd.Dir = filepath.Join(root, ws)
	log, failed, err := runLogged(w, cmd, filepath.Join(out, "run.log"))
	switch {
	case err != nil:
		return nil, err
	case failed && strykerNotFoundRE.Match(log):
		return nil, fmt.Errorf("%s cannot run stryker: %s", ws, strykerSetup(ws))
	case failed:
		return nil, testsFail(fmt.Sprintf("pnpm run mutation failed in %s (make test-web shows a test failure; otherwise run make setup)", ws))
	}
	if _, err := os.Stat(report); err != nil {
		return nil, fmt.Errorf("no Stryker json report at %s (the mutation script of %s must be stryker run)", report, ws)
	}
	kept := filepath.Join(out, "ws", strings.ReplaceAll(ws, "/", "_")+".json")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		return nil, err
	}
	if err := moveFile(report, kept); err != nil {
		return nil, err
	}
	_ = os.Remove(filepath.Dir(report)) // only when empty: anything else there is not ours
	_ = os.Remove(reports)
	rows, err := strykerRows(kept, ws, files)
	if err != nil {
		return nil, fmt.Errorf("unparseable Stryker report %s: %v", kept, err)
	}
	return rows, nil
}

// truthy is JavaScript's truthiness for a package.json script: a non-empty string, true or a non-zero number.
func truthy(v any) bool {
	return v != nil && v != "" && v != false && v != 0.0
}

// strykerConfigOK fails unless the workspace's stryker.config.json is readable and loosens nothing.
func strykerConfigOK(root, ws string) error {
	file := filepath.Join(root, ws, "stryker.config.json")
	if _, err := os.Stat(file); err != nil {
		return fmt.Errorf("%s has no stryker.config.json: %s", ws, strykerSetup(ws))
	}
	var c map[string]any
	if err := readJSON(file, &c); err != nil {
		return fmt.Errorf("unparseable %s/stryker.config.json: %w", ws, err)
	}
	if c == nil {
		return fmt.Errorf("unparseable %s/stryker.config.json: not an object", ws)
	}
	var set []string
	for _, k := range []string{"/thresholds/break", "/excludedMutations", "/mutator/excludedMutations"} {
		if pointer(c, k) != nil { // a json null is unset, as in JavaScript
			set = append(set, strings.ReplaceAll(k[1:], "/", "."))
		}
	}
	if len(set) > 0 {
		return fmt.Errorf("%s/stryker.config.json sets %s: mutation testing measures every mutant and gates nothing (ADR 0023); remove it",
			ws, strings.Join(set, ", "))
	}
	return nil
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
