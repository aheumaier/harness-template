package main

// How agent-evals runs an agent: the claude call, its environment and its result (agentevals.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// frontmatterTools is the `tools:` list of an agent file's frontmatter as claude's --allowedTools takes it. An
// agent that names none on that line (also one that lists them as a YAML block) reads only.
func frontmatterTools(agentFile []byte) string {
	lines := strings.Split(string(agentFile), "\n")
	for i, line := range lines {
		if (i == 0) != (strings.TrimSpace(line) == "---") { // no frontmatter, or its end
			break
		}
		if list, ok := strings.CutPrefix(line, "tools:"); ok {
			var tools []string
			for tool := range strings.SplitSeq(list, ",") {
				if tool = strings.TrimSpace(tool); tool != "" {
					tools = append(tools, tool)
				}
			}
			if len(tools) > 0 {
				return strings.Join(tools, ",")
			}
		}
	}
	return "Read,Grep,Glob"
}

// claudeResult is the JSON that `claude -p --output-format json` prints, as far as a run reads it.
type claudeResult struct {
	Type    string  `json:"type"`
	Subtype string  `json:"subtype"`
	IsError bool    `json:"is_error"`
	Result  string  `json:"result"`
	CostUSD float64 `json:"total_cost_usd"`
	Usage   struct {
		Input         int `json:"input_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
		Output        int `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	failed     string
}

// evalKeys are the credentials a run needs. Only the agent's own process gets them.
var evalKeys = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}

// evalRun is what every run of an agent's cases shares.
type evalRun struct {
	root, tree, agent, tools string
	hide                     []string // root and the case folders: no variable of the agent's environment names them
}

// runClaude runs the agent once, headless, on the prompt. The agent gets the tools its file names and the
// project's settings and hooks, not the user's; the key stays in the environment. A run that ends without a
// result is returned with failed set, with whatever cost it reported.
func runClaude(w world, run evalRun, prompt string) claudeResult {
	ctx, cancel := context.WithTimeout(w.ctx, evalRunTimeout)
	defer cancel()
	w.ctx = ctx
	args := []string{"-p", "--agent", run.agent, "--output-format", "json", "--permission-mode", "dontAsk", "--setting-sources", "project",
		"--strict-mcp-config", "--no-session-persistence", "--max-budget-usd", evalMaxUSD}
	if model := w.getenv("AGENT_EVALS_MODEL"); model != "" {
		args = append(args, "--model", model)
	}
	cmd := w.command("claude", append(args, "--allowedTools", run.tools)...)
	cmd.Dir, cmd.Stdin, cmd.Env = run.tree, strings.NewReader(prompt), agentEnv(w.environ, run)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var r claudeResult
	switch jsonErr := json.Unmarshal(out, &r); {
	case ctx.Err() != nil:
		r.failed = fmt.Sprintf("no answer within %s", evalRunTimeout)
	case jsonErr != nil || r.Type != "result":
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		r.failed = maskKeys(w, fmt.Sprintf("claude printed no result (%v): %s", err, line))
	case r.IsError || r.Subtype != "success":
		r.failed = "claude ended with " + r.Subtype
	}
	return r
}

// agentEnv is the environment of an agent's process: the world's without what leads back to the repository or
// to a case folder, where the answers are. A PATH entry in the repository becomes the copy's, any other variable
// that names a hidden path is dropped, and so is what make passes down (its flags hold `AGENT=<case folder>`),
// the caller's working directory (it may name the repository through a link) and a session's HARNESS_EDIT, which
// would open the harness files to the agent. The copy's HEAD is the base.
func agentEnv(environ []string, run evalRun) []string {
	env := []string{"BASE_REF=HEAD"}
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case slices.Contains([]string{"HARNESS_EDIT", "BASE_REF", "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "MAKELEVEL", "PWD", "OLDPWD", "INIT_CWD"}, name):
			continue
		case name == "PATH":
			var dirs []string
			for _, dir := range filepath.SplitList(value) {
				if rel, err := filepath.Rel(run.root, dir); err == nil && filepath.IsLocal(rel) {
					dir = filepath.Join(run.tree, rel)
				}
				if !slices.ContainsFunc(run.hide, func(hidden string) bool { return strings.Contains(dir, hidden) }) {
					dirs = append(dirs, dir)
				}
			}
			kv = "PATH=" + strings.Join(dirs, string(filepath.ListSeparator))
		case slices.ContainsFunc(run.hide, func(dir string) bool { return strings.Contains(value, dir) }):
			continue
		}
		env = append(env, kv)
	}
	return env
}

// maskKeys is s without the values of the credentials, for a line of claude's that a report prints.
func maskKeys(w world, s string) string {
	for _, name := range evalKeys {
		if key := w.getenv(name); key != "" {
			s = strings.ReplaceAll(s, key, "***")
		}
	}
	return s
}
