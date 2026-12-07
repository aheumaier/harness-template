package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The json reports `harness mutation collect` reads, and mutants.tsv, which `harness mutation report` reads
// (mutation.go).

// gremlinsStatus maps gremlins' statuses to mutants.tsv's.
var gremlinsStatus = map[string]string{"KILLED": "killed", "TIMED OUT": "timeout", "LIVED": "survived",
	"NOT COVERED": "nocoverage", "NOT VIABLE": "invalid", "SKIPPED": "skipped"}

var gremlinsTypeRE = regexp.MustCompile(`^[A-Z_]+$`)

// gremlinsRows reads gremlins' json report: its file names are relative to the module (prefix is its repo path
// with a trailing slash) and must be in the selection mine.
func gremlinsRows(report, prefix, pkg string, mine []string) ([]string, error) {
	var j struct {
		Files *[]struct {
			FileName  string `json:"file_name"`
			Mutations []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Line   *int   `json:"line"`
				Column *int   `json:"column"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := readJSON(report, &j); err != nil {
		return nil, err
	}
	if j.Files == nil {
		return nil, errors.New("no files array")
	}
	var rows []string
	for _, f := range *j.Files {
		p := prefix + f.FileName
		if !mutableNameRE.MatchString(f.FileName) || !strings.HasSuffix(p, ".go") {
			return nil, fmt.Errorf("unexpected file_name %s", f.FileName)
		}
		if !slices.Contains(mine, p) {
			return nil, fmt.Errorf("a file outside the selection: %s", p)
		}
		for _, m := range f.Mutations {
			status, ok := gremlinsStatus[m.Status]
			if !ok || !gremlinsTypeRE.MatchString(m.Type) || m.Line == nil || m.Column == nil {
				return nil, fmt.Errorf("unexpected mutation %s", jsonOf(m))
			}
			rows = append(rows, fmt.Sprintf("%s\t%s:%d:%d\t%s\t%s", pkg, p, *m.Line, *m.Column, m.Type, status))
		}
	}
	return rows, nil
}

// strykerStatus maps Stryker's statuses (mutation-testing-report-schema) to mutants.tsv's.
var strykerStatus = map[string]string{"Killed": "killed", "Timeout": "timeout", "Survived": "survived",
	"NoCoverage": "nocoverage", "CompileError": "invalid", "RuntimeError": "invalid", "Ignored": "ignored"}

var strykerMutatorRE = regexp.MustCompile(`^[A-Za-z]+$`)

// strykerRows reads Stryker's json report: its file names are relative to the workspace ws and must be in the
// selection files (repo paths).
func strykerRows(report, ws string, files []string) ([]string, error) {
	var j struct {
		Files *map[string]struct {
			Mutants *[]struct {
				MutatorName string `json:"mutatorName"`
				Status      string `json:"status"`
				Location    struct {
					Start *struct {
						Line   *int `json:"line"`
						Column *int `json:"column"`
					} `json:"start"`
				} `json:"location"`
			} `json:"mutants"`
		} `json:"files"`
	}
	if err := readJSON(report, &j); err != nil {
		return nil, err
	}
	if j.Files == nil {
		return nil, errors.New("no files object")
	}
	var rows []string
	for _, n := range slices.Sorted(maps.Keys(*j.Files)) {
		f := (*j.Files)[n]
		p := ws + "/" + n
		if !mutableNameRE.MatchString(n) || f.Mutants == nil {
			return nil, fmt.Errorf("unexpected file %s", n)
		}
		if !slices.Contains(files, p) {
			return nil, fmt.Errorf("a file outside the selection: %s", p)
		}
		for _, m := range *f.Mutants {
			status, ok := strykerStatus[m.Status]
			s := m.Location.Start
			if !ok || !strykerMutatorRE.MatchString(m.MutatorName) || s == nil || s.Line == nil || s.Column == nil {
				return nil, fmt.Errorf("unexpected mutant %s", jsonOf(m))
			}
			rows = append(rows, fmt.Sprintf("%s\t%s:%d:%d\t%s\t%s", ws, p, *s.Line, *s.Column, m.MutatorName, status))
		}
	}
	return rows, nil
}

// mutantRow is one line of mutants.tsv; file and line come from loc, <path>:<line>:<column> (a notests row: <path>,
// line 0).
type mutantRow struct {
	pkg, loc, file, mutator, status string
	line                            int
}

var (
	mutantPkgRE     = regexp.MustCompile(`^[A-Za-z0-9_.@/-]+$`)
	mutantLineColRE = regexp.MustCompile(`:([0-9]+):[0-9]+$`)
	mutantMutatorRE = regexp.MustCompile(`^([A-Za-z_]+|-)$`)
	mutantStatuses  = []string{"killed", "timeout", "survived", "nocoverage", "invalid", "ignored", "skipped", "notests"}
)

// readMutants reads and checks mutants.tsv.
func readMutants(tsv string) ([]mutantRow, error) {
	b, err := os.ReadFile(tsv)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no %s: run make mutation", tsv)
	}
	if err != nil {
		return nil, err
	}
	var rows []mutantRow
	for _, l := range splitLines(b) {
		f := strings.Split(l, "\t")
		if len(f) != 4 {
			return nil, unparseableMutants(tsv)
		}
		r := mutantRow{pkg: f[0], loc: f[1], file: mutantLineColRE.ReplaceAllString(f[1], ""), mutator: f[2], status: f[3]}
		if m := mutantLineColRE.FindStringSubmatch(r.loc); m != nil {
			r.line, _ = strconv.Atoi(m[1])
		}
		if (r.line < 1) != (r.status == "notests") || !mutantPkgRE.MatchString(r.pkg) || !mutableNameRE.MatchString(r.file) || !mutantMutatorRE.MatchString(r.mutator) ||
			!slices.Contains(mutantStatuses, r.status) {
			return nil, unparseableMutants(tsv)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func unparseableMutants(tsv string) error {
	return fmt.Errorf(`unparseable mutants file %s (expected <package>\t<path:line:column>\t<mutator>\t<status> per line)`, tsv)
}

// mutationReport is `report`: the Markdown score table per package, in the order the packages first appear, then
// unless scores every surviving mutant.
func mutationReport(w world, tsv, since string, scores bool) error {
	p, err := w.abs(tsv)
	if err != nil {
		return err
	}
	rows, err := readMutants(p)
	if err != nil {
		return err
	}
	fmt.Fprintf(w.stdout, "### Mutation testing of the files changed since %s (a trend, not a gate)\n\n", since)
	if len(rows) == 0 {
		fmt.Fprintln(w.stdout, "No mutable Go or TypeScript source file changed.")
		return nil
	}
	var order []string
	count := map[[2]string]int{}
	files := map[string]map[string]bool{}
	var live []string
	for _, r := range rows {
		if files[r.pkg] == nil {
			order = append(order, r.pkg)
			files[r.pkg] = map[string]bool{}
		}
		files[r.pkg][r.file] = true
		count[[2]string{r.pkg, r.status}]++
		if r.status == "survived" {
			live = append(live, fmt.Sprintf("- `%s`: %s\n", r.loc, r.mutator))
		}
	}
	fmt.Fprint(w.stdout, "Score: killed and timed-out mutants over all valid mutants (survived and not covered ones count against it).\n\n"+
		"| Package | Files with mutants | Mutants | Killed | Timed out | Survived | No coverage | Score |\n"+
		"|---|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, pkg := range order {
		n := func(status string) int { return count[[2]string{pkg, status}] }
		if n("notests") > 0 {
			fmt.Fprintf(w.stdout, "| %s |  |  |  |  |  |  | no tests (%d files) |\n", pkg, len(files[pkg]))
			continue
		}
		det := n("killed") + n("timeout")
		all := det + n("survived") + n("nocoverage")
		score := "no mutants"
		if all > 0 {
			score = fmt.Sprintf("%.1f%%", 100*float64(det)/float64(all))
		}
		fmt.Fprintf(w.stdout, "| %s | %d | %d | %d | %d | %d | %d | %s |\n", pkg, len(files[pkg]), all, n("killed"),
			n("timeout"), n("survived"), n("nocoverage"), score)
	}
	if len(live) > 0 && !scores {
		fmt.Fprintf(w.stdout, "\n#### Surviving mutants (%d): a test covers the line but none fails when it changes\n\n%s",
			len(live), strings.Join(live, ""))
	}
	return nil
}
