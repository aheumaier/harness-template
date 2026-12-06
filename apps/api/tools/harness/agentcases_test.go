package main

import (
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseAgentCase(t *testing.T) {
	t.Parallel()
	head := "AGENT=code-reviewer\nVERDICT=CHANGES REQUESTED\n"
	tests := []struct {
		name    string
		conf    string
		want    agentCase
		wantErr string // part of the error; "" means none
	}{
		{"a finding by path and by path and ids; comments and blank lines are skipped",
			"# what it plants\n\n" + head + "FINDING=apps/api/cmd/api/routes.go principle-1,api-errors-problem-json\nFINDING=docs/x.md\n",
			agentCase{agent: "code-reviewer", verdict: "CHANGES REQUESTED", findings: []caseFinding{
				{"apps/api/cmd/api/routes.go", []string{"principle-1", "api-errors-problem-json"}}, {"docs/x.md", nil},
			}}, ""},
		{"a clean case and its test-commit diff", "AGENT=code-reviewer\nVERDICT=APPROVE\nTEST_COMMIT_DIFF=change.patch\n",
			agentCase{agent: "code-reviewer", verdict: "APPROVE", testDiff: "change.patch"}, ""},
		{"scenario verdicts", "AGENT=app-evaluator\nVERDICT=FAIL\nSCENARIO=019/US3-AS2 FAIL\nSCENARIO=019/US3-AS1 NOT EXERCISED\n",
			agentCase{agent: "app-evaluator", verdict: "FAIL", scenarios: map[string]string{"019/US3-AS2": "FAIL", "019/US3-AS1": "NOT EXERCISED"}}, ""},
		{"no agent", "VERDICT=APPROVE\n", agentCase{}, "no AGENT"},
		{"no verdict", "AGENT=code-reviewer\n", agentCase{}, "no VERDICT"},
		{"a second verdict", head + "VERDICT=APPROVE\n", agentCase{}, "line 3: a second VERDICT"},
		{"an unknown key", head + "EXPECT=x\n", agentCase{}, "line 3: unknown key EXPECT"},
		{"a line that is no KEY=VALUE", head + "FINDING apps/x.go\n", agentCase{}, "line 3: want KEY=VALUE"},
		{"an empty value", "AGENT=\n", agentCase{}, "line 1: AGENT is empty"},
		{"an agent that is a path", "AGENT=../../AGENTS\nVERDICT=APPROVE\n", agentCase{}, "line 1: AGENT is an agent's name, as in .claude/agents/<name>.md"},
		{"an absolute path", head + "FINDING=/etc/passwd\n", agentCase{}, "line 3: /etc/passwd is no repo path"},
		{"a path that leaves the repo", head + "FINDING=apps/../../x.go principle-1\n", agentCase{}, "is no repo path"},
		{"a principle that does not exist", head + "FINDING=apps/x.go principle-8\n", agentCase{}, "line 3: principle-8 is no rule id"},
		{"an id with a blank after the comma", head + "FINDING=apps/x.go principle-1, go-layers\n", agentCase{}, "line 3: want FINDING=<path> [<id>,<id>…]"},
		{"a scenario without a verdict", head + "SCENARIO=019/US3-AS2\n", agentCase{}, "line 3: want SCENARIO=<NNN>/US<n>-AS<m> PASS|FAIL|NOT EXERCISED"},
		{"a scenario named twice", head + "SCENARIO=019/US3-AS2 PASS\nSCENARIO=019/US3-AS2 FAIL\n", agentCase{}, "line 4: a second SCENARIO 019/US3-AS2"},
		{"a test-commit diff outside the case", head + "TEST_COMMIT_DIFF=../x/change.patch\n", agentCase{}, "line 3: TEST_COMMIT_DIFF names a file in the case folder"},
		{"the answer file as the test-commit diff", head + "TEST_COMMIT_DIFF=case.conf\n", agentCase{}, "line 3: TEST_COMMIT_DIFF names a file in the case folder other than case.conf"},
		{"the PR description as the test-commit diff", head + "TEST_COMMIT_DIFF=pr.txt\n", agentCase{}, "line 3: TEST_COMMIT_DIFF names a file in the case folder other than case.conf and pr.txt"},
		{"the parent folder as the test-commit diff", head + "TEST_COMMIT_DIFF=..\n", agentCase{}, "line 3: TEST_COMMIT_DIFF names a file"},
		{"a verdict with a blank at its end", "AGENT=code-reviewer\nVERDICT=APPROVE \n", agentCase{}, "line 2: VERDICT begins or ends with white space"},
		{"CRLF lines", "AGENT=code-reviewer\r\nVERDICT=APPROVE\r\n", agentCase{}, "line 1: AGENT begins or ends with white space"},
		{"two findings on one path", head + "FINDING=apps/x.go principle-1\nFINDING=apps/x.go\n", agentCase{}, "line 4: a second FINDING on apps/x.go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseAgentCase([]byte(tt.conf))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want one holding %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// TestAgentEvalCorpus holds the template's own cases to the format (docs/harness/agent-evals.md): a patch
// that no longer applies would otherwise show only when someone pays for a run. It reads the files git knows,
// so that an ignored or a stray file gives the same result here and in CI.
func TestAgentEvalCorpus(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	code, out := execIn(t, root, testEnv(), "git", "ls-files", "-co", "--exclude-standard", "--", agentEvalsDir)
	if code != 0 {
		t.Fatalf("git ls-files: %s", out)
	}
	if _, err := os.Stat(filepath.Join(root, agentEvalsDir)); err != nil {
		t.Skipf("no %s: an eval run's copy of the tree leaves the corpus out (docs/harness/agent-evals.md)", agentEvalsDir)
	}
	cases := map[string][]string{} // <agent>/<case> → its file names
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(strings.TrimPrefix(f, agentEvalsDir+"/"), "/")
		if len(parts) != 3 {
			t.Errorf("%s is not in a case folder %s/<agent>/<case>/", f, agentEvalsDir)
			continue
		}
		if fi, err := os.Lstat(filepath.Join(root, f)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s is no regular file (%v)", f, err)
			continue
		}
		cases[parts[0]+"/"+parts[1]] = append(cases[parts[0]+"/"+parts[1]], parts[2])
	}
	clean := map[string]int{}
	for dir, names := range cases {
		agent := path.Dir(dir)
		clean[agent] += 0 // an agent with no clean case is still counted
		if checkAgentCase(t, root, dir, names) {
			clean[agent]++
		}
	}
	for agent, n := range clean {
		if n < 3 {
			t.Errorf("%s has %d clean cases, want at least 3 (ADR 0046)", agent, n)
		}
	}
}

// checkAgentCase reports what is wrong with the case in dir (<agent>/<case>) and whether it is a clean one.
func checkAgentCase(t *testing.T, root, dir string, names []string) bool {
	t.Helper()
	abs := filepath.Join(root, agentEvalsDir, dir)
	if !slices.Contains(names, agentCaseConf) || !slices.Contains(names, agentCasePatch) {
		t.Errorf("%s: a case needs %s and %s", dir, agentCaseConf, agentCasePatch)
		return false
	}
	src, err := os.ReadFile(filepath.Join(abs, agentCaseConf))
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseAgentCase(src)
	if err != nil {
		t.Errorf("%s/%s: %v", dir, agentCaseConf, err)
		return false
	}
	if !strings.HasPrefix(string(src), "# ") {
		t.Errorf("%s/%s: the first line is a comment that says what the case plants", dir, agentCaseConf)
	}
	if c.agent != path.Dir(dir) {
		t.Errorf("%s: AGENT=%s in the folder of %s", dir, c.agent, path.Dir(dir))
	}
	if _, err := os.Stat(filepath.Join(root, agentsDir, c.agent+".md")); err != nil {
		t.Errorf("%s: no agent file: %v", dir, err)
	}
	for _, name := range names {
		if !slices.Contains([]string{agentCaseConf, agentCasePatch, agentCasePR, c.testDiff}, name) {
			t.Errorf("%s/%s: a file the format does not know: name it in TEST_COMMIT_DIFF or remove it", dir, name)
		}
	}
	if c.testDiff != "" && !slices.Contains(names, c.testDiff) {
		t.Errorf("%s: TEST_COMMIT_DIFF=%s is no file of the case", dir, c.testDiff)
	}
	changed := patchPaths(t, root, filepath.Join(abs, agentCasePatch))
	for _, p := range changed {
		if strings.HasPrefix(p, agentEvalsDir+"/") {
			t.Errorf("%s: the patch changes the corpus (%s)", dir, p)
		}
	}
	rules, err := os.ReadFile(filepath.Join(root, rulesFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range c.findings {
		if !slices.Contains(changed, f.path) {
			t.Errorf("%s: the patch does not change %s", dir, f.path)
		}
		for _, id := range f.ids {
			if !strings.HasPrefix(id, "principle-") && !hasLine(rules, "### "+id) {
				t.Errorf("%s: %s is no rule in %s", dir, id, rulesFile)
			}
		}
	}
	return c.clean()
}

// patchPaths lists the files the patch changes, as git reads it, and fails the test when it does not apply.
func patchPaths(t *testing.T, root, patch string) []string {
	t.Helper()
	if code, out := execIn(t, root, testEnv(), "git", "apply", "--check", patch); code != 0 {
		t.Errorf("%s no longer applies to the tree: rebuild it\n%s", patch, out)
		return nil
	}
	_, out := execIn(t, root, testEnv(), "git", "apply", "--numstat", patch)
	var paths []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if cells := strings.SplitN(l, "\t", 3); len(cells) == 3 {
			paths = append(paths, cells[2])
		}
	}
	return paths
}
