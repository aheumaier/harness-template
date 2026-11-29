package main

// assumptions (harness-assumptions-listed, ADR 0046): docs/harness/assumptions.md is the ledger of what each
// agent-facing harness component assumes the model cannot do alone. Components are the git-known files under
// .claude/agents/ and .claude/hooks/, each skill directory under .claude/skills/ (named by its SKILL.md;
// spec-kit's vendored speckit-* skills are not ours) and every *-loop-prompt.md. The ledger's table has one row
// per component, whose first cell is the component's repo path in a code span, and no row for anything else.
// The table ends at the first blank line. The sensor cannot judge what a cell says, only that it says
// something. Run from `make assumptions` (make check). Fails closed (exit 2) when the ledger is missing or no
// regular file, its table is missing or there are two, a component directory is a link, or git knows no component.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	assumptionsRule = "harness-assumptions-listed"
	assumptionsFile = "docs/harness/assumptions.md"
	skillsDir       = ".claude/skills/"
)

var (
	assumptionColumns = []string{"Component", "Assumes", "Evidence", "Last tested", "Removal test"}
	// assumptionDirs hold one component per file, or per directory under skillsDir.
	assumptionDirs = []string{".claude/agents", ".claude/hooks", strings.TrimSuffix(skillsDir, "/")}
	// assumptionScope are git pathspecs, in which `*` also matches `/`: the directories whole, every loop prompt,
	// without spec-kit's skills (as mdSpec in checklinks.go) and the fixtures' planted files.
	assumptionScope  = append(slices.Clone(assumptionDirs), "*-loop-prompt.md", ":!:"+skillsDir+"speckit-*", ":!:"+fixturesDir+"/*")
	assumptionPathRE = regexp.MustCompile("^`([^`]+)`$")
)

func init() {
	commands.register(rootSensor("assumptions", assumptionsRule+": a ledger row per agent, hook, skill and loop prompt (make assumptions)", assumptions))
}

// assumptions prints one line per finding to stdout and reports whether there was any. root is the repo.
func assumptions(w world, root string) (bool, error) {
	known, err := assumptionFiles(w, root)
	if err != nil {
		return false, err
	}
	components := assumptionComponents(known)
	if len(components) == 0 {
		return false, fmt.Errorf("no git-known agent, hook, skill or loop prompt (%s): update assumptionScope in assumptions.go", strings.Join(assumptionScope, ", "))
	}
	ledger := filepath.Join(root, assumptionsFile)
	if fi, err := os.Lstat(ledger); err != nil {
		return false, err
	} else if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%s is no regular file", assumptionsFile)
	}
	src, err := os.ReadFile(ledger)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(src), "\n")
	isHeader := func(l string) bool { return isTableRow(l) && slices.Equal(tableCells(l), assumptionColumns) }
	header := slices.IndexFunc(lines, isHeader)
	if header < 0 || header+1 == len(lines) || !tableSepRE.MatchString(strings.TrimSpace(lines[header+1])) {
		return false, fmt.Errorf("%s has no table headed | %s |", assumptionsFile, strings.Join(assumptionColumns, " | "))
	}
	if again := slices.IndexFunc(lines[header+1:], isHeader); again >= 0 {
		// Also a table in a comment or a code fence, which would otherwise be checked in place of the one a reader sees.
		return false, fmt.Errorf("%s:%d: a second table headed | %s |: keep one", assumptionsFile, header+again+2, strings.Join(assumptionColumns, " | "))
	}
	bad := false
	report := func(file string, line int, format string, a ...any) {
		bad = true
		printFinding(w.stdout, file, line, assumptionsRule, format, a...)
	}
	rows := map[string]int{} // component → line of its first row
	for i := header + 2; i < len(lines) && strings.TrimSpace(lines[i]) != ""; i++ {
		cells, n := tableCells(lines[i]), i+1
		if !isTableRow(lines[i]) {
			report(assumptionsFile, n, "a table line that does not start with `|`: start it with `|`, or put a blank line before it")
			continue
		}
		if len(cells) != len(assumptionColumns) {
			report(assumptionsFile, n, "%d cells, want %d (%s)", len(cells), len(assumptionColumns), strings.Join(assumptionColumns, ", "))
			continue
		}
		m := assumptionPathRE.FindStringSubmatch(cells[0])
		switch {
		case m == nil:
			report(assumptionsFile, n, "the Component cell must be the component's repo path in one code span, as in `.claude/hooks/stop-gate.sh`")
			continue
		case !slices.Contains(components, m[1]) || !slices.Contains(known, m[1]):
			report(assumptionsFile, n, "`%s` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row", m[1])
		case rows[m[1]] != 0:
			report(assumptionsFile, n, "a second row for `%s` (the first is on line %d): keep one", m[1], rows[m[1]])
		default:
			rows[m[1]] = n
		}
		for j, c := range cells[1:] {
			if c == "" {
				report(assumptionsFile, n, "the %s cell is empty: write what is known, or `never` or `none recorded`", assumptionColumns[j+1])
			}
		}
	}
	for _, c := range components {
		switch {
		case !slices.Contains(known, c):
			report(assumptionsFile, header+1, "the skill directory %s has no SKILL.md: add it, or remove the directory and its row", path.Dir(c))
		case rows[c] == 0:
			report(c, 1, "no row in %s: add one that names the model weakness it assumes and how to test its removal", assumptionsFile)
		}
	}
	return bad, nil
}

func isTableRow(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// assumptionFiles lists the git-known regular files in assumptionScope, in path order. A link counts when it
// leads to a file; a component directory that is itself a link hides its files from git, so that is an error.
func assumptionFiles(w world, root string) ([]string, error) {
	listed, err := w.gitKnown(root, assumptionScope...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range listed {
		if slices.Contains(assumptionDirs, f) {
			return nil, fmt.Errorf("%s is a file or a link, not a directory: git cannot list the components in it", f)
		}
		if fi, err := os.Stat(filepath.Join(root, f)); err == nil && fi.Mode().IsRegular() {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return files, nil
}

// assumptionComponents maps files (sorted) to the components: each file, but a skill's files as its SKILL.md.
func assumptionComponents(files []string) []string {
	var components []string
	for _, f := range files {
		if rest, ok := strings.CutPrefix(f, skillsDir); ok {
			if name, _, nested := strings.Cut(rest, "/"); nested {
				f = skillsDir + name + "/SKILL.md"
			}
		}
		components = append(components, f)
	}
	slices.Sort(components)
	return slices.Compact(components)
}
