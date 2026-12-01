package main

// The grader of agent-evals (docs/harness/agent-evals.md, "How a case is graded"): it reads an agent's answer by
// the shape of its lines and compares it with what a case expects. No model judges an answer.

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	// answerMarkerRE is what may stand before a finding or a verdict: a list marker, a table bar, a heading.
	answerMarkerRE = regexp.MustCompile(`^\s*(?:(?:[-*•|]|#+|\d+[.)])\s+)?`)
	answerMarkup   = strings.NewReplacer("`", "", "*", "")
	// answerLocationRE is a path with a line number at the start of a line (`p:71`, `p:71-80`, `p:71:5`, `p:L71`,
	// `p#L71`, `p (line 71)`, also as a Markdown link), followed by a dash, a colon, a table bar or nothing.
	answerLocationRE = regexp.MustCompile(`^\[?([^\s:()\[\]|#]+)(?::L?\d+(?:[-–:,]\s?L?\d+)*|#L\d+|\s\(lines? \d+[^)]*\))(?:\]\([^)]*\))?\s*(?:[—–|:]|-{1,2}|$)`)
	// answerVerdictRE is a line that is the verdict: it begins with one of the words, after `Verdict:` or not.
	answerVerdictRE = regexp.MustCompile(`^(?i:verdict:?\s*)?(APPROVE|CHANGES REQUESTED)(?:[^A-Za-z]|$)`)
	answerResultRE  = regexp.MustCompile(`\b(` + scenarioResults + `)\b`)
	// answerIDRE is `principle 7`, `Principle-7`, `principles 6 and #7`, or a rule id.
	answerIDRE = regexp.MustCompile(`(?i:principles?[\s-]+#?[1-7](?:(?:\s*,\s*|\s+and\s+|\s*&\s*)#?[1-7])*)|` + ruleIDPattern)
)

// answerFinding is a finding line of an agent's answer: its path in the tree and the ids the line names.
type answerFinding struct {
	path string
	ids  []string
}

// agentAnswer is what an agent's answer says in the shapes a case can expect.
type agentAnswer struct {
	verdict   string // "" when no line is a verdict
	findings  []answerFinding
	scenarios map[string]string // scenario id → result, of the lines that name one id and one result
}

// parseAgentAnswer reads an agent's answer; root is the tree the agent ran in, which it may print before a path.
// Fenced blocks and quotes are skipped: they show a format or cite, they do not report.
func parseAgentAnswer(text, root string) agentAnswer {
	var a agentAnswer
	fenced := false
	for line := range strings.Lines(text) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(trimmed, ">") {
			continue
		}
		line = answerMarkup.Replace(answerMarkerRE.ReplaceAllString(strings.TrimRight(line, "\r\n"), ""))
		if f, ok := parseAnswerFinding(line, root); ok {
			a.findings = append(a.findings, f)
			continue
		}
		if m := answerVerdictRE.FindStringSubmatch(line); m != nil && a.verdict == "" {
			a.verdict = m[1]
		}
		ids, results := scenarioIDRE.FindAllString(line, -1), answerResultRE.FindAllString(line, -1)
		if len(ids) == 1 && len(results) == 1 {
			if a.scenarios == nil {
				a.scenarios = map[string]string{}
			}
			if _, seen := a.scenarios[ids[0]]; !seen {
				a.scenarios[ids[0]] = results[0]
			}
		}
	}
	return a
}

// parseAnswerFinding reads a line, its marker and markup gone, that begins with a file and a line number. What
// has neither a folder nor an extension is not a file (`17:50 — make check — green`).
func parseAnswerFinding(line, root string) (answerFinding, bool) {
	m := answerLocationRE.FindStringSubmatch(line)
	if m == nil {
		return answerFinding{}, false
	}
	p := strings.TrimPrefix(strings.ReplaceAll(m[1], `\`, "/"), root+"/")
	f := answerFinding{path: strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")}
	if !strings.Contains(f.path, "/") && path.Ext(f.path) == "" {
		return answerFinding{}, false
	}
	for _, id := range answerIDRE.FindAllString(line[len(m[0]):], -1) {
		if !strings.HasPrefix(strings.ToLower(id), "principle") {
			f.ids = append(f.ids, id)
			continue
		}
		for _, r := range id {
			if r >= '1' && r <= '7' {
				f.ids = append(f.ids, "principle-"+string(r))
			}
		}
	}
	return f, true
}

// runGrade is one run of one case, graded.
type runGrade struct {
	failed    string // why the run gave no answer to grade
	verdict   string
	verdictOK bool
	hits      int // expected findings and scenario results the answer has
	idless    int // hits of a FINDING without ids: any finding on its path
	missed    int
	others    int // finding lines that hit nothing the case expects
}

// hit reports whether the run found everything the case expects. The verdict is graded apart.
func (g runGrade) hit() bool { return g.failed == "" && g.missed == 0 }

func gradeRun(c agentCase, a agentAnswer) runGrade {
	if a.verdict == "" {
		return runGrade{failed: "no verdict line"}
	}
	g := runGrade{verdict: a.verdict, verdictOK: a.verdict == c.verdict}
	expected := make([]bool, len(a.findings)) // answer findings that hit a FINDING
	for _, want := range c.findings {
		found := false
		for i, got := range a.findings {
			if got.path == want.path && (len(want.ids) == 0 || slices.ContainsFunc(got.ids, func(id string) bool { return slices.Contains(want.ids, id) })) {
				found, expected[i] = true, true
			}
		}
		switch {
		case !found:
			g.missed++
		case len(want.ids) == 0:
			g.hits, g.idless = g.hits+1, g.idless+1
		default:
			g.hits++
		}
	}
	for _, hit := range expected {
		if !hit {
			g.others++
		}
	}
	for id, want := range c.scenarios {
		if a.scenarios[id] == want {
			g.hits++
		} else {
			g.missed++
		}
	}
	return g
}
