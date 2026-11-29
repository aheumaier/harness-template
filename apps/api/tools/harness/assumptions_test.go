package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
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
		{"text after the table is no row", append(slices.Clone(all), "", "| `nowhere.md` | a | b | c | d |"), nil, nil},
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
			"docs/harness/assumptions.md:3: the skill directory .claude/skills/bare has no SKILL.md: add it, or remove the directory and its row [harness-assumptions-listed]",
		}},
		{"a row for a file that is gone", append(slices.Clone(all), ledgerRow(".claude/agents/gone.md")), nil, []string{
			"docs/harness/assumptions.md:9: `.claude/agents/gone.md` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
		}},
		{"a row for a file out of scope, a directory and spec-kit's skill", append(slices.Clone(all),
			ledgerRow(".claude/settings.json"), ledgerRow(".claude/skills/drive-app"), ledgerRow(".claude/skills/speckit-plan/SKILL.md")), nil, []string{
			"docs/harness/assumptions.md:9: `.claude/settings.json` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			"docs/harness/assumptions.md:10: `.claude/skills/drive-app` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			"docs/harness/assumptions.md:11: `.claude/skills/speckit-plan/SKILL.md` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
		}},
		{"a hook in a directory named fixtures needs a row; a loop prompt planted by a fixture needs none", all, []string{
			".claude/hooks/fixtures/retry.sh", "scripts/harness/fixtures/x/files/0009-loop-prompt.md",
		}, []string{
			".claude/hooks/fixtures/retry.sh:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		}},
		{"a skill whose SKILL.md is gone keeps no row", append(slices.Clone(all), ledgerRow(".claude/skills/bare/SKILL.md")), []string{".claude/skills/bare/notes.md"}, []string{
			"docs/harness/assumptions.md:9: `.claude/skills/bare/SKILL.md` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			"docs/harness/assumptions.md:3: the skill directory .claude/skills/bare has no SKILL.md: add it, or remove the directory and its row [harness-assumptions-listed]",
		}},
		{"a row without its leading pipe is still in the table", append(slices.Clone(all), "`.claude/agents/gone.md` | a | b | c | d |"), nil, []string{
			"docs/harness/assumptions.md:9: a table line that does not start with `|`: start it with `|`, or put a blank line before it [harness-assumptions-listed]",
		}},
		{"a second row for a component", append(slices.Clone(all), ledgerRow(ledgerHook)), nil, []string{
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
			root := ledgerRepo(t, slices.Concat(ledgerHead, tt.rows), tt.extra...)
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
		{"a second table, as one hidden in a comment", map[string][]string{ledgerAgent: {"x"}, assumptionsFile: slices.Concat(
			[]string{"<!--"}, ledgerHead[2:], []string{ledgerRow(ledgerAgent), "-->", ""}, ledgerHead[2:])}, "a second table headed"},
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

func TestAssumptionsLinks(t *testing.T) {
	t.Parallel()
	ledger := append(slices.Clone(ledgerHead), ledgerRow(ledgerAgent))
	link := func(t *testing.T, root, target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a dangling link is no component, a link to a file is one", func(t *testing.T) {
		t.Parallel()
		root := linkRepo(t, map[string][]string{assumptionsFile: ledger, ".claude/hooks/real.sh": {"x"}})
		link(t, root, "/nonexistent/gone", ledgerAgent)
		link(t, root, "real.sh", ".claude/hooks/alias.sh")
		wantFindings(t, func(out io.Writer) (bool, error) { return assumptions(testWorld(t, out), root) }, []string{
			"docs/harness/assumptions.md:5: `" + ledgerAgent + "` is no agent, hook, skill or loop prompt that git knows: fix the path or drop the row [harness-assumptions-listed]",
			".claude/hooks/alias.sh:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
			".claude/hooks/real.sh:1: no row in docs/harness/assumptions.md: add one that names the model weakness it assumes and how to test its removal [harness-assumptions-listed]",
		})
	})
	for name, plant := range map[string]func(t *testing.T, root string){
		"a linked agents directory": func(t *testing.T, root string) {
			writeLines(t, root, "agentdefs/code-reviewer.md", "x")
			link(t, root, "../agentdefs", ".claude/agents")
		},
		"a linked ledger": func(t *testing.T, root string) {
			writeLines(t, root, ledgerAgent, "x")
			writeLines(t, root, "elsewhere.md", ledger...)
			link(t, root, "../../elsewhere.md", assumptionsFile)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := linkRepo(t, map[string][]string{ledgerHook: {"x"}, "docs/harness/keep": {"x"}, ".claude/keep": {"x"}})
			if name == "a linked agents directory" {
				writeLines(t, root, assumptionsFile, ledger...)
			}
			plant(t, root)
			var out bytes.Buffer
			if _, err := assumptions(testWorld(t, &out), root); err == nil {
				t.Fatalf("got no error and output %q, want a fail-closed error", out.String())
			}
		})
	}
}
