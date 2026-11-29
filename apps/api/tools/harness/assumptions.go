package main

// assumptions (harness-assumptions-listed, ADR 0046): docs/harness/assumptions.md is the ledger of what each
// agent-facing harness component assumes the model cannot do alone. Components are the git-known files under
// .claude/agents/ and .claude/hooks/, each skill directory under .claude/skills/ (named by its SKILL.md;
// spec-kit's vendored speckit-* skills are not ours) and every *-loop-prompt.md. The ledger's table has one row
// per component, whose first cell is the component's repo path in a code span, and no row for anything else.
// The sensor cannot judge what a cell says, only that it says something. Run from `make assumptions` (make
// check). Fails closed (exit 2) when the ledger or its table is missing, or git knows no component.

import (
	"fmt"
	"os"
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
	// assumptionScope are git pathspecs, in which `*` also matches `/`.
	assumptionScope  = []string{".claude/agents/*", ".claude/hooks/*", skillsDir + "*", "*-loop-prompt.md"}
	assumptionPathRE = regexp.MustCompile("^`([^`]+)`$")
)

func init() {
	commands.register(rootSensor("assumptions", assumptionsRule+": a ledger row per agent, hook, skill and loop prompt (make assumptions)", assumptions))
}

// assumptions prints one line per finding to stdout and reports whether there was any. root is the repo.
func assumptions(w world, root string) (bool, error) {
	components, err := assumptionComponents(w, root)
	if err != nil {
		return false, err
	}
	if len(components) == 0 {
		return false, fmt.Errorf("no git-known agent, hook, skill or loop prompt (%s): update assumptionScope in assumptions.go", strings.Join(assumptionScope, ", "))
	}
	src, err := os.ReadFile(filepath.Join(root, assumptionsFile))
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(src), "\n")
	header := slices.IndexFunc(lines, func(l string) bool { return isTableRow(l) && slices.Equal(tableCells(l), assumptionColumns) })
	if header < 0 || header+1 == len(lines) || !tableSepRE.MatchString(strings.TrimSpace(lines[header+1])) {
		return false, fmt.Errorf("%s has no table headed | %s |", assumptionsFile, strings.Join(assumptionColumns, " | "))
	}
	bad := false
	report := func(file string, line int, format string, a ...any) {
		bad = true
		printFinding(w.stdout, file, line, assumptionsRule, format, a...)
	}
	rows := map[string]int{} // component → line of its first row
	for i := header + 2; i < len(lines) && isTableRow(lines[i]); i++ {
		cells, n := tableCells(lines[i]), i+1
		if len(cells) != len(assumptionColumns) {
			report(assumptionsFile, n, "%d cells, want %d (%s)", len(cells), len(assumptionColumns), strings.Join(assumptionColumns, ", "))
			continue
		}
		m := assumptionPathRE.FindStringSubmatch(cells[0])
		switch {
		case m == nil:
			report(assumptionsFile, n, "the Component cell must be the component's repo path in one code span, as in `.claude/hooks/stop-gate.sh`")
			continue
		case !slices.Contains(components, m[1]):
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
		if rows[c] == 0 {
			report(c, 1, "no row in %s: add one that names the model weakness it assumes and how to test its removal", assumptionsFile)
		}
	}
	return bad, nil
}

func isTableRow(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// assumptionComponents lists the components in path order: each git-known file in assumptionScope, a skill's
// files as its SKILL.md, without spec-kit's skills.
func assumptionComponents(w world, root string) ([]string, error) {
	files, err := w.gitFiles(root, assumptionScope...)
	if err != nil {
		return nil, err
	}
	var components []string
	for _, f := range files {
		if rest, ok := strings.CutPrefix(f, skillsDir); ok {
			name, _, nested := strings.Cut(rest, "/")
			if strings.HasPrefix(name, "speckit-") {
				continue
			}
			if nested {
				f = skillsDir + name + "/SKILL.md"
			}
		}
		components = append(components, f)
	}
	slices.Sort(components)
	return slices.Compact(components), nil
}
