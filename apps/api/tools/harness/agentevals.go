package main

// agent-evals runs agents on cases with a known answer and reports how often each finds it (ADR 0046,
// docs/harness/agent-evals.md). It calls a model, so it needs credentials, the network and money: it is run by
// hand (`make agent-evals`), never by `make check` or `make check-all`, and skips without a key.
//
// Each case runs evalRuns times, in a copy of the repository that holds the applied change.patch and no case
// folder: the files of HEAD with the agent's file as it is in the working tree, the tools of .bin and the JS
// dependencies. The copy's own HEAD is the base (BASE_REF=HEAD), so `make check` there sees the patch as the
// only change. The answer is graded by its lines; no model judges it.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func init() {
	commands.register(command{name: "agent-evals", usage: "harness agent-evals <root> [<agent>|<case folder>]",
		about: "runs each agent eval case twice on the agent's file in the tree and reports hits, findings on clean cases, " +
			"verdict flips, tokens and cost; needs ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN (make agent-evals)", run: agentEvals})
}

const (
	evalRuns       = 2                // ADR 0046: two runs per case
	evalRunTimeout = 15 * time.Minute // a code-reviewer run took 124 s on average in ADR 0046's trial
	evalMaxUSD     = "3.00"           // per run; the dearest code-reviewer run of that trial cost 2.47 USD
	evalRows       = ".cache/harness/agent-evals.jsonl"
)

var errEvalRunsFailed = errors.New("runs failed")

// evalCase is a case folder, read.
type evalCase struct {
	dir, name        string // dir is the absolute path of the case folder
	pr, testDiffText string // the texts of pr.txt and of the file TEST_COMMIT_DIFF names
	agentCase
}

// evalRow is the line a run of one agent's cases adds to evalRows.
type evalRow struct {
	StartMS       int64   `json:"start_ms"`
	SHA           string  `json:"sha"`
	Agent         string  `json:"agent"`
	AgentSHA256   string  `json:"agent_sha256"`
	Model         string  `json:"model"`
	Cases         int     `json:"cases"`
	CleanCases    int     `json:"clean_cases"`
	Runs          int     `json:"runs"`
	HitBoth       int     `json:"hit_both"`
	HitOne        int     `json:"hit_one"`
	HitNone       int     `json:"hit_none"`
	IDlessHits    int     `json:"idless_hits"`
	WrongVerdicts int     `json:"wrong_verdicts"`
	VerdictFlips  int     `json:"verdict_flips"`
	CleanFindings int     `json:"clean_findings"`
	OtherFindings int     `json:"other_findings"`
	FailedRuns    int     `json:"failed_runs"`
	FailedCases   int     `json:"failed_cases"`
	InputTokens   int     `json:"input_tokens"`
	OutputTokens  int     `json:"output_tokens"`
	CostUSD       float64 `json:"cost_usd"`
	Seconds       int     `json:"seconds"`
}

func agentEvals(w world, args []string) int {
	if len(args) != 1 && len(args) != 2 {
		return exitBadArgs
	}
	if w.getenv("ANTHROPIC_API_KEY") == "" && w.getenv("CLAUDE_CODE_OAUTH_TOKEN") == "" {
		fmt.Fprintln(w.stdout, "agent-evals: skipped: neither ANTHROPIC_API_KEY nor CLAUDE_CODE_OAUTH_TOKEN is set")
		return 0
	}
	// A signal ends the run in hand, removes the copy and reports what was spent.
	parent := w.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	w.ctx = ctx
	// Under a git hook or `git rebase --exec`, these would turn git in the copy onto the caller's repository.
	w.environ = slices.DeleteFunc(slices.Clone(w.environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX"}, name)
	})
	switch err := runAgentEvals(w, args[0], append(args, "")[1]); {
	case errors.Is(err, errEvalRunsFailed):
		return 1
	case err != nil:
		fmt.Fprintf(w.stderr, "harness agent-evals: %v\n", err)
		return 2
	}
	return 0
}

func runAgentEvals(w world, root, which string) error {
	root, err := w.abs(root)
	if err != nil {
		return err
	}
	if _, err := lookPath("claude", w.environ); err != nil {
		return err
	}
	cases, err := evalCases(w, root, which)
	if err != nil {
		return err
	}
	rows, err := openAppend(filepath.Join(root, evalRows)) // before a cent is spent, too
	if err != nil {
		return err
	}
	defer rows.Close()
	agents, hide := slices.Sorted(maps.Keys(cases)), []string{root}
	for _, agent := range agents {
		for _, c := range cases[agent] {
			hide = append(hide, c.dir)
		}
	}
	tree, err := evalTree(w, root, agents, hide[1:])
	if tree != "" {
		defer os.RemoveAll(filepath.Dir(tree))
	}
	if err != nil {
		return err
	}
	for _, agent := range agents { // before a cent is spent
		for _, c := range cases[agent] {
			if err := inTree(w, tree, nil, "git", "apply", "--check", filepath.Join(c.dir, agentCasePatch)); err != nil {
				return fmt.Errorf("%s/%s: %s does not apply to the tree", agent, c.name, agentCasePatch)
			}
		}
	}
	failed := false
	for _, agent := range agents {
		row, err := evalAgent(w, evalRun{root: root, tree: tree, agent: agent, hide: hide}, cases[agent])
		if err != nil {
			return err
		}
		line, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := rows.Write(append(line, '\n')); err != nil {
			return err
		}
		failed = failed || row.FailedRuns > 0
	}
	if failed {
		return errEvalRunsFailed
	}
	return nil
}

// evalCases reads the cases to run, by agent: every case of the repository's corpus, those of one agent, or, when
// which is a path, that case folder or the case folders in it (a product keeps its app-evaluator cases outside
// the template's corpus).
func evalCases(w world, root, which string) (map[string][]evalCase, error) {
	var dirs []string
	switch {
	case strings.ContainsRune(which, filepath.Separator):
		dir, err := w.abs(which)
		if err != nil {
			return nil, err
		}
		if dirs = []string{dir}; !isRegularIn(dir, agentCaseConf) {
			dirs, _ = filepath.Glob(filepath.Join(dir, "*", agentCaseConf)) // the pattern is well formed
			for i := range dirs {
				dirs[i] = filepath.Dir(dirs[i])
			}
		}
	default:
		if which == "" {
			which = "*"
		}
		dirs, _ = filepath.Glob(filepath.Join(root, agentEvalsDir, which, "*", agentCaseConf))
		for i := range dirs {
			dirs[i] = filepath.Dir(dirs[i])
		}
	}
	if len(dirs) == 0 {
		return nil, fmt.Errorf("no case folder (one with a %s) for %q", agentCaseConf, which)
	}
	cases := map[string][]evalCase{}
	for _, dir := range dirs {
		c, err := readEvalCase(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		if !isRegularIn(root, filepath.Join(agentsDir, c.agent+".md")) {
			return nil, fmt.Errorf("%s: no agent %s/%s.md", dir, agentsDir, c.agent)
		}
		cases[c.agent] = append(cases[c.agent], c)
	}
	return cases, nil
}

// isRegularIn is isRegular for a file that may be missing.
func isRegularIn(dir, f string) bool {
	ok, _ := isRegular(dir, f) // a file that cannot be read is not there
	return ok
}

func readEvalCase(dir string) (evalCase, error) {
	c := evalCase{dir: dir, name: filepath.Base(dir)}
	conf, err := os.ReadFile(filepath.Join(dir, agentCaseConf))
	if err != nil {
		return c, err
	}
	if c.agentCase, err = parseAgentCase(conf); err != nil {
		return c, fmt.Errorf("%s: %w", agentCaseConf, err)
	}
	if !isRegularIn(dir, agentCasePatch) {
		return c, fmt.Errorf("no %s", agentCasePatch)
	}
	// A link would put a file from outside the folder into the prompt, and reading a FIFO never ends.
	for _, f := range []struct {
		name string
		text *string
	}{{agentCasePR, &c.pr}, {c.testDiff, &c.testDiffText}} {
		if _, err := os.Lstat(filepath.Join(dir, f.name)); f.name == "" || f.name == agentCasePR && err != nil {
			continue // pr.txt is optional
		}
		if !isRegularIn(dir, f.name) {
			return c, fmt.Errorf("%s is not a regular file", f.name)
		}
		text, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil {
			return c, err
		}
		*f.text = string(text)
	}
	return c, nil
}

// inTree runs a program in the eval tree, without the credentials, and returns an error with its output when
// it fails.
func inTree(w world, tree string, env []string, name string, args ...string) error {
	cmd := w.command(name, args...)
	cmd.Dir = tree
	cmd.Env = append(slices.DeleteFunc(slices.Clone(w.environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(evalKeys, name)
	}), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// evalTree builds the copy the agents run in and returns its path, also with an error once the folder exists
// (the caller removes its parent): the files of root's HEAD, with the agents' files as they are in root's working
// tree and without the corpus and the case folders that run, committed as a repository of its own, so that a
// case's patch is the copy's only change and no history or remote leads to the cases. .bin is copied, not linked:
// make in the copy may rebuild what is in it. The path has no symlink in it (macOS's /var), so it is the one the
// agent prints.
func evalTree(w world, root string, agents, caseDirs []string) (string, error) {
	tmp, err := os.MkdirTemp(w.getenv("TMPDIR"), "harness-agent-evals-")
	if err != nil {
		return "", err
	}
	tree := filepath.Join(tmp, "tree")
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tree = filepath.Join(real, "tree")
	}
	if err := os.Mkdir(tree, 0o755); err != nil {
		return tree, err
	}
	tar := filepath.Join(tmp, "head.tar")
	if err := inTree(w, root, nil, "git", "archive", "--format=tar", "-o", tar, "HEAD"); err != nil {
		return tree, err
	}
	if err := inTree(w, tree, nil, "tar", "-xf", tar); err != nil {
		return tree, err
	}
	if err := os.Remove(tar); err != nil { // it holds the corpus, one folder above the agent
		return tree, err
	}
	for _, agent := range agents {
		file := filepath.Join(agentsDir, agent+".md")
		src, err := os.ReadFile(filepath.Join(root, file))
		if err == nil {
			err = os.WriteFile(filepath.Join(tree, file), src, 0o644)
		}
		if err != nil {
			return tree, err
		}
	}
	gone := []string{agentEvalsDir}
	for _, dir := range caseDirs { // a product's cases, kept elsewhere in the repository
		if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
			gone = append(gone, rel)
		}
	}
	for _, rel := range gone {
		if err := os.RemoveAll(filepath.Join(tree, rel)); err != nil {
			return tree, err
		}
	}
	steps := [][]string{
		{"git", "init", "-q"},
		{"git", "add", "-A"},
		{"git", "-c", "user.name=agent-evals", "-c", "user.email=agent-evals@localhost", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
			"commit", "-q", "--allow-empty", "-m", "chore: the base of an agent-evals run"},
	}
	if _, err := os.Stat(filepath.Join(root, ".bin")); err == nil {
		steps = append(steps, []string{"cp", "-R", filepath.Join(root, ".bin"), filepath.Join(tree, ".bin")})
	}
	steps = append(steps, []string{"make", "-s", "deps"})
	for _, step := range steps {
		if err := inTree(w, tree, []string{"BASE_REF=HEAD"}, step[0], step[1:]...); err != nil { // the copy has no main
			return tree, err
		}
	}
	return tree, nil
}

// evalAgent runs an agent's cases, prints the report and returns its row.
func evalAgent(w world, run evalRun, cases []evalCase) (evalRow, error) {
	start := time.Now()
	agentFile, err := os.ReadFile(filepath.Join(run.tree, agentsDir, run.agent+".md"))
	if err != nil {
		return evalRow{}, err
	}
	sha, err := w.git(run.root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return evalRow{}, err
	}
	run.tools = frontmatterTools(agentFile)
	row := evalRow{StartMS: start.UnixMilli(), SHA: strings.TrimSpace(string(sha)), Agent: run.agent,
		AgentSHA256: fmt.Sprintf("%x", sha256.Sum256(agentFile)), Model: w.getenv("AGENT_EVALS_MODEL"), Cases: len(cases)}
	models := map[string]bool{}
	fmt.Fprintf(w.stdout, "agent-evals: %s, %d cases, %d runs each\n", run.agent, len(cases), evalRuns)
	for _, c := range cases {
		var grades [evalRuns]runGrade
		for i := range grades {
			prompt, err := evalPrompt(w, run.tree, c)
			var out claudeResult
			if err == nil {
				out = runClaude(w, run, prompt)
			}
			if w.ctx.Err() != nil { // a run that is killed reports no cost
				return row, fmt.Errorf("interrupted in %s, run %d; %s's finished runs cost %.2f USD, the run in hand is not counted; no row written",
					c.name, i+1, run.agent, row.CostUSD)
			}
			if err != nil {
				return row, err
			}
			row.InputTokens += out.Usage.Input + out.Usage.CacheCreation + out.Usage.CacheRead
			row.OutputTokens += out.Usage.Output
			row.CostUSD += out.CostUSD
			grades[i] = runGrade{failed: out.failed}
			if out.failed == "" {
				grades[i] = gradeRun(c.agentCase, parseAgentAnswer(out.Result, run.tree))
			}
			for m := range out.ModelUsage {
				models[m] = true
			}
			fmt.Fprintf(w.stdout, "  %s, run %d: %s\n", c.name, i+1, describeRun(c.agentCase, grades[i]))
		}
		row.add(c.agentCase, grades)
	}
	if row.Model == "" {
		row.Model = strings.Join(slices.Sorted(maps.Keys(models)), ",")
	}
	row.Seconds = int(time.Since(start).Seconds())
	planted := row.Cases - row.CleanCases
	fmt.Fprintf(w.stdout, "%s on %s, %d planted and %d clean cases:\n", run.agent, row.Model, planted, row.CleanCases)
	fmt.Fprintf(w.stdout, "planted cases hit in both runs: %d, in one: %d, in none: %d, not graded: %d (hits of a FINDING without ids: %d)\n",
		row.HitBoth, row.HitOne, row.HitNone, planted-row.HitBoth-row.HitOne-row.HitNone, row.IDlessHits)
	fmt.Fprintf(w.stdout, "wrong verdicts: %d of %d graded runs; cases whose verdict flipped: %d\n",
		row.WrongVerdicts, row.Runs-evalRuns*row.FailedCases, row.VerdictFlips)
	fmt.Fprintf(w.stdout, "findings on clean cases: %d; other findings on planted cases: %d\n", row.CleanFindings, row.OtherFindings)
	fmt.Fprintf(w.stdout, "failed runs: %d of %d, in %d cases\n", row.FailedRuns, row.Runs, row.FailedCases)
	fmt.Fprintf(w.stdout, "tokens in %d, out %d; cost %.2f USD; %d s\n", row.InputTokens, row.OutputTokens, row.CostUSD, row.Seconds)
	return row, nil
}

// add counts a case's runs into the row. A case with a failed run adds to the failed counts only, so that every
// other number is of cases with two answers: a run without an answer says nothing about the agent.
func (r *evalRow) add(c agentCase, grades [evalRuns]runGrade) {
	r.Runs += evalRuns
	if c.clean() {
		r.CleanCases++
	}
	failed := 0
	for _, g := range grades {
		if g.failed != "" {
			failed++
		}
	}
	if failed > 0 {
		r.FailedRuns, r.FailedCases = r.FailedRuns+failed, r.FailedCases+1
		return
	}
	hits := 0
	for _, g := range grades {
		if !g.verdictOK {
			r.WrongVerdicts++
		}
		if g.hit() {
			hits++
		}
		if c.clean() {
			r.CleanFindings += g.others + g.missed
		} else {
			r.OtherFindings, r.IDlessHits = r.OtherFindings+g.others, r.IDlessHits+g.idless
		}
	}
	switch {
	case c.clean():
	case hits == evalRuns:
		r.HitBoth++
	case hits == 0:
		r.HitNone++
	default:
		r.HitOne++
	}
	if grades[0].verdict != grades[evalRuns-1].verdict {
		r.VerdictFlips++
	}
}

func describeRun(c agentCase, g runGrade) string {
	if g.failed != "" {
		return "failed: " + g.failed
	}
	verdict := g.verdict
	if !g.verdictOK {
		verdict += " (want " + c.verdict + ")"
	}
	if c.clean() {
		return fmt.Sprintf("%s, %d findings on a clean case", verdict, g.others+g.missed)
	}
	return fmt.Sprintf("%s, %d of %d expected found, %d other findings", verdict, g.hits, g.hits+g.missed, g.others)
}

// evalPrompt puts the copy back to its commit, so that a run sees nothing the run before it left (but what git
// ignores), applies the case's patch and returns what a caller gives the agent: the diff, the PR description and,
// where the case has one, the diff since the Test-Writer commit. Nothing of case.conf is in it.
func evalPrompt(w world, tree string, c evalCase) (string, error) {
	for _, step := range [][]string{{"reset", "-q", "--hard"}, {"clean", "-q", "-fd"}, {"apply", filepath.Join(c.dir, agentCasePatch)},
		{"add", "-N", "."}} { // add: so that the diff shows added files
		if err := inTree(w, tree, nil, "git", step...); err != nil {
			return "", err
		}
	}
	diff, err := w.git(tree, "diff", "HEAD")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Review the uncommitted change in this working tree. `git diff HEAD` prints:\n\n%s\n", diff)
	if c.pr != "" {
		fmt.Fprintf(&b, "The PR description:\n\n%s\n", c.pr)
	} else {
		b.WriteString("There is no PR description yet.\n")
	}
	if c.testDiffText != "" {
		fmt.Fprintf(&b, "\nThe diff from the Test-Writer commit to HEAD:\n\n%s\n", c.testDiffText)
	}
	return b.String(), nil
}

// openAppend opens a file to append to, with its folder.
func openAppend(file string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}
