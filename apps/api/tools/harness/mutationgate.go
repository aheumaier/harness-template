package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The mutation gate (rule test-mutants-killed, docs/adr/0051-crap-and-mutation-gates.md, and for the harness's own
// module docs/adr/0052-harness-code-under-crap-and-mutation-gates.md): no mutant may survive on a line the change adds.
//
//	harness mutation-gate <root>                                    (make mutation-gate, in make check-all)
//	    mutates the mutable source (mutation.go) with lines added between the merge base of HEAD and BASE_REF (env;
//	    unset: origin/main, else main) and the working tree, untracked files in full, into .cache/mutation-gate/:
//	    gremlins on the whole file, Stryker on the added lines only (--mutate <file>:<first>-<last>) and
//	    --incremental, its incremental files kept in .cache/mutation-gate/incremental/ while the workspaces and
//	    the root's files are unchanged (strykerFingerprint). A line the change removes from the mutable source of
//	    a package it touches (API_DIR, the harness module, a workspace) excuses one added line of the same trimmed text in that
//	    package (a moved, re-indented or renamed line), which is not judged.
//	    It fails on a mutant on an added line that survived, that no test runs (unless its Go package in API_DIR has
//	    no unit tests: make check-all's integration coverage is code-crap's to judge) or that Stryker's disable comment
//	    ignores, unless the line carries `reason: … (rule: test-mutants-killed)`; the reason waives every mutant
//	    on its line. Killed, timed-out and invalid mutants pass. Untested Go packages, Go files gremlins cannot find
//	    the tests of (gremlinsTestsOwn) and workspaces without tests are counted in a notice line.
//
// Exit 1 on a finding, 2 when it cannot measure (failing tests included), 64 on bad usage.

const mutationGateDir = ".cache/mutation-gate"

func init() {
	commands.register(rootSensor("mutation-gate",
		"test-mutants-killed: surviving mutants on the lines a change adds (make mutation-gate, in make check-all; env BASE_REF)",
		mutationGate))
}

func mutationGate(w world, root string) (bool, error) {
	out := filepath.Join(root, mutationGateDir)
	if err := mutationOut(w, out); err != nil {
		return false, err
	}
	base, err := w.mergeBase(root, w.getenv("BASE_REF"))
	if err != nil {
		return false, err
	}
	l, err := loadLayout(w, root)
	if err != nil {
		return false, err
	}
	changed, err := changedFiles(w, root, base)
	if err != nil {
		return false, err
	}
	untracked, err := w.lsFiles(root, "-o", "--exclude-standard")
	if err != nil {
		return false, err
	}
	sel, err := selectMutable(w, root, l, append(changed, untracked...))
	if err != nil {
		return false, err
	}
	added, err := addedLines(w, root, base, l, sel)
	if err != nil {
		return false, err
	}
	sum, err := strykerFingerprint(w, root, l)
	if err != nil {
		return false, err
	}
	opts := strykerOpts{ranges: map[string][][2]int{}, incremental: filepath.Join(out, "incremental"), fingerprint: sum}
	var touched []mutable
	for _, m := range sel {
		if r := lineRanges(added[m.path]); len(r) > 0 {
			touched = append(touched, m)
			opts.ranges[m.path] = r
		}
	}
	if err := mutateFiles(w, root, out, l, touched, opts); err != nil {
		return false, err
	}
	rows, err := readMutants(filepath.Join(out, "mutants.tsv"))
	if err != nil {
		return false, err
	}
	notOwn := 0
	for _, m := range touched {
		if m.pkg == l.get("API_DIR") {
			if own, err := gremlinsTestsOwn(root, l.apiPrefix(), m.path); err != nil {
				return false, err
			} else if !own {
				notOwn++
			}
		}
	}
	untested, err := untestedGoFiles(w, root, l, rows, added)
	if err != nil {
		return false, err
	}
	bad, timeouts, untestedPkg, notests := false, 0, 0, 0
	for _, r := range rows {
		if r.status == "notests" {
			notests++
			continue
		}
		text, isAdded := added[r.file][r.line]
		if !isAdded || equivalentMutant(text) {
			continue
		}
		switch {
		case r.status == "timeout":
			timeouts++
		case r.status == "survived":
			bad = true
			printFinding(w.stdout, r.file, r.line, "test-mutants-killed", "a %s mutant survived: a test runs this line, "+
				"but none fails when it changes. Assert what the line does; for an equivalent mutant (no test can tell it "+
				"apart) add `reason: … (rule: test-mutants-killed)` to the line. Reproduce: make mutation-gate", r.mutator)
		case r.status == "ignored":
			bad = true
			printFinding(w.stdout, r.file, r.line, "test-mutants-killed", "a %s mutant is ignored: a Stryker"+" disable "+
				"comment or ignorer keeps it from running. Remove it; for an equivalent mutant add "+
				"`reason: … (rule: test-mutants-killed)` to the line. Reproduce: make mutation-gate", r.mutator)
		case r.status == "nocoverage" && untested[r.file]:
			untestedPkg++
		case r.status == "nocoverage":
			bad = true
			printFinding(w.stdout, r.file, r.line, "test-mutants-killed", "a %s mutant is never tested: no test runs this "+
				"line. Add a test that does and asserts what it does; for an equivalent mutant add "+
				"`reason: … (rule: test-mutants-killed)` to the line. Reproduce: make mutation-gate", r.mutator)
		}
	}
	if timeouts+untestedPkg+notOwn+notests > 0 {
		fmt.Fprintf(w.stdout, "notice: mutation-gate: on added lines, %d mutants timed out (counted as killed); not judged: "+
			"%d mutants in Go packages without unit tests, %d Go files whose directory does not end in their package "+
			"name (gremlins cannot find their tests), %d files in workspaces without tests\n", timeouts, untestedPkg, notOwn, notests)
	}
	return bad, nil
}

// addedLines maps each file of sel to the lines the change adds to it, by number (from 1), with their text: the added
// lines of changes since base (every line of an untracked file) less one for each line of the same trimmed text the
// diff removes from the mutable source of the same package (API_DIR, the harness module, a workspace), so a renamed file or one split
// in two is not new. Lines removed from tests, generated code or nested modules excuse nothing.
func addedLines(w world, root, base string, l layout, sel []mutable) (map[string]map[int]string, error) {
	added := map[string]map[int]string{}
	pkgOf := map[string]string{}
	var paths []string
	for _, m := range sel {
		added[m.path] = map[int]string{}
		pkgOf[m.path] = m.pkg
		paths = append(paths, m.path)
	}
	if len(paths) == 0 { // no pathspec would mean every file
		return added, nil
	}
	nested, err := nestedModules(w, root, l) // before the literal pathspecs: it globs
	if err != nil {
		return nil, err
	}
	// The file names may hold [ ] $, which a pathspec would read as a pattern.
	w.environ = append(slices.Clip(w.environ), "GIT_LITERAL_PATHSPECS=1", "GIT_GLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0")
	diff, err := changes(w, root, base, paths)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, m := range sel {
		pkgs = append(pkgs, m.pkg)
	}
	slices.Sort(pkgs)
	gone, err := diffLines(w, root, []string{base}, slices.Compact(pkgs))
	if err != nil {
		return nil, err
	}
	removed, err := removedLines(root, l, nested, gone)
	if err != nil {
		return nil, err
	}
	for _, c := range diff {
		if !c.added || added[c.path] == nil {
			continue
		}
		if k := [2]string{pkgOf[c.path], strings.TrimSpace(c.text)}; removed[k] > 0 {
			removed[k]--
		} else {
			added[c.path][c.line] = c.text
		}
	}
	return added, nil
}

// removedLines counts the removed lines of gone by package and trimmed text, from the files whose names make them
// mutable source and that are not generated: on disk, or for a deleted file, in its removed lines. Each excuses one
// added line of the same text in that package, so one moved `if err != nil {` hides one copy.
func removedLines(root string, l layout, nested []string, gone []change) (map[[2]string]int, error) {
	byPath := map[string][]string{}
	for _, c := range gone {
		if !c.added {
			byPath[c.path] = append(byPath[c.path], c.text)
		}
	}
	removed := map[[2]string]int{}
	for f, lines := range byPath {
		pkg := mutablePkg(l, nested, f)
		if pkg == "" {
			continue
		}
		if pkg == l.get("API_DIR") {
			gen, err := generatedGo(root, f)
			if err != nil {
				return nil, err
			}
			if _, err := os.Lstat(filepath.Join(root, f)); errors.Is(err, fs.ErrNotExist) {
				gen = generatedHeader([]byte(strings.Join(lines, "\n")))
			}
			if gen {
				continue
			}
		}
		for _, t := range lines {
			removed[[2]string{pkg, strings.TrimSpace(t)}]++
		}
	}
	return removed, nil
}

// lineRanges joins the numbers of lines into [first, last] runs, in order.
func lineRanges(lines map[int]string) [][2]int {
	var r [][2]int
	for _, n := range slices.Sorted(maps.Keys(lines)) {
		if k := len(r) - 1; k >= 0 && r[k][1] == n-1 {
			r[k][1] = n
		} else {
			r = append(r, [2]int{n, n})
		}
	}
	return r
}

// untestedGoFiles is the set of Go files among the rows not covered on an added line whose package has no unit tests.
func untestedGoFiles(w world, root string, l layout, rows []mutantRow, added map[string]map[int]string) (map[string]bool, error) {
	api, prefix := l.get("API_DIR"), l.apiPrefix()
	var pkgs []string
	for _, r := range rows {
		if r.pkg != api || r.status != "nocoverage" {
			continue
		}
		if _, isAdded := added[r.file][r.line]; isAdded {
			pkgs = append(pkgs, "./"+filepath.Dir(strings.TrimPrefix(r.file, prefix)))
		}
	}
	untested := map[string]bool{}
	if len(pkgs) == 0 {
		return untested, nil
	}
	slices.Sort(pkgs)
	list, err := goPackageFiles(w, filepath.Join(root, api), slices.Compact(pkgs))
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		for _, f := range p.files {
			untested[prefix+filepath.ToSlash(filepath.Join(p.dir, f))] = !p.unitTested
		}
	}
	return untested, nil
}

// equivalentMutant reports whether the line says why its mutants cannot be killed.
func equivalentMutant(text string) bool {
	m := reasonRE.FindStringSubmatch(text)
	return m != nil && m[1] == "test-mutants-killed"
}
