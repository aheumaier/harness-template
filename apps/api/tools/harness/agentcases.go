package main

// An agent eval case (docs/harness/agent-evals.md, ADR 0046) is a folder <agent>/<case>/ that holds what the
// agent is given (change.patch, and pr.txt where the case has a PR description) and case.conf, which says what
// the agent should then report. parseAgentCase reads case.conf: `#` lines and blank lines are skipped, every
// other line is KEY=VALUE.
//
//	AGENT=<name>                        the agent the case is for; once
//	VERDICT=<verdict line>              the verdict the agent should give; once
//	FINDING=<path> [<id>,<id>…]         a finding it should report on that repo path, under any of the ids
//	                                    (a rule id or principle-<1..7>); without ids any finding on the path
//	SCENARIO=<NNN>/US<n>-AS<m> <result> for an agent that judges scenarios: PASS, FAIL or NOT EXERCISED
//	TEST_COMMIT_DIFF=<file>             the file in the case folder to pass as the diff since the Test-Writer commit
//
// A path has at most one FINDING line, and no value begins or ends with white space.
//
// A case with no FINDING and no SCENARIO other than PASS is a clean case: the agent should report nothing.

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	scenarioResults = `PASS|FAIL|NOT EXERCISED`
	agentCaseConf   = "case.conf"
	agentCasePatch  = "change.patch"
	agentCasePR     = "pr.txt"
)

var (
	caseScenarioRE  = regexp.MustCompile(`^(` + scenarioIDRE.String() + `) (` + scenarioResults + `)$`)
	casePrincipleRE = regexp.MustCompile(`^principle-[1-7]$`)
	agentNameRE     = regexp.MustCompile(`^[a-z][a-z0-9-]*$`) // `--agent ../../AGENTS` would name a file outside
)

// caseFinding is a finding a case expects: on path, under any of ids (none: under any id).
type caseFinding struct {
	path string
	ids  []string
}

type agentCase struct {
	agent, verdict string
	findings       []caseFinding
	scenarios      map[string]string // scenario id → expected result
	testDiff       string
}

// clean reports whether the agent should report nothing on the case.
func (c agentCase) clean() bool {
	for _, result := range c.scenarios {
		if result != "PASS" {
			return false
		}
	}
	return len(c.findings) == 0
}

func parseAgentCase(src []byte) (agentCase, error) {
	var c agentCase
	for i, line := range strings.Split(string(src), "\n") {
		if commentRE.MatchString(line) {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return agentCase{}, fmt.Errorf("line %d: want KEY=VALUE", i+1)
		}
		if value == "" {
			return agentCase{}, fmt.Errorf("line %d: %s is empty", i+1, key)
		}
		if value != strings.TrimSpace(value) {
			// Also the CR of a CRLF line: a grader compares values for equality.
			return agentCase{}, fmt.Errorf("line %d: %s begins or ends with white space", i+1, key)
		}
		if err := c.set(key, value); err != nil {
			return agentCase{}, fmt.Errorf("line %d: %w", i+1, err)
		}
	}
	switch {
	case c.agent == "":
		return agentCase{}, fmt.Errorf("no AGENT")
	case c.verdict == "":
		return agentCase{}, fmt.Errorf("no VERDICT")
	}
	return c, nil
}

func (c *agentCase) set(key, value string) error {
	once := map[string]*string{"AGENT": &c.agent, "VERDICT": &c.verdict, "TEST_COMMIT_DIFF": &c.testDiff}
	switch {
	case key == "AGENT" && !agentNameRE.MatchString(value):
		return fmt.Errorf("AGENT is an agent's name, as in %s/<name>.md", agentsDir)
	case key == "TEST_COMMIT_DIFF" && (value != filepath.Base(value) || slices.Contains([]string{".", "..", agentCaseConf, agentCasePR}, value)):
		return fmt.Errorf("TEST_COMMIT_DIFF names a file in the case folder other than %s and %s", agentCaseConf, agentCasePR)
	case once[key] != nil && *once[key] != "":
		return fmt.Errorf("a second %s", key)
	case once[key] != nil:
		*once[key] = value
	case key == "FINDING":
		f, err := parseCaseFinding(value)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(c.findings, func(g caseFinding) bool { return g.path == f.path }) {
			return fmt.Errorf("a second FINDING on %s: list its ids on one line", f.path)
		}
		c.findings = append(c.findings, f)
	case key == "SCENARIO":
		m := caseScenarioRE.FindStringSubmatch(value)
		if m == nil {
			return fmt.Errorf("want SCENARIO=<NNN>/US<n>-AS<m> PASS|FAIL|NOT EXERCISED")
		}
		if c.scenarios[m[1]] != "" {
			return fmt.Errorf("a second SCENARIO %s", m[1])
		}
		if c.scenarios == nil {
			c.scenarios = map[string]string{}
		}
		c.scenarios[m[1]] = m[2]
	default:
		return fmt.Errorf("unknown key %s", key)
	}
	return nil
}

func parseCaseFinding(value string) (caseFinding, error) {
	fields := strings.Split(value, " ")
	if len(fields) > 2 || fields[len(fields)-1] == "" {
		return caseFinding{}, fmt.Errorf("want FINDING=<path> [<id>,<id>…]")
	}
	f := caseFinding{path: fields[0]}
	if !isRepoPath(f.path) {
		return caseFinding{}, fmt.Errorf("%s is no repo path", f.path)
	}
	if len(fields) == 2 {
		f.ids = strings.Split(fields[1], ",")
	}
	for _, id := range f.ids {
		if !casePrincipleRE.MatchString(id) && (!ruleIDRE.MatchString(id) || strings.HasPrefix(id, "principle-")) {
			return caseFinding{}, fmt.Errorf("%s is no rule id", id)
		}
	}
	return f, nil
}
