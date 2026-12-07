package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func init() { fakeTools["oasdiff"] = fakeOasdiff }

// fakeOasdiff is the test binary run as oasdiff (TestMain), for any subcommand that runs it: it appends its
// arguments to the file FAKE_OASDIFF_ARGS (one call per line, tab-separated), copies each argument that names a
// regular file to FAKE_OASDIFF_SAVE/<argument index> (the inputs, which the caller may remove after the run),
// prints FAKE_OASDIFF_OUT to stdout and FAKE_OASDIFF_ERR to stderr, and exits FAKE_OASDIFF_EXIT (0 when unset).
// Each variable is optional; a fake that cannot record exits 3.
func fakeOasdiff(args []string) int {
	try := func(err error) bool {
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake oasdiff:", err)
		}
		return err != nil
	}
	if file := os.Getenv("FAKE_OASDIFF_ARGS"); file != "" {
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if try(err) {
			return 3
		}
		_, err = fmt.Fprintln(f, strings.Join(args, "\t"))
		if try(err) || try(f.Close()) {
			return 3
		}
	}
	if dir := os.Getenv("FAKE_OASDIFF_SAVE"); dir != "" {
		for i, a := range args {
			if fi, err := os.Stat(a); err == nil && fi.Mode().IsRegular() && try(copyFile(a, filepath.Join(dir, strconv.Itoa(i)), 0o644)) {
				return 3
			}
		}
	}
	fmt.Print(os.Getenv("FAKE_OASDIFF_OUT"))
	fmt.Fprint(os.Stderr, os.Getenv("FAKE_OASDIFF_ERR"))
	code, _ := strconv.Atoi(os.Getenv("FAKE_OASDIFF_EXIT"))
	return code
}

// contractCheckSpec is a minimal OpenAPI document with one GET per path, line for line as the bats helper `spec`
// wrote it (13 lines for two paths), so a `$ref` appended after it sits on the same line.
func contractCheckSpec(paths ...string) []string {
	lines := []string{"openapi: 3.0.3", `info: { title: t, version: "1" }`, "paths:"}
	for _, p := range paths {
		lines = append(lines, "  "+p+":", "    get:", "      responses:", `        "200":`, "          description: ok")
	}
	return lines
}

// contractCheckRepo is a repo on main whose one commit holds layout as layout.env and the spec SPEC names with
// GET /a and /b; it returns the repo and SPEC.
func contractCheckRepo(t *testing.T, layout []string) (dir, spec string) {
	t.Helper()
	dir = gitRepo(t, "main")
	writeLines(t, dir, layoutFile, layout...)
	l, err := loadLayout(testWorld(t, os.Stdout), dir)
	if err != nil {
		t.Fatal(err)
	}
	spec = l.get("SPEC")
	writeLines(t, dir, spec, contractCheckSpec("/a", "/b")...)
	commitAll(t, dir, "base")
	return dir, spec
}

// contractCheckLayout is templateLayout with CONTRACT_CONSUMERS set to consumers, as the template's layout.env
// has it (empty).
func contractCheckLayout(consumers string) []string {
	return append(append([]string{}, templateLayout...), "CONTRACT_CONSUMERS="+consumers)
}

// contractCheckFake is an environment with fakeOasdiff first on PATH, recording into its own directory, plus
// env; it returns the environment, the arguments file and the directory of saved inputs.
func contractCheckFake(t *testing.T, env ...string) (all []string, argsFile, saved string) {
	t.Helper()
	tmp := t.TempDir()
	argsFile, saved = filepath.Join(tmp, "args"), filepath.Join(tmp, "saved")
	if err := os.Mkdir(saved, 0o755); err != nil {
		t.Fatal(err)
	}
	all = append([]string{fakesOnPath(t, tmp, "oasdiff"), "FAKE_OASDIFF_ARGS=" + argsFile, "FAKE_OASDIFF_SAVE=" + saved}, env...)
	return all, argsFile, saved
}

// contractCheckWant runs `harness contract-check root` in dir with env and fails unless it exits code and prints
// exactly stdout and stderr.
func contractCheckWant(t *testing.T, dir, root string, env []string, code int, stdout, stderr string) {
	t.Helper()
	got, out, errOut := runAt(t, dir, []string{"contract-check", root}, env...)
	if got != code || out != stdout || errOut != stderr {
		t.Errorf("exit %d, want %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s\nwant:\n%s", got, code, out, stdout, errOut, stderr)
	}
}

// contractCheckHead is the commit HEAD names in dir.
func contractCheckHead(t *testing.T, dir string) string {
	t.Helper()
	code, out := execIn(t, dir, nil, "git", "rev-parse", "HEAD")
	if code != 0 {
		t.Fatalf("git rev-parse: %s", out)
	}
	return strings.TrimSpace(out)
}

// contractCheckNotRun fails if oasdiff was called.
func contractCheckNotRun(t *testing.T, argsFile string) {
	t.Helper()
	if b, err := os.ReadFile(argsFile); err == nil {
		t.Errorf("oasdiff ran: %s", b)
	}
}

const contractCheckOasdiffOut = "1 breaking changes: 1 error, 0 warning\nerror\t[api-path-removed-without-deprecation] at api/openapi.yaml\n"

// TestContractCheck holds the cases of scripts/test/contract-check.bats, by name, with the same inputs, exit codes
// and lines (exact here, where bats looked for a part), oasdiff faked by its verdict.
func TestContractCheck(t *testing.T) {
	t.Parallel()
	const breaks = "[api-no-breaking-change] api/openapi.yaml breaks clients compared to main (%s).\n"
	const approved = "[api-no-breaking-change] breaking change approved by a human (breaking-change-approved); migrate the clients.\n"

	t.Run("passes an additive change", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		writeLines(t, dir, spec, contractCheckSpec("/a", "/b", "/c")...)
		env, argsFile, saved := contractCheckFake(t, "BASE_REF=main", "FAKE_OASDIFF_OUT=No breaking changes\n")
		contractCheckWant(t, dir, dir, env, 0, "No breaking changes\n", "")
		// oasdiff got the base's spec in a .yaml file it no longer finds, and the working tree's spec by its name.
		b, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSuffix(string(b), "\n"), "\t")
		if len(args) != 7 || !strings.HasSuffix(args[1], ".yaml") ||
			strings.Join(append([]string{args[0]}, args[2:]...), " ") != "breaking api/openapi.yaml --fail-on ERR --format text" {
			t.Fatalf("oasdiff args %q", args)
		}
		if _, err := os.Stat(args[1]); !os.IsNotExist(err) {
			t.Errorf("the base spec %s is left behind: %v", args[1], err)
		}
		for i, want := range map[string][]string{"1": contractCheckSpec("/a", "/b"), "2": contractCheckSpec("/a", "/b", "/c")} {
			if got, err := os.ReadFile(filepath.Join(saved, i)); err != nil || string(got) != strings.Join(want, "\n")+"\n" {
				t.Errorf("oasdiff argument %s held %q (%v), want %q", i, got, err, want)
			}
		}
	})

	t.Run("fails a removed path", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		writeLines(t, dir, spec, contractCheckSpec("/a")...)
		env, _, _ := contractCheckFake(t, "BASE_REF=main", "FAKE_OASDIFF_EXIT=1", "FAKE_OASDIFF_OUT="+contractCheckOasdiffOut)
		contractCheckWant(t, dir, dir, env, 1, contractCheckOasdiffOut, fmt.Sprintf(breaks, contractCheckHead(t, dir)))
		// Only 1 approves.
		contractCheckWant(t, dir, dir, append(env, "BREAKING_CHANGE_APPROVED=0"), 1, contractCheckOasdiffOut, fmt.Sprintf(breaks, contractCheckHead(t, dir)))
	})

	t.Run("BREAKING_CHANGE_APPROVED=1 (the human label) prints the break but passes", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		writeLines(t, dir, spec, contractCheckSpec("/a")...)
		env, _, _ := contractCheckFake(t, "BASE_REF=main", "BREAKING_CHANGE_APPROVED=1", "FAKE_OASDIFF_EXIT=1", "FAKE_OASDIFF_OUT="+contractCheckOasdiffOut)
		contractCheckWant(t, dir, dir, env, 0, contractCheckOasdiffOut, approved)
	})

	t.Run("passes when the base has no contract yet", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		gitT(t, dir, "rm", "-q", spec)
		commitAll(t, dir, "rm")
		writeLines(t, dir, spec, contractCheckSpec("/a")...)
		env, argsFile, _ := contractCheckFake(t, "BASE_REF=main", "FAKE_OASDIFF_EXIT=1")
		contractCheckWant(t, dir, dir, env, 0, "", "")
		// The contract committed on a branch: still none at the merge base.
		gitT(t, dir, "checkout", "-q", "-b", "feature")
		commitAll(t, dir, "add the contract")
		contractCheckWant(t, dir, dir, env, 0, "", "")
		contractCheckNotRun(t, argsFile)
	})

	t.Run("judges the spec under HARNESS_ROOT with this script (CI: base script, PR head)", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		pr := filepath.Join(t.TempDir(), "pr")
		gitT(t, dir, "clone", "-q", dir, pr)
		writeLines(t, pr, spec, contractCheckSpec("/a")...)
		env, _, saved := contractCheckFake(t, "HARNESS_ROOT="+pr, "BASE_REF=origin/main", "FAKE_OASDIFF_EXIT=1")
		contractCheckWant(t, dir, dir, env, 1, "",
			fmt.Sprintf("[api-no-breaking-change] api/openapi.yaml breaks clients compared to origin/main (%s).\n", contractCheckHead(t, dir)))
		if got, err := os.ReadFile(filepath.Join(saved, "2")); err != nil || string(got) != strings.Join(contractCheckSpec("/a"), "\n")+"\n" {
			t.Errorf("oasdiff read %q (%v), want the PR head's spec", got, err)
		}
	})

	t.Run("fails an external $ref: oasdiff would fetch or read it", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		add(t, dir, spec, "components:", "  schemas:", `    X: { $ref: "https://example.com/x.yaml" }`)
		env, argsFile, _ := contractCheckFake(t, "BASE_REF=main", "BREAKING_CHANGE_APPROVED=1")
		contractCheckWant(t, dir, dir, env, 1,
			`api/openapi.yaml:16: $ref "https://example.com/x.yaml" points outside this file (want '#/...')`+"\n",
			"[api-no-breaking-change] api/openapi.yaml has an external $ref (above): keep the contract in one file, refs as '#/...'.\n")
		contractCheckNotRun(t, argsFile)
	})

	t.Run("an external $ref that a line grep misses still fails: key quoted or spaced, value on the next line", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		add(t, dir, spec, "components:", "  schemas:", "    A:", "      $ref:", "        other.yaml", "    B:", "      $ref : other.yaml",
			`    C: { "$ref": "other.yaml" }`)
		env, argsFile, _ := contractCheckFake(t, "BASE_REF=main", "BREAKING_CHANGE_APPROVED=1")
		var out string
		for _, line := range []int{17, 20, 21} {
			out += fmt.Sprintf("api/openapi.yaml:%d: $ref \"other.yaml\" points outside this file (want '#/...')\n", line)
		}
		contractCheckWant(t, dir, dir, env, 1, out,
			"[api-no-breaking-change] api/openapi.yaml has an external $ref (above): keep the contract in one file, refs as '#/...'.\n")
		contractCheckNotRun(t, argsFile)
	})

	t.Run("a break names the repos in CONTRACT_CONSUMERS that vendor the contract (ADR 0037)", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, templateLayout) // the key is optional: absent in many repos
		writeLines(t, dir, spec, contractCheckSpec("/a")...)
		env, _, _ := contractCheckFake(t, "BASE_REF=main", "FAKE_OASDIFF_EXIT=1")
		contractCheckWant(t, dir, dir, env, 1, "", fmt.Sprintf(breaks, contractCheckHead(t, dir))) // none listed: nothing to name
		add(t, dir, layoutFile, "CONTRACT_CONSUMERS=github.com/acme/web:github.com/acme/app")
		contractCheckWant(t, dir, dir, append(env, "BREAKING_CHANGE_APPROVED=1"), 0, "",
			"[api-no-breaking-change] repos that vendor this contract (CONTRACT_CONSUMERS), which the approval must cover: github.com/acme/web github.com/acme/app\n"+approved)
	})

	t.Run("fails closed when BASE_REF does not resolve, or when .bin/harness cannot give the default BASE_REF", func(t *testing.T) {
		t.Parallel()
		const noBase = "contract-check: could not find the merge base with BASE_REF (reason above)\n"
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		writeLines(t, dir, spec, contractCheckSpec("/a")...)
		env, argsFile, _ := contractCheckFake(t, "FAKE_OASDIFF_EXIT=1")
		contractCheckWant(t, dir, dir, append(env, "BASE_REF=nope"), 2, "",
			"BASE_REF 'nope' is not a commit in this clone: fetch it (git fetch origin main) or pass BASE_REF=<branch|sha>.\n"+noBase)
		contractCheckNotRun(t, argsFile)
		// In process the default BASE_REF cannot go missing; it is origin/main, else main, and must resolve.
		contractCheckWant(t, dir, dir, append(env, "BASE_REF="), 1, "", fmt.Sprintf(breaks, contractCheckHead(t, dir)))
		gitT(t, dir, "branch", "-q", "-m", "main", "trunk")
		contractCheckWant(t, dir, dir, append(env, "BASE_REF="), 2, "",
			"BASE_REF 'main' is not a commit in this clone: fetch it (git fetch origin main) or pass BASE_REF=<branch|sha>.\n"+noBase)
	})

	t.Run("a spec oasdiff cannot load fails closed with exit 2, even with the human label", func(t *testing.T) {
		t.Parallel()
		dir, spec := contractCheckRepo(t, contractCheckLayout(""))
		writeLines(t, dir, spec, "openapi: 3.0.3", `info: { title: t, version: "1" }`, "paths: 7")
		env, _, _ := contractCheckFake(t, "BASE_REF=main", "BREAKING_CHANGE_APPROVED=1", "FAKE_OASDIFF_EXIT=102", "FAKE_OASDIFF_ERR=Error: failed to load\n")
		contractCheckWant(t, dir, dir, env, 2, "", fmt.Sprintf("Error: failed to load\n[api-no-breaking-change] cannot compare api/openapi.yaml with main (%s): "+
			"oasdiff exit 102 (above). Make both load with oasdiff breaking, then rerun.\n", contractCheckHead(t, dir)))
	})
}

// TestContractCheckRoots checks the split of TestContractCheck's HARNESS_ROOT case: the config (SPEC,
// CONTRACT_CONSUMERS) comes from <root>, a relative one too, and the spec, the commits and the default BASE_REF
// from HARNESS_ROOT, whose own layout.env is ignored.
func TestContractCheckRoots(t *testing.T) {
	t.Parallel()
	dir, _ := contractCheckRepo(t, append(withLayout("SPEC", "contract/v1.yaml"), "CONTRACT_CONSUMERS=own/repo"))
	pr := filepath.Join(t.TempDir(), "pr")
	gitT(t, dir, "clone", "-q", dir, pr)
	writeLines(t, pr, layoutFile, append(withLayout("SPEC", "elsewhere.yaml"), "CONTRACT_CONSUMERS=pr/repo")...)
	writeLines(t, pr, "contract/v1.yaml", contractCheckSpec("/a")...)
	gitT(t, pr, "checkout", "-q", "-b", "feature") // the PR's commit: HEAD is past the merge base
	commitAll(t, pr, "remove /b")
	env, _, saved := contractCheckFake(t, "HARNESS_ROOT="+pr, "FAKE_OASDIFF_EXIT=1")
	contractCheckWant(t, dir, ".", env, 1, "", "[api-no-breaking-change] repos that vendor this contract (CONTRACT_CONSUMERS), which the approval must cover: own/repo\n"+
		fmt.Sprintf("[api-no-breaking-change] contract/v1.yaml breaks clients compared to origin/main (%s).\n", contractCheckHead(t, dir)))
	if got, err := os.ReadFile(filepath.Join(saved, "1")); err != nil || string(got) != strings.Join(contractCheckSpec("/a", "/b"), "\n")+"\n" {
		t.Errorf("oasdiff's base was %q (%v), want the merge base's spec", got, err)
	}
}

// TestContractCheckRealOasdiff runs the bats file's three verdicts against the pinned oasdiff (.bin/oasdiff), not the
// fake, as the bats file did: the exit codes contract-check judges by come from the real tool.
func TestContractCheckRealOasdiff(t *testing.T) {
	t.Parallel()
	path := "PATH=" + onlyOnPath(t, "git", filepath.Join(repoRoot(t), ".bin", "oasdiff"))
	for name, c := range map[string]struct {
		spec []string
		env  []string
		code int
		want []string
	}{
		"passes an additive change": {spec: contractCheckSpec("/a", "/b", "/c")},
		"fails a removed path": {spec: contractCheckSpec("/a"), code: 1,
			want: []string{"[api-path-removed-without-deprecation]", "[api-no-breaking-change] api/openapi.yaml breaks clients compared to main"}},
		"exits 2 when oasdiff cannot load the spec, even with the human label": {
			spec: []string{"openapi: 3.0.3", `info: { title: t, version: "1" }`, "paths: 7"}, env: []string{"BREAKING_CHANGE_APPROVED=1"}, code: 2,
			want: []string{"[api-no-breaking-change] cannot compare api/openapi.yaml with main", "oasdiff exit 102"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, spec := contractCheckRepo(t, contractCheckLayout(""))
			writeLines(t, dir, spec, c.spec...)
			if out := wantRun(t, append([]string{path, "BASE_REF=main"}, c.env...), c.code, c.want, "contract-check", dir); strings.Contains(out, "approved by a human") {
				t.Errorf("approved what it could not judge:\n%s", out)
			}
		})
	}
}

// TestContractCheckFailsClosed covers the branches the bats file did not reach: each exits 2 (64 for usage),
// even with the human label, and never runs oasdiff on a spec it could not check.
func TestContractCheckFailsClosed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		prepare func(t *testing.T, dir, spec string)
		env     []string
		want    []string
		ran     bool
	}{
		"no layout.env": {prepare: func(t *testing.T, dir, _ string) { t.Helper(); gitT(t, dir, "rm", "-q", layoutFile) },
			want: []string{"harness contract-check: open ", layoutFile + ": no such file or directory"}},
		"a bad layout.env": {prepare: func(t *testing.T, dir, _ string) { t.Helper(); add(t, dir, layoutFile, "SPEC=again") },
			want: []string{"harness contract-check: " + layoutFile + ":13: SPEC set twice (run make layout-check)"}},
		"no spec": {prepare: func(t *testing.T, dir, spec string) { t.Helper(); gitT(t, dir, "rm", "-qf", spec) },
			want: []string{"harness spec-refs: open ", "[api-no-breaking-change] cannot check the $refs of api/openapi.yaml (above).\n"}},
		"a spec that is not YAML": {prepare: func(t *testing.T, dir, spec string) { t.Helper(); writeLines(t, dir, spec, "paths: [unclosed") },
			want: []string{"harness spec-refs: api/openapi.yaml: yaml: ", "[api-no-breaking-change] cannot check the $refs of api/openapi.yaml (above).\n"}},
		// The script read any failure of `git cat-file -e` as a spec the base does not have, and passed.
		"git cannot list the base": {prepare: func(t *testing.T, dir, _ string) { t.Helper(); dropObject(t, dir, "main^{tree}") },
			want: []string{"harness contract-check: git ls-tree: exit status 128"}},
		"git cannot read the base spec": {prepare: func(t *testing.T, dir, spec string) { t.Helper(); dropObject(t, dir, "main:"+spec) },
			want: []string{"harness contract-check: git show: exit status 128"}},
		"no oasdiff": {env: []string{"PATH=" + onlyOnPath(t, "git")}, ran: true,
			want: []string{`harness contract-check: exec: "oasdiff": executable file not found in $PATH`, "oasdiff exit 127 (above)"}},
		"oasdiff exit 255": {env: []string{"FAKE_OASDIFF_EXIT=-1"}, ran: true, want: []string{"oasdiff exit 255 (above)"}},
		"no temporary directory": {env: []string{"TMPDIR=/nonexistent/contract-check"},
			want: []string{"harness contract-check: open /nonexistent/contract-check/base-openapi."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, spec := contractCheckRepo(t, contractCheckLayout(""))
			writeLines(t, dir, spec, contractCheckSpec("/a")...)
			if c.prepare != nil {
				c.prepare(t, dir, spec)
			}
			env, argsFile, _ := contractCheckFake(t, append([]string{"BASE_REF=main", "BREAKING_CHANGE_APPROVED=1", "FAKE_OASDIFF_EXIT=1"}, c.env...)...)
			if out := wantRun(t, env, 2, c.want, "contract-check", dir); strings.Contains(out, "approved by a human") {
				t.Errorf("approved what it could not judge:\n%s", out)
			}
			if !c.ran {
				contractCheckNotRun(t, argsFile)
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		t.Parallel()
		wantRun(t, nil, exitUsage, []string{"harness contract-check <root>"}, "contract-check")
		wantRun(t, nil, exitUsage, []string{"harness contract-check <root>"}, "contract-check", "a", "b")
	})
	t.Run("no working directory for a relative root", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		w := testWorld(t, &out)
		w.cwd, w.stderr = "", &out
		if code := commands.dispatch(w, []string{"contract-check", "."}); code != 2 ||
			out.String() != "harness contract-check: .: no working directory to resolve the relative path against\n" {
			t.Errorf("exit %d, want 2:\n%s", code, out.String())
		}
	})
}
