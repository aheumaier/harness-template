package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The CRAP gate (rule code-crap, docs/adr/0051-crap-and-mutation-gates.md): no hand-written function may score
// above crapMax, CRAP = complexity² × (1 − coverage)³ + complexity. The tools compute the scores; this reads them.
//
//	harness crap go [--all | --integration | --harness] <root> <profile> <package>...
//	    go-crap on the coverage profile of API_DIR's tests (make test-go: -short, no build tags), for the
//	    non-test, non-generated files of the packages (go list patterns, relative to API_DIR). A package without
//	    unit test files is left to --integration and named in a notice line; --all judges it too (a STACK
//	    without db has no integration tests to leave it to). --integration reads the profile of
//	    make test-integration (-tags=integration, unit tests included) and judges every package it lists: the
//	    files of the tagged build, and of a package without unit tests also those of the untagged one.
//	    --harness judges every package of the harness's own module (API_DIR/tools/harness, make test-harness's
//	    profile; docs/adr/0052-harness-code-under-crap-and-mutation-gates.md) against crapBaselineFile: a function
//	    listed there by the hash of its source may keep its score, never raise it. Editing it changes the hash, so
//	    it must then score crapMax or less like any other; a row no function matches fails, so the list only shrinks.
//	harness crap web <root> <workspace>...
//	    crap-typescript in each workspace (it runs the workspace's Vitest with coverage itself), src/gen/ excluded
//	    where GENERATED_GLOBS names it, and nothing else. A workspace without test files fails unless its Vitest
//	    config sets passWithNoTests: then its functions score at 0% coverage. It fails (exit 2) on a package.json
//	    or a symbolic link below src/, and on a named function of src/ in Vitest's coverage report that
//	    crap-typescript did not score at its line: the tool takes the one for a project of its own, skips the
//	    link, and skips a function by its file's name or inside an expression, whatever its flags say.
//
// Exit 1 on a function above crapMax (or a stale baseline row), 2 when a tool fails or its output does not parse, 64 on bad usage.

const (
	crapMax          = 10
	crapBaselineFile = "scripts/harness/crap-baseline.txt"
)

func init() {
	commands.register(sensor("crap",
		"harness crap go [--all | --integration | --harness] <root> <profile> <package>... | harness crap web <root> <workspace>...",
		"functions scoring above CRAP 10 (go-crap, crap-typescript): make crap, in make check", crapCheck))
}

// crapMode is which packages harness crap go judges, and with which build tags.
type crapMode int

const (
	crapUnitTested  crapMode = iota // packages with unit test files, no build tags
	crapAll                         // every package, no build tags
	crapIntegration                 // every package, -tags=integration
	crapHarness                     // every package of the harness module, against crapBaselineFile
)

func crapCheck(w world, args []string) (bool, error) {
	mode := crapUnitTested
	if len(args) > 1 && args[0] == "go" && strings.HasPrefix(args[1], "-") {
		m, ok := map[string]crapMode{"--all": crapAll, "--integration": crapIntegration, "--harness": crapHarness}[args[1]]
		if !ok {
			return false, errUsage
		}
		mode, args = m, append(args[:1:1], args[2:]...)
	}
	switch {
	case len(args) >= 4 && args[0] == "go":
		return crapGo(w, args[1], args[2], args[3:], mode)
	case len(args) >= 3 && args[0] == "web":
		return crapWeb(w, args[1], args[2:])
	}
	return false, errUsage
}

func crapGo(w world, root, profile string, pkgs []string, mode crapMode) (bool, error) {
	root, err := w.abs(root)
	if err != nil {
		return false, err
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return false, err
	}
	dir, baseline, err := crapModule(root, l, mode)
	if err != nil {
		return false, err
	}
	scores, err := crapGoScores(w, root, dir, profile, pkgs, mode)
	if err != nil {
		return false, err
	}
	bad := false
	for _, s := range scores {
		failed, err := baseline.judge(w, root, s)
		if err != nil {
			return false, err
		}
		bad = bad || failed
	}
	return baseline.stale(w) || bad, nil
}

// crapModule is the module mode judges, relative to root, and the baseline it is judged against (none but for
// the harness's own module).
func crapModule(root string, l layout, mode crapMode) (string, crapBaseline, error) {
	if mode != crapHarness {
		return l.get("API_DIR"), nil, nil
	}
	b, err := readCrapBaseline(root)
	return l.apiPath("tools/harness"), b, err
}

// crapGoScores runs go-crap on profile in the module at dir and returns the functions above crapMax in the files
// crapGoFiles lists, named by their repo path.
func crapGoScores(w world, root, dir, profile string, pkgs []string, mode crapMode) ([]crapScore, error) {
	module := filepath.Join(root, dir)
	profile, err := w.abs(profile)
	if err != nil {
		return nil, err
	}
	files, err := crapGoFiles(w, module, pkgs, mode)
	if err != nil {
		return nil, err
	}
	inModule, err := crapProfileCopy(module, profile)
	defer os.Remove(inModule) // "" when there is no copy
	if err != nil {
		return nil, err
	}
	out, err := crapRun(crapIn(w.command("go-crap", "scan", "--coverage-profile", inModule, "--no-progress", "--format", "json"), module))
	if err != nil {
		return nil, err
	}
	entries, err := parseGoCrap(out, module)
	if err != nil {
		return nil, err
	}
	var scores []crapScore
	for _, s := range entries {
		if files[s.file] && s.crap > crapMax {
			s.file = path.Join(dir, s.file)
			scores = append(scores, s)
		}
	}
	return scores, nil
}

// crapProfileCopy copies profile into module's own directory and returns the copy. go-crap takes the module from
// the nearest go.mod above the profile, not from its working directory: a root go.mod (README (b)) or one planted
// in an ignored .cache would make it score another module, and every function of this one would drop out.
func crapProfileCopy(module, profile string) (string, error) {
	b, err := os.ReadFile(profile)
	if err != nil {
		return "", fmt.Errorf("no coverage profile %s (%w): run make test-go, test-harness or test-integration", profile, err)
	}
	f, err := os.CreateTemp(module, ".crap-*.out")
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	return f.Name(), errors.Join(err, f.Close())
}

// parseGoCrap reads go-crap's JSON report on module: every entry, its file relative to module.
func parseGoCrap(out []byte, module string) ([]crapScore, error) {
	var report struct {
		Entries *[]struct {
			File       string   `json:"file"`
			Function   string   `json:"function"`
			Line       *int     `json:"line"`
			Crap       *float64 `json:"crap"`
			Cyclomatic *int     `json:"cyclomatic"`
			Coverage   *float64 `json:"coverage"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out, &report); err != nil || report.Entries == nil {
		return nil, fmt.Errorf("unparseable go-crap report (no entries array): %s", crapExcerpt(out))
	}
	var scores []crapScore
	for _, e := range *report.Entries {
		if e.Line == nil || e.Crap == nil || e.Cyclomatic == nil || e.Coverage == nil {
			return nil, fmt.Errorf("unexpected go-crap entry %s", jsonOf(e))
		}
		if !filepath.IsLocal(e.File) {
			return nil, fmt.Errorf("go-crap named %s, not a path inside %s", e.File, module)
		}
		scores = append(scores, crapScore{e.File, *e.Line, e.Function, *e.Crap, *e.Cyclomatic, *e.Coverage})
	}
	return scores, nil
}

// crapGoFiles lists the Go files, cgo ones included, relative to module, that go list builds for the packages the
// mode judges. In integration mode: those of the build with the tag, and those of the build without it for a
// package without unit tests; a unit-tested package's files outside the tagged build are judged by make check, and
// the integration profile, which never ran them, would score them at 0%.
func crapGoFiles(w world, module string, pkgs []string, mode crapMode) (map[string]bool, error) {
	untagged, err := goPackageFiles(w, module, pkgs)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	add := func(p goPackage) {
		for _, name := range p.files {
			files[filepath.ToSlash(filepath.Join(p.dir, name))] = true
		}
	}
	for _, p := range untagged {
		switch {
		case mode == crapUnitTested && !p.unitTested:
			if len(p.files) > 0 {
				fmt.Fprintf(w.stdout, "notice: crap: %s has no unit tests, so make check-all judges it on integration coverage\n", p.dir)
			}
		case mode == crapIntegration && p.unitTested:
		default:
			add(p)
		}
	}
	if mode == crapIntegration {
		tagged, err := goPackageFiles(w, module, pkgs, "-tags=integration")
		if err != nil {
			return nil, err
		}
		for _, p := range tagged {
			add(p)
		}
	}
	return files, nil
}

// goPackage is one package go list built: its directory relative to the module, whether it has unit test files,
// and its Go files, cgo ones included.
type goPackage struct {
	dir        string
	unitTested bool
	files      []string
}

// goPackageFiles runs go list in module for the packages, with the flags.
func goPackageFiles(w world, module string, pkgs []string, flags ...string) ([]goPackage, error) {
	args := append([]string{"list", "-f", `{{.Dir}}{{"\t"}}{{len .TestGoFiles}}{{"\t"}}{{len .XTestGoFiles}}{{range .GoFiles}}{{"\t"}}{{.}}{{end}}{{range .CgoFiles}}{{"\t"}}{{.}}{{end}}`}, flags...)
	out, err := crapRun(crapIn(w.command("go", append(args, pkgs...)...), module))
	if err != nil {
		return nil, err
	}
	var list []goPackage
	for _, line := range splitLines(out) {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			return nil, fmt.Errorf("unexpected go list line %q", line)
		}
		dir, err := filepath.Rel(module, f[0])
		if err != nil || strings.HasPrefix(dir, "..") {
			return nil, fmt.Errorf("go list named %s, outside %s", f[0], module)
		}
		list = append(list, goPackage{dir, f[1] != "0" || f[2] != "0", f[3:]})
	}
	return list, nil
}

func crapWeb(w world, root string, workspaces []string) (bool, error) {
	root, err := w.abs(root)
	if err != nil {
		return false, err
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return false, err
	}
	bad := false
	for _, ws := range workspaces {
		failed, err := crapWorkspace(w, root, ws, slices.Contains(l.list("GENERATED_GLOBS"), ws+"/src/gen/*"))
		if err != nil {
			return false, err
		}
		bad = bad || failed
	}
	return bad, nil
}

// crapWorkspace runs crap-typescript in the workspace ws and prints its findings; gen says GENERATED_GLOBS names
// its src/gen/, which is then not judged. It deletes the workspace's coverage report first: crap-typescript reuses
// one it finds instead of running the tests.
func crapWorkspace(w world, root, ws string, gen bool) (bool, error) {
	dir := filepath.Join(root, ws)
	if err := os.Remove(filepath.Join(dir, "coverage", "coverage-final.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := crapCheckSrc(dir, ws); err != nil {
		return false, err
	}
	args := []string{"--format", "json", "--threshold", fmt.Sprint(crapMax), "--use-default-exclusions=false"}
	if gen {
		args = append(args, "--exclude-path-regex", "^src/gen/")
	}
	cmd := crapIn(w.command("crap-typescript", args...), dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil && !errors.As(err, new(*exec.ExitError)) {
		return false, fmt.Errorf("crap-typescript: %v (run make setup)", err)
	}
	var report struct {
		Status  string `json:"status"`
		Methods *[]struct {
			Crap      *float64 `json:"crap"`
			CC        *int     `json:"cc"`
			Cov       *float64 `json:"cov"`
			Method    string   `json:"method"`
			Src       string   `json:"src"`
			LineStart *int     `json:"lineStart"`
		} `json:"methods"`
	}
	failed := false
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil && len(bytes.TrimSpace(stdout.Bytes())) > 0 {
		return false, fmt.Errorf("unparseable crap-typescript report in %s (%v): %s", ws, err, crapExcerpt(stdout.Bytes()))
	}
	scored := map[string]map[int]bool{}
	if report.Methods != nil {
		for _, m := range *report.Methods {
			if m.Crap == nil && m.LineStart != nil {
				return false, fmt.Errorf("%s/%s:%d: crap-typescript measured no coverage for %s: add a test that "+
					"imports it, or fix the workspace's coverage config", ws, m.Src, *m.LineStart, m.Method)
			}
			if m.Crap == nil || m.CC == nil || m.Cov == nil || m.LineStart == nil {
				return false, fmt.Errorf("unexpected crap-typescript method in %s: %s", ws, jsonOf(m))
			}
			if scored[m.Src] == nil {
				scored[m.Src] = map[int]bool{}
			}
			scored[m.Src][*m.LineStart] = true
			if *m.Crap > crapMax {
				failed = true
				crapScore{ws + "/" + m.Src, *m.LineStart, m.Method, *m.Crap, *m.CC, *m.Cov}.print(w)
			}
		}
	}
	// Exit 0 passed, 2 over the threshold: anything else, or a report that disagrees, is a failed run.
	code, status := 0, "passed"
	if failed {
		code, status = 2, "failed"
	}
	if report.Methods == nil || cmd.ProcessState.ExitCode() != code || report.Status != status {
		return false, fmt.Errorf("crap-typescript failed in %s (exit %d; a workspace needs Vitest and @vitest/coverage-v8): %s",
			ws, cmd.ProcessState.ExitCode(), crapExcerpt(stderr.Bytes()))
	}
	return failed, crapUnscored(dir, ws, scored, gen)
}

// crapCheckSrc fails on a package.json (in any case: macOS ignores it) below the workspace's src/: crap-typescript
// takes its directory for a project of its own and reads a coverage report it finds there instead of running the
// tests. It fails on a symbolic link there too: coverage names the linked file by its target, which may lie outside
// the workspace, and crap-typescript skips the link, so neither is judged.
func crapCheckSrc(dir, ws string) error {
	src := filepath.Join(dir, "src")
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		switch {
		case p == src && errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case strings.EqualFold(d.Name(), "package.json"):
			rel, _ := filepath.Rel(dir, p)
			return fmt.Errorf("%s/%s: crap-typescript would judge its directory as a project of its own, on any "+
				"coverage report found there: remove it (rule: code-crap)", ws, filepath.ToSlash(rel))
		case d.Type()&fs.ModeSymlink != 0:
			rel, _ := filepath.Rel(dir, p)
			return fmt.Errorf("%s/%s: a symbolic link below src/ is judged by no CRAP tool: replace it with the "+
				"file, or import the code from its place (rule: code-crap)", ws, filepath.ToSlash(rel))
		}
		return nil
	})
}

// anonymousFnRE is how Vitest's v8 coverage names a function without a name.
var anonymousFnRE = regexp.MustCompile(`^(\(anonymous_[0-9]+\))?$`)

// crapUnscored fails on a named function of src/ (less src/gen/ when gen) in the coverage report the run wrote that
// crap-typescript did not score at its line (scored: file, then line): it skips some file names (.test. or .spec.
// anywhere, .mts, .cts) and directories (__tests__/, dist/, coverage/ and others) whatever
// --use-default-exclusions says, and a named function inside an expression, such as an array.
func crapUnscored(dir, ws string, scored map[string]map[int]bool, gen bool) error {
	report := filepath.Join(dir, "coverage", "coverage-final.json")
	var cov map[string]struct {
		FnMap map[string]struct {
			Name string `json:"name"`
			Decl struct {
				Start struct {
					Line int `json:"line"`
				} `json:"start"`
			} `json:"decl"`
		} `json:"fnMap"`
	}
	if err := readJSON(report, &cov); err != nil {
		return fmt.Errorf("unreadable Vitest coverage report %s: %v", report, err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for _, file := range slices.Sorted(maps.Keys(cov)) {
		rel, err := filepath.Rel(real, file)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("Vitest coverage report %s names %s, outside %s", report, file, ws)
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, "src/") || gen && strings.HasPrefix(rel, "src/gen/") {
			continue
		}
		missed, name := 0, ""
		for _, fn := range cov[file].FnMap {
			line := fn.Decl.Start.Line
			switch {
			case line < 1:
				return fmt.Errorf("Vitest coverage report %s: no line for function %q of %s", report, fn.Name, file)
			case !anonymousFnRE.MatchString(fn.Name) && !scored[rel][line] && (missed == 0 || line < missed):
				missed, name = line, fn.Name
			}
		}
		if missed > 0 {
			return fmt.Errorf("%s/%s:%d: crap-typescript does not score %s (it skips a file by its name or directory, "+
				"and a function inside an expression such as an array): rename or move the file, or declare the "+
				"function on its own (rule: code-crap)", ws, rel, missed, name)
		}
	}
	return nil
}

// crapScore is one function's score: its repo path, line and name, CRAP, complexity and coverage in percent.
type crapScore struct {
	file string
	line int
	fn   string
	crap float64
	cc   int
	cov  float64
}

func (s crapScore) print(w world) { s.printAt(w, crapMax) }

// printAt prints s as a finding; allowed is the score it may have (crapMax, or its baselined one).
func (s crapScore) printAt(w world, allowed float64) {
	printFinding(w.stdout, s.file, s.line, "code-crap", "%s has CRAP %.2f (complexity %d, coverage %.0f%%, at most %v): "+
		"split the function, or test the untested branches", s.fn, s.crap, s.cc, s.cov, allowed)
}

// crapIn sets cmd to run in dir with PWD=dir: go and go-crap name files from PWD when it reaches dir by a link.
func crapIn(cmd *exec.Cmd, dir string) *exec.Cmd {
	cmd.Dir, cmd.Env = dir, append(slices.Clip(cmd.Env), "PWD="+dir)
	return cmd
}

// crapRun runs cmd and returns its stdout; a failed run's error carries its stderr.
func crapRun(cmd *exec.Cmd) ([]byte, error) {
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, fmt.Errorf("%s: %v (run make setup)", cmd.Args[0], err)
	}
	if err != nil {
		var stderr []byte
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
			stderr = exit.Stderr
		}
		return nil, fmt.Errorf("%s failed (%v): %s", cmd.Args[0], err, crapExcerpt(stderr))
	}
	return out, nil
}

// crapExcerpt is the start of a tool's output, for an error message.
func crapExcerpt(b []byte) string {
	const max = 2000
	s := strings.TrimSpace(string(b))
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}
