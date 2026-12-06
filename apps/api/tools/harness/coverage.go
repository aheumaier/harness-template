package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Test coverage per Go package and JS workspace (exec plan 0003 P2.5, docs/harness/ci.md#coverage). A trend,
// never a gate (docs/adr/0020-test-coverage-is-a-trend.md): it fails only when it cannot measure (missing tool,
// failing tests, unparseable input), never on a number. A gate on a number invites tests written for the number.
// A report, not a sensor: no rule id, and no required check runs it.
//
//	harness coverage collect <dir>                                 (make coverage)
//	    runs the unit tests with coverage and writes <dir>/coverage.tsv; run in the repo root
//	harness coverage report [--fell] <tsv> [<previous tsv>]
//	    Markdown table on stdout; with a previous tsv, a change column in percentage points. --fell prints only
//	    the rows whose coverage fell since the previous tsv, and nothing when none did (make coverage-fell,
//	    drift.yml). An empty <previous tsv> is none (make passes an empty COVERAGE_PREVIOUS).
//
// coverage.tsv, one row per line, sorted: "<package>\t<covered statements>\t<statements>"
//   - every Go package of API_DIR (`go test -short`: unit tests, as make test-go; files marked
//     "Code generated ... DO NOT EDIT." are excluded), and their sum as "<API_DIR>/...";
//   - every JS workspace (WEB_GLOBS) with a `coverage` script, run as `pnpm run coverage
//     --coverage.provider=v8 --coverage.reporter=json-summary --coverage.reportsDirectory=<dir>` (the
//     measurement is fixed here, not in the workspace's config; apps/web/AGENTS.md); "<workspace>\t-\t-"
//     for a workspace with neither a `test` nor a `coverage` script. One with tests but no `coverage`
//     script fails: its numbers would be missing, not zero.
//
// Each tool's output goes to <dir>/test.log (emptied first), and to stderr when the tool fails.
//
// Exit 1 when tests fail, 2 on a missing tool or unparseable input, 64 on bad usage.

var (
	coverageModeRE  = regexp.MustCompile(`^mode: (set|count|atomic)$`)
	coverageBlockRE = regexp.MustCompile(`^[^ ]+\.go:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+ [0-9]+ [0-9]+$`)
	coveragePkgRE   = regexp.MustCompile(`^[A-Za-z0-9_.@/-]+$`)
	coverageCountRE = regexp.MustCompile(`^[0-9]+$`)
	coverageBOM     = []byte("\xef\xbb\xbf") // node's require strips it from a JSON file
)

// coverageTestsFail is the error of tests that fail: exit 1, not 2.
type coverageTestsFail string

func (e coverageTestsFail) Error() string { return string(e) }

func init() {
	commands.register(command{name: "coverage",
		usage: "harness coverage collect <dir> | harness coverage report [--fell] <tsv> [<previous tsv>]",
		about: "unit-test coverage per Go package and JS workspace, a trend, no gate (make coverage, make coverage-fell: " +
			"coverage.yml, drift.yml)",
		run: func(w world, args []string) int {
			err := errUsage
			switch {
			case len(args) == 2 && args[0] == "collect" && args[1] != "": // "" would be the repo root itself
				err = coverageCollect(w, args[1])
			case len(args) > 0 && args[0] == "report":
				err = coverageReport(w, args[1:])
			}
			switch {
			case err == nil:
				return 0
			case errors.Is(err, errUsage):
				return exitBadArgs
			}
			fmt.Fprintf(w.stderr, "harness coverage: %v\n", err)
			if errors.As(err, new(coverageTestsFail)) {
				return 1
			}
			return 2
		}})
}

// coverageCollect is `collect`: see the header. The repo is the working directory.
func coverageCollect(w world, dir string) error {
	root, err := w.abs(".")
	if err != nil {
		return err
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return err
	}
	if err := needTools(w, "go", "pnpm", "node"); err != nil {
		return err
	}
	out, err := w.abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, f := range []string{"go.out", "coverage.tsv", "ws", "test.log"} {
		if err := os.RemoveAll(filepath.Join(out, f)); err != nil {
			return err
		}
	}
	rows, err := coverageGo(w, root, out, l)
	if err != nil {
		return err
	}
	var pjs []string
	for _, g := range l.list("WEB_GLOBS") {
		pjs = append(pjs, ":(glob)"+g+"/package.json") // glob magic: a * does not cross a /, as in the shell glob
	}
	// gitFiles: a package.json under node_modules/ or fixtures/ is no workspace, as everywhere in the harness.
	if pjs, err = w.gitFiles(root, pjs...); err != nil {
		return errors.New("git ls-files failed listing JS workspaces")
	}
	for _, pj := range pjs {
		row, err := coverageWorkspace(w, root, out, pj)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	slices.Sort(rows)
	return os.WriteFile(filepath.Join(out, "coverage.tsv"), []byte(strings.Join(rows, "\n")+"\n"), 0o644)
}

// coverageGo runs API_DIR's unit tests with a coverage profile in out and returns its rows.
func coverageGo(w world, root, out string, l layout) ([]string, error) {
	api := l.get("API_DIR")
	profile := filepath.Join(out, "go.out")
	cmd := w.command("go", "test", "-short", "-count=1", "-coverprofile="+profile, "./...")
	cmd.Dir = filepath.Join(root, api)
	if err := coverageLogged(w, cmd, filepath.Join(out, "test.log"),
		coverageTestsFail("go test failed in "+api+" (make test-go shows the same failure)")); err != nil {
		return nil, err
	}
	cmd = w.command("go", "list", "-m")
	cmd.Dir, cmd.Stderr = filepath.Join(root, api), w.stderr
	module, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -m failed in %s: run make setup", api)
	}
	// Matched by the Go convention's header, not GENERATED_GLOBS: the shell script this replaces did the same, and
	// the header marks every generator's output, also one that no glob names.
	generated := map[string]bool{}
	list, err := w.git(root, "grep", "-l", "--untracked", "-E", `^// Code generated .* DO NOT EDIT\.$`, "--", l.apiPath("*.go"))
	if exit := new(exec.ExitError); err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // 1: no match
		return nil, errors.New("git grep failed listing generated Go files")
	}
	for _, f := range splitLines(list) {
		generated[f] = true
	}
	b, err := os.ReadFile(profile)
	rows, ok := coverageGoRows(b, strings.TrimRight(string(module), "\n"), l, generated)
	switch {
	case err != nil || !ok:
		return nil, fmt.Errorf("unparseable Go coverage profile %s", profile)
	case len(rows) == 0:
		return nil, fmt.Errorf("no Go packages in %s", profile)
	}
	return rows, nil
}

// coverageGoRows turns a Go profile, one block per line ("<import path>/<file>.go:<l>.<c>,<l>.<c> <statements>
// <count>"), into a row per package of the files outside generated, and their sum; ok is false when a line is not
// such a block of module or the profile is empty. Paths are relative to the repo, through l's API_DIR.
func coverageGoRows(profile []byte, module string, l layout, generated map[string]bool) (rows []string, ok bool) {
	lines := splitLines(profile)
	if len(lines) == 0 || !coverageModeRE.MatchString(lines[0]) {
		return nil, false
	}
	type block struct {
		pkg   string
		stmts int
		hit   bool
	}
	blocks := map[string]*block{}
	for _, line := range lines[1:] {
		if !coverageBlockRE.MatchString(line) {
			return nil, false
		}
		f := strings.Fields(line)
		rel, ok := strings.CutPrefix(f[0][:strings.Index(f[0], ".go:")+3], module+"/")
		if !ok {
			return nil, false
		}
		if rel = l.apiPath(rel); generated[rel] {
			continue
		}
		// A block listed twice (one per test binary that covers it) counts once, covered if any run hit it.
		b := blocks[f[0]]
		if b == nil {
			n, err := strconv.Atoi(f[1])
			if err != nil {
				return nil, false
			}
			b = &block{pkg: rel, stmts: n}
			if i := strings.LastIndex(rel, "/"); i >= 0 {
				b.pkg = rel[:i]
			}
			blocks[f[0]] = b
		}
		b.hit = b.hit || strings.TrimLeft(f[2], "0") != ""
	}
	total, covered := map[string]int{}, map[string]int{}
	all, allCovered := 0, 0
	for _, b := range blocks {
		total[b.pkg] += b.stmts
		all += b.stmts
		if b.hit {
			covered[b.pkg] += b.stmts
			allCovered += b.stmts
		}
	}
	for p, n := range total {
		rows = append(rows, fmt.Sprintf("%s\t%d\t%d", p, covered[p], n))
	}
	if all > 0 {
		rows = append(rows, fmt.Sprintf("%s/...\t%d\t%d", l.get("API_DIR"), allCovered, all)) // "./..." for API_DIR=.
	}
	return rows, true
}

// coverageWorkspace is the row of the JS workspace of package.json pj: its coverage script's statements, or
// "-\t-" when it has no tests.
func coverageWorkspace(w world, root, out, pj string) (string, error) {
	ws := path.Dir(pj)
	switch coverageScripts(filepath.Join(root, pj)) {
	case "none":
		return ws + "\t-\t-", nil
	case "test":
		return "", fmt.Errorf("%s has a test script but no coverage script: add \"coverage\": \"vitest run --coverage\" to %s (apps/web/AGENTS.md)", ws, pj)
	case "":
		return "", fmt.Errorf("cannot read the scripts of %s: fix its JSON", pj)
	}
	dir := filepath.Join(out, "ws", strings.ReplaceAll(ws, "/", "_"))
	cmd := w.command("pnpm", "run", "--silent", "coverage", "--coverage.provider=v8", "--coverage.reporter=json-summary",
		"--coverage.reportsDirectory="+dir)
	cmd.Dir = filepath.Join(root, ws)
	if err := coverageLogged(w, cmd, filepath.Join(out, "test.log"), coverageTestsFail("pnpm run coverage failed in "+ws+
		" (make test-web shows a test failure; otherwise run make setup)")); err != nil {
		return "", err
	}
	summary := filepath.Join(dir, "coverage-summary.json")
	b, err := os.ReadFile(summary)
	var s struct {
		Total struct {
			Statements map[string]any `json:"statements"`
		} `json:"total"`
	}
	if err == nil {
		err = json.Unmarshal(bytes.TrimPrefix(b, coverageBOM), &s)
	}
	c, cOK := s.Total.Statements["covered"].(float64)
	t, tOK := s.Total.Statements["total"].(float64)
	if err != nil || !cOK || !tOK || c != math.Trunc(c) || t != math.Trunc(t) {
		return "", fmt.Errorf("no istanbul json-summary at %s (the coverage script of %s must write one)", summary, ws)
	}
	return ws + "\t" + strconv.FormatFloat(c, 'f', -1, 64) + "\t" + strconv.FormatFloat(t, 'f', -1, 64), nil
}

// coverageScripts names which script of a package.json decides its row: "coverage", else "test", else "none";
// "" when the file cannot be read. A script counts when its value is truthy in JavaScript, as in the node check
// this replaces.
func coverageScripts(file string) string {
	b, err := os.ReadFile(file)
	var pkg any
	if err != nil || json.Unmarshal(bytes.TrimPrefix(b, coverageBOM), &pkg) != nil || pkg == nil {
		return ""
	}
	top, _ := pkg.(map[string]any)
	scripts, _ := top["scripts"].(map[string]any)
	truthy := func(v any) bool {
		switch v := v.(type) {
		case nil:
			return false
		case bool:
			return v
		case float64:
			return v != 0
		case string:
			return v != ""
		}
		return true
	}
	switch {
	case truthy(scripts["coverage"]):
		return "coverage"
	case truthy(scripts["test"]):
		return "test"
	}
	return "none"
}

// coverageLogged runs cmd with its output appended to log; when cmd fails, it returns fail.
func coverageLogged(w world, cmd *exec.Cmd, log string, fail coverageTestsFail) error {
	_, failed, err := runLogged(w, cmd, log)
	if err == nil && failed {
		return fail
	}
	return err
}

// coverageReport is `report`: see the header.
func coverageReport(w world, args []string) error {
	fell := len(args) > 0 && args[0] == "--fell"
	if fell {
		args = args[1:]
	}
	if len(args) < 1 || len(args) > 2 {
		return errUsage
	}
	if fell && (len(args) < 2 || args[1] == "") {
		return errors.New("report --fell needs a previous tsv")
	}
	cur, err := coverageRows(w, args[0])
	if err != nil {
		return err
	}
	var prev [][]string
	if len(args) == 2 && args[1] != "" {
		if prev, err = coverageRows(w, args[1]); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w.stdout, coverageTable(cur, prev, fell))
	return err
}

// coverageRows reads a coverage.tsv: every row is a package name and two counts (or "-\t-"). The previous tsv
// comes from an artifact of an earlier run, so it is parsed, not trusted.
func coverageRows(w world, file string) ([][]string, error) {
	p, err := w.abs(file)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("no coverage rows in %s", file)
	}
	var rows [][]string
	for _, line := range splitLines(b) {
		f := strings.Split(line, "\t")
		if len(f) != 3 || !coveragePkgRE.MatchString(f[0]) || !(f[1] == "-" && f[2] == "-" ||
			coverageCountRE.MatchString(f[1]) && coverageCountRE.MatchString(f[2]) && coverageNum(f[1]) <= coverageNum(f[2])) {
			return nil, fmt.Errorf("unparseable coverage file %s (expected <package>\\t<covered>\\t<statements> per line)", file)
		}
		rows = append(rows, f)
	}
	return rows, nil
}

// coverageNum is a count or a percentage as a number.
func coverageNum(s string) float64 {
	n, _ := strconv.ParseFloat(s, 64)
	return n
}

// coverageTable is the Markdown table of the rows of cur, with the change since prev when there is one; fell keeps
// only the rows that fell. A change is taken between the rounded percentages shown, not the exact ratios.
func coverageTable(cur, prev [][]string, fell bool) string {
	pct := func(c, t string) string {
		if coverageNum(t) > 0 {
			return fmt.Sprintf("%.1f", 100*coverageNum(c)/coverageNum(t))
		}
		return ""
	}
	before := map[string]string{} // "" for a package without statements
	for _, r := range prev {
		if r[2] != "-" {
			before[r[0]] = pct(r[1], r[2])
		}
	}
	var rows strings.Builder
	for _, r := range cur {
		now, shown, stmts := "", "no tests", ""
		if r[2] != "-" {
			now, shown, stmts = pct(r[1], r[2]), "no statements", r[2]
			if now != "" {
				shown = now + "%"
			}
		}
		was, had := before[r[0]]
		change := ""
		switch {
		case prev == nil:
		case now != "" && had && was != "":
			change = fmt.Sprintf("%+.1f", coverageNum(now)-coverageNum(was))
		case now != "":
			change = "new"
		case r[2] == "-" && had && was != "": // a workspace that had coverage and now has no tests fell all the way
			change = fmt.Sprintf("%+.1f", -coverageNum(was))
		}
		if change == "-0.0" || change == "+0.0" {
			change = "0.0"
		}
		if fell && !strings.HasPrefix(change, "-") {
			continue
		}
		fmt.Fprintf(&rows, "| %s | %s | %s |", r[0], stmts, shown)
		if prev != nil {
			fmt.Fprintf(&rows, " %s |", change)
		}
		rows.WriteString("\n")
	}
	if rows.Len() == 0 {
		return ""
	}
	head := "### Coverage per package (unit tests, statements; a trend, not a gate)\n\n"
	if fell {
		head = "### Coverage fell since the last drift run (unit tests, statements)\n\n"
	}
	if prev != nil {
		return head + "| Package | Statements | Coverage | Change (pp) |\n|---|---:|---:|---:|\n" + rows.String()
	}
	return head + "| Package | Statements | Coverage |\n|---|---:|---:|\n" + rows.String()
}
