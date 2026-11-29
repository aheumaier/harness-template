package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

const (
	ledgerAgent  = ".claude/agents/code-reviewer.md"
	ledgerHook   = ".claude/hooks/stop-gate.sh"
	ledgerSkill  = ".claude/skills/drive-app/SKILL.md"
	ledgerPrompt = "docs/exec-plans/active/0002-loop-prompt.md"
)

var ledgerHead = []string{
	"# Assumptions", "",
	"| Component | Assumes | Evidence | Last tested | Removal test |",
	"|-----------|---------|----------|-------------|--------------|",
}

// ledgerRow is a well-formed row for the component at path.
func ledgerRow(path string) string {
	return "| `" + path + "` | misses bugs | ADR 0019 | never | drop it, run the evals |"
}

// ledgerRepo is a repo with one agent, hook, skill and loop prompt, spec-kit's vendored skill, and extra.
func ledgerRepo(t *testing.T, ledger []string, extra ...string) string {
	t.Helper()
	files := map[string][]string{
		assumptionsFile: ledger, ledgerAgent: {"x"}, ledgerHook: {"x"}, ledgerSkill: {"x"}, ledgerPrompt: {"x"},
		".claude/skills/speckit-plan/SKILL.md": {"x"}, ".claude/settings.json": {"{}"},
	}
	for _, p := range extra {
		files[p] = []string{"x"}
	}
	return linkRepo(t, files)
}

func TestAssumptions(t *testing.T) {
	t.Parallel()
	all := []string{ledgerRow(ledgerAgent), ledgerRow(ledgerHook), ledgerRow(ledgerSkill), ledgerRow(ledgerPrompt)}
	tests := []struct {
		name  string
		rows  []string
		extra []string // more files in the repo
		want  []string // output lines; none means the check passes
	}{
		{"a row per component; spec-kit's skills and settings.json need none", all, nil, nil},
		{"text after the table is no row", append(append([]string{}, all...), "", "| `nowhere.md` | a | b | c | d |"), nil, nil},
		{"a component without a row", all[1:], nil, []string{
			ledgerAgent + ":1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		}},
		{"a new hook, a nested agent and a new loop prompt each need a row", all, []string{
			".claude/hooks/lib.sh", ".claude/agents/team/lead.md", "docs/exec-plans/completed/0009-loop-prompt.md",
		}, []string{
			".claude/agents/team/lead.md:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
			".claude/hooks/lib.sh:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
			"docs/exec-plans/completed/0009-loop-prompt.md:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		}},
		{"a skill is one component, whatever files it holds", all, []string{
			".claude/skills/drive-app/scripts/run.sh", ".claude/skills/bare/notes.md",
		}, []string{
			".claude/skills/bare/SKILL.md:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		}},
		{"a row for a file that is gone", append(append([]string{}, all...), ledgerRow(".claude/agents/gone.md")), nil, []string{
			"docs/harness/assumptions.md:9: `.claude/agents/gone.md` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
		}},
		{"a row for a file out of scope, a directory and spec-kit's skill", append(append([]string{}, all...),
			ledgerRow(".claude/settings.json"), ledgerRow(".claude/skills/drive-app"), ledgerRow(".claude/skills/speckit-plan/SKILL.md")), nil, []string{
			"docs/harness/assumptions.md:9: `.claude/settings.json` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			"docs/harness/assumptions.md:10: `.claude/skills/drive-app` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			"docs/harness/assumptions.md:11: `.claude/skills/speckit-plan/SKILL.md` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
		}},
		{"a second row for a component", append(append([]string{}, all...), ledgerRow(ledgerHook)), nil, []string{
			"docs/harness/assumptions.md:9: a second row for `.claude/hooks/stop-gate.sh` (the first is on line 6): keep one [harness-assumptions-listed]",
		}},
		{"a component cell that is no code span, an empty cell and a short row", []string{
			"| " + ledgerAgent + " | a | b | c | d |",
			"| `" + ledgerHook + "` |  | b | c | |",
			"| `" + ledgerSkill + "` | a | b | c |",
			ledgerRow(ledgerPrompt),
		}, nil, []string{
			"docs/harness/assumptions.md:5: the Component cell must be the component's repo path in one code span, as in `.claude/hooks/stop-gate.sh` [harness-assumptions-listed]",
			"docs/harness/assumptions.md:6: the Assumes cell is empty: write what is known, or `never` or `none recorded` [harness-assumptions-listed]",
			"docs/harness/assumptions.md:6: the Removal test cell is empty: write what is known, or `never` or `none recorded` [harness-assumptions-listed]",
			"docs/harness/assumptions.md:7: 4 cells, want 5 (Component, Assumes, Evidence, Last tested, Removal test) [harness-assumptions-listed]",
			ledgerAgent + ":1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
			ledgerSkill + ":1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := ledgerRepo(t, append(append([]string{}, ledgerHead...), tt.rows...), tt.extra...)
			wantFindings(t, func(out io.Writer) (bool, error) { return assumptions(testWorld(t, out), root) }, tt.want)
		})
	}
}

func TestAssumptionsFailsClosed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string][]string
		want  string
	}{
		{"no ledger", map[string][]string{ledgerAgent: {"x"}}, assumptionsFile},
		{"no table header", map[string][]string{ledgerAgent: {"x"}, assumptionsFile: {"# Assumptions", ledgerRow(ledgerAgent)}}, "has no table headed"},
		{"a header without its separator line", map[string][]string{ledgerAgent: {"x"}, assumptionsFile: {ledgerHead[2], ledgerRow(ledgerAgent)}}, "has no table headed"},
		{"no component at all", map[string][]string{assumptionsFile: ledgerHead, ".claude/skills/speckit-plan/SKILL.md": {"x"}}, "no git-known agent, hook, skill or loop prompt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			if _, err := assumptions(testWorld(t, &out), linkRepo(t, tt.files)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got error %v and output %q, want an error holding %q", err, out.String(), tt.want)
			}
		})
	}
}
