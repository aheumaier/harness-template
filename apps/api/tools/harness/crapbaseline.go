package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The baseline of harness functions above CRAP crapMax that may keep their score until they change
// (crapBaselineFile, docs/adr/0052-harness-code-under-crap-and-mutation-gates.md), read by crap go --harness.

// crapBaselineRow is one function of crapBaselineFile: its line there, recorded score and name, and whether this
// run matched it.
type crapBaselineRow struct {
	line    int
	crap    float64
	file    string
	fn      string
	matched bool
}

// crapBaseline is crapBaselineFile's rows by the hash of the function's source (funcHash). It is nil outside
// --harness and never nil within it, even with no rows left.
type crapBaseline map[string]*crapBaselineRow

// crapHashRE is a row's hash column: what funcHash returns.
var crapHashRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// readCrapBaseline parses crapBaselineFile: `#` comments, blank lines and rows
// `<hash><TAB><crap><TAB><file><TAB><function>`. A malformed row, one at or below crapMax and a repeated hash are
// errors (exit 2).
func readCrapBaseline(root string) (crapBaseline, error) {
	f, err := os.Open(filepath.Join(root, crapBaselineFile))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := crapBaseline{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		if commentRE.MatchString(sc.Text()) {
			continue
		}
		h, r := parseCrapRow(sc.Text())
		if r == nil || b[h] != nil {
			return nil, fmt.Errorf("%s:%d: not a new <hash>\\t<crap above %d>\\t<file>\\t<function> row", crapBaselineFile, n, crapMax)
		}
		r.line = n
		b[h] = r
	}
	return b, sc.Err()
}

// parseCrapRow is the hash and row of one line of crapBaselineFile, or a nil row when the line is not one: four
// columns, a hash as funcHash writes it and a finite score above crapMax.
func parseCrapRow(line string) (string, *crapBaselineRow) {
	cols := strings.Split(line, "\t")
	if len(cols) != 4 || !crapHashRE.MatchString(cols[0]) {
		return "", nil
	}
	crap, err := strconv.ParseFloat(cols[1], 64)
	if err != nil || crap <= crapMax || math.IsInf(crap, 0) || math.IsNaN(crap) {
		return "", nil
	}
	return cols[0], &crapBaselineRow{crap: crap, file: cols[2], fn: cols[3]}
}

// judge prints s unless it is in generated code or at most the score it may have, and reports whether it printed
// it. Against a row, s counts as it prints (two decimals), so a row copied from a finding holds; against crapMax, as
// measured.
func (b crapBaseline) judge(w world, root string, s crapScore) (bool, error) {
	if gen, err := generatedGo(root, s.file); err != nil || gen {
		if gen && b != nil {
			return false, fmt.Errorf("%s: the harness has no generated code, so a generated-code header there would "+
				"exempt its functions: remove it (rule: code-crap)", s.file)
		}
		return false, err
	}
	row, err := b.match(root, s)
	if err != nil {
		return false, err
	}
	score, allowed := s.crap, float64(crapMax)
	if row != nil {
		score, _ = strconv.ParseFloat(strconv.FormatFloat(s.crap, 'f', 2, 64), 64)
		allowed = row.crap
	}
	if score <= allowed {
		return false, nil
	}
	s.printAt(w, allowed)
	return true, nil
}

// match is the row whose hash is that of s's function source, or nil. One row allows one function: a second
// function with the same source, or one its function column does not name, is an error (exit 2).
func (b crapBaseline) match(root string, s crapScore) (*crapBaselineRow, error) {
	if len(b) == 0 {
		return nil, nil
	}
	h, err := funcHash(root, s.file, s.line)
	if err != nil || b[h] == nil {
		return nil, err
	}
	r := b[h]
	if r.matched || r.fn != s.fn {
		return nil, fmt.Errorf("%s:%d: the row of %s also matches %s at %s:%d: a row allows the one function it names",
			crapBaselineFile, r.line, r.fn, s.fn, s.file, s.line)
	}
	r.matched = true
	return r, nil
}

// stale prints a finding for each row no function matched, and reports whether there was one.
func (b crapBaseline) stale(w world) bool {
	found := false
	for _, r := range slices.SortedFunc(maps.Values(b), func(x, y *crapBaselineRow) int { return x.line - y.line }) {
		if !r.matched {
			found = true
			printFinding(w.stdout, crapBaselineFile, r.line, "code-crap", "%s (%s) no longer matches a function above "+
				"CRAP %d. Changed, removed or brought to %d or less: delete the row (a changed function must score %d or less). "+
				"Unchanged here but scoring differently on another OS: keep the row and add the test that settles the "+
				"branch", r.fn, r.file, crapMax, crapMax, crapMax)
		}
	}
	return found
}

// funcHash is the first 12 hex digits of the SHA-256 of the source of the function declared at line of file (a
// path from root), from `func` to its closing brace (its doc comment left out).
func funcHash(root, file string, line int) (string, error) {
	src, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		return "", err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	for _, d := range f.Decls {
		if fset.Position(d.Pos()).Line == line {
			sum := sha256.Sum256(src[fset.Position(d.Pos()).Offset:fset.Position(d.End()).Offset])
			return hex.EncodeToString(sum[:])[:12], nil
		}
	}
	return "", fmt.Errorf("%s:%d: go-crap named a function where the file declares none", file, line)
}
