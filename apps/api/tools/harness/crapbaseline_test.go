package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// harness crap go --harness: the harness's own code under the CRAP gate, with its baseline (ADR 0052).

// crapHarnessFake is crapFake with a harness module (Kept on line 3, Rose on 5, New on 7 of main.go, and its
// test), its coverage profile, a baseline with Kept, Rose and a function no longer there, and a report that scores
// the three functions.
func crapHarnessFake(t *testing.T) (root, report string, env []string) {
	t.Helper()
	root, report, env = crapFake(t)
	writeLines(t, root, "apps/api/tools/harness/go.mod", "module example.com/h", "", "go 1.24")
	writeLines(t, root, "apps/api/tools/harness/main.go", "package main", "", "func Kept() {}", "", "func Rose() {}", "", "func New() {}")
	writeLines(t, root, "apps/api/tools/harness/main_test.go", "package main")
	writeLines(t, root, ".cache/coverage/harness.out", "mode: set")
	writeLines(t, root, crapBaselineFile, "# comment", "",
		mainHash(t, root, 3)+"\t20.50\tmain.go\tKept",
		mainHash(t, root, 5)+"\t15\tmain.go\tRose",
		"0123456789ab\t12\told.go\tGone")
	writeLines(t, report, "", `{"entries":[`+strings.Join([]string{
		goCrapEntry("main.go", "Kept", 3, 20.504, 4, 10),
		goCrapEntry("main.go", "Rose", 5, 15.01, 4, 10),
		goCrapEntry("main.go", "New", 7, 11, 4, 10),
	}, ",")+`]}`)
	return root, report, env
}

// mainHash is funcHash of the function at line of crapHarnessFake's main.go.
func mainHash(t *testing.T, root string, line int) string {
	t.Helper()
	h, err := funcHash(root, "apps/api/tools/harness/main.go", line)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCrapGoHarness(t *testing.T) {
	t.Parallel()
	root, report, env := crapHarnessFake(t)
	out := runCrap(t, root, env, 1, []string{
		"apps/api/tools/harness/main.go:5: Rose has CRAP 15.01 (complexity 4, coverage 10%, at most 15): split",
		"apps/api/tools/harness/main.go:7: New has CRAP 11.00 (complexity 4, coverage 10%, at most 10): split",
		"scripts/harness/crap-baseline.txt:5: Gone (old.go) no longer matches a function above CRAP 10. Changed, removed or brought to 10 or less: delete the row (a changed function must score 10 or less). Unchanged here but scoring differently on another OS: keep the row and add the test that settles the branch [code-crap]",
	}, "go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")
	if strings.Contains(out, "Kept") {
		t.Errorf("a baselined function at its score (to two decimals) failed:\n%s", out)
	}

	// Editing a baselined function changes its hash: it must then score 10 or less, and its row is stale.
	writeLines(t, root, "apps/api/tools/harness/main.go", "package main", "", "func Kept() { _ = 1 }", "", "func Rose() {}", "", "func New() {}")
	runCrap(t, root, env, 1, []string{
		"main.go:3: Kept has CRAP 20.50 (complexity 4, coverage 10%, at most 10)",
		"crap-baseline.txt:3: Kept (main.go) no longer matches",
	}, "go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")

	// A baselined function brought to exactly 10, unchanged, passes the limit, so its row is stale.
	writeLines(t, root, "apps/api/tools/harness/main.go", "package main", "", "func Kept() {}", "", "func Rose() {}", "", "func New() {}")
	writeLines(t, report, "", `{"entries":[`+goCrapEntry("main.go", "Kept", 3, 10, 4, 50)+`]}`)
	out = runCrap(t, root, env, 1, []string{"crap-baseline.txt:3: Kept (main.go) no longer matches"},
		"go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")
	if strings.Contains(out, "Kept has") {
		t.Errorf("a function at exactly 10 failed the limit:\n%s", out)
	}
}

func TestFuncHash(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hash := func(lines ...string) string {
		t.Helper()
		writeLines(t, root, "a.go", lines...)
		h, err := funcHash(root, "a.go", len(lines))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	// sha256 of exactly `func Kept() {}`: the rows of crap-baseline.txt were measured with this definition.
	if h := hash("package main", "", "func Kept() {}"); h != "4d1148829585" {
		t.Errorf("hash = %s, want 4d1148829585", h)
	}
	if h := hash("package main", "// Kept is documented.", "func Kept() {}"); h != "4d1148829585" {
		t.Errorf("a doc comment changed the hash to %s", h)
	}
	if h := hash("package main", "", "func Kept() { _ = 1 }"); h == "4d1148829585" {
		t.Error("an edited body kept the hash")
	}
}

// Stale rows print in file order, not in the baseline map's: with six, a random order passes once in 720 runs.
func TestCrapGoHarnessStaleOrder(t *testing.T) {
	t.Parallel()
	// Twenty rows: Go iterates a map of up to eight as its insertion order turned at a random start, so with six a
	// sort that never reorders printed file order often enough for gremlins to see the mutant survive.
	root, _, env := crapHarnessFake(t)
	var rows, want []string
	for i := range 20 {
		rows = append(rows, fmt.Sprintf("0123456789%02x\t12\told.go\tGone%d", i, i))
		want = append(want, fmt.Sprintf("crap-baseline.txt:%d: Gone%d (old.go)", i+1, i))
	}
	writeLines(t, root, crapBaselineFile, rows...)
	out := runCrap(t, root, ownReport(t, env, `{"entries":[]}`), 1, want,
		"go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")
	at := -1
	for _, w := range want {
		i := strings.Index(out, w)
		if i < at {
			t.Fatalf("stale rows out of file order:\n%s", out)
		}
		at = i
	}
}

// A row allows the one function it names, once, at the score as printed (13.125 prints as 13.12).
func TestCrapGoHarnessRowMatch(t *testing.T) {
	t.Parallel()
	args := []string{"go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./..."}
	entry := func(file string, crap float64) string { return goCrapEntry(file, "Kept", 3, crap, 7, 50) }
	row := func(root, crap, fn string) string { return mainHash(t, root, 3) + "\t" + crap + "\tmain.go\t" + fn }

	root, _, env := crapHarnessFake(t)
	writeLines(t, root, crapBaselineFile, row(root, "13.12", "Kept"))
	runCrap(t, root, ownReport(t, env, `{"entries":[`+entry("main.go", 13.125)+`]}`), 0, nil, args...)

	root, _, env = crapHarnessFake(t)
	writeLines(t, root, crapBaselineFile, row(root, "20", "Other"))
	runCrap(t, root, ownReport(t, env, `{"entries":[`+entry("main.go", 13)+`]}`), 2,
		[]string{"crap-baseline.txt:1: the row of Other also matches Kept at apps/api/tools/harness/main.go:3"}, args...)

	// The same source in a second file hashes the same: the row covers the first only.
	root, _, env = crapHarnessFake(t)
	writeLines(t, root, "apps/api/tools/harness/copy.go", "package main", "", "func Kept() {}")
	writeLines(t, root, crapBaselineFile, row(root, "20", "Kept"))
	runCrap(t, root, ownReport(t, env, `{"entries":[`+entry("main.go", 13)+","+entry("copy.go", 13)+`]}`), 2,
		[]string{"crap-baseline.txt:1: the row of Kept also matches Kept at apps/api/tools/harness/copy.go:3"}, args...)
}

func TestCrapGoHarnessFailsClosed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		baseline []string
		report   string
		want     string
	}{
		"three columns":    {[]string{"0123456789ab\t12\tKept"}, "", "crap-baseline.txt:1: not a new <hash>\\t<crap above 10>\\t<file>\\t<function> row"},
		"not a number":     {[]string{"0123456789ab\tmany\tmain.go\tKept"}, "", "crap-baseline.txt:1: not a new"},
		"at the threshold": {[]string{"0123456789ab\t10\tmain.go\tKept"}, "", "crap-baseline.txt:1: not a new"},
		"infinite":         {[]string{"0123456789ab\tInf\tmain.go\tKept"}, "", "crap-baseline.txt:1: not a new"},
		"not a score":      {[]string{"0123456789ab\tNaN\tmain.go\tKept"}, "", "crap-baseline.txt:1: not a new"},
		"not a hash":       {[]string{"0123456789AB\t12\tmain.go\tKept"}, "", "crap-baseline.txt:1: not a new"},
		"repeated":         {[]string{"0123456789ab\t12\tmain.go\tKept", "0123456789ab\t13\tmain.go\tRose"}, "", "crap-baseline.txt:2: not a new"},
		"no function there": {nil, `{"entries":[{"file":"main.go","function":"Kept","line":2,"crap":20,"cyclomatic":4,"coverage":10}]}`,
			"main.go:2: go-crap named a function where the file declares none"},
		"unparseable source": {nil, `{"entries":[{"file":"broken.go","function":"F","line":1,"crap":20,"cyclomatic":4,"coverage":10}]}`, "broken.go:3:12: expected '}'"},
		"generated header": {nil, `{"entries":[{"file":"gen.go","function":"G","line":3,"crap":20,"cyclomatic":4,"coverage":10}]}`,
			"apps/api/tools/harness/gen.go: the harness has no generated code"},
		"generated header, no rows": {[]string{"# no rows"}, `{"entries":[{"file":"gen.go","function":"G","line":3,"crap":20,"cyclomatic":4,"coverage":10}]}`,
			"apps/api/tools/harness/gen.go: the harness has no generated code"},
		"line too long": {[]string{strings.Repeat("x", 70000)}, "", "token too long"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, _, env := crapHarnessFake(t)
			writeLines(t, root, "apps/api/tools/harness/broken.go", "package main", "", "func F() {")
			writeLines(t, root, "apps/api/tools/harness/gen.go", "// Code generated by hand. DO NOT EDIT.", "package main", "func G() {}")
			if c.baseline != nil {
				writeLines(t, root, crapBaselineFile, c.baseline...)
			}
			if c.report != "" {
				env = ownReport(t, env, c.report)
			}
			runCrap(t, root, env, 2, []string{c.want}, "go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")
		})
	}
	root, _, env := crapHarnessFake(t)
	if err := os.Remove(filepath.Join(root, crapBaselineFile)); err != nil {
		t.Fatal(err)
	}
	runCrap(t, root, env, 2, []string{"crap-baseline.txt: no such file"}, "go", "--harness", "<root>", "<root>/.cache/coverage/harness.out", "./...")
}
