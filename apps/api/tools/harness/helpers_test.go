package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// payload is a PreToolUse payload: Bash's command, NotebookEdit's notebook_path or another file tool's file_path.
func payload(t *testing.T, cwd, tool, arg string) string {
	t.Helper()
	key := map[string]string{"Bash": "command", "NotebookEdit": "notebook_path"}[tool]
	if key == "" {
		key = "file_path"
	}
	b, err := json.Marshal(map[string]any{"cwd": cwd, "tool_name": tool, "tool_input": map[string]string{key: arg}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runHook runs `harness <hook> root` in-process on a PreToolUse payload, in testWorld(env...), and returns the
// exit code and stderr.
func runHook(t *testing.T, hook, root, stdin string, env ...string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runTest(t, []string{hook, root}, strings.NewReader(stdin), &stdout, &stderr, env...)
	return code, stderr.String()
}

// runTest is run for a test: the subcommand gets testWorld(env...) with stdin, stdout and stderr. It sets
// nothing in the process, so the test can run in parallel, and testEnv keeps a caller's settings out.
func runTest(t *testing.T, args []string, stdin io.Reader, stdout, stderr io.Writer, env ...string) int {
	t.Helper()
	w := testWorld(t, stdout, env...)
	if stdin != nil {
		w.stdin = stdin
	}
	w.stderr = stderr
	return commands.dispatch(w, args)
}

// fakeTools are the tools a test links the test binary in as (linkTestBinary), by name; a test file fills it in
// its init.
var fakeTools = map[string]func(args []string) int{}

// runAt is runTest in the working directory dir, with no stdin; it returns the exit code and both outputs.
func runAt(t *testing.T, dir string, args []string, env ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	w := testWorld(t, &out, env...)
	w.cwd, w.stderr = dir, &errOut
	return commands.dispatch(w, args), out.String(), errOut.String()
}

// TestMain runs the test binary as the harness when a sandbox links it in as .bin/harness (linkHarness), so a
// test of a wrapper runs the code under test, not whatever .bin/harness was last built, and as one of fakeTools:
// a hardlink, not a newly written executable (place). After the tests it fails the run if one wrote through a
// sandbox hardlink into a real file (place).
func TestMain(m *testing.M) {
	name := filepath.Base(os.Args[0])
	if name == "harness" {
		os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if fake, ok := fakeTools[name]; ok {
		os.Exit(fake(os.Args[1:]))
	}
	code := m.Run()
	if changed := writtenThrough(); len(changed) > 0 {
		fmt.Fprintf(os.Stderr, "a test wrote through a sandbox hardlink into %s (restore it with git; call own before writing)\n",
			strings.Join(changed, ", "))
		code = 1
	}
	os.Exit(code)
}

// repoRoot is the repository the tests run in: the nearest directory above the package that holds
// layout.env, wherever API_DIR puts this tool (README "(b) Brownfield project" step 2), else HARNESS_TEST_REPO:
// gremlins runs these tests in a copy of the module outside the repository (runGremlins). Only else, so a value
// left in a shell does not point the tests in the repository at another one.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, layoutFile)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			if repo := os.Getenv("HARNESS_TEST_REPO"); repo != "" {
				return repo
			}
			t.Fatalf("no %s above the test's directory", layoutFile)
		}
		dir = parent
	}
}

// linked maps every real file a sandbox hardlinks to its checksum when it was first linked.
var linked sync.Map

// checksum is a file's content and mode.
func checksum(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x %v", sha256.Sum256(b), info.Mode()), nil
}

// writtenThrough returns the linked real files whose checksum changed since they were linked.
func writtenThrough() []string {
	var changed []string
	linked.Range(func(file, sum any) bool {
		if now, err := checksum(file.(string)); err != nil || now != sum {
			changed = append(changed, file.(string))
		}
		return true
	})
	sort.Strings(changed)
	return changed
}

// sandbox returns a new git repository on main with the given repo files at the same paths, plus
// layout.sh and layout.env, which the scripts read the repo layout from. Scripts resolve the repo root from
// their own location, so they run on the sandbox. sandboxFrom takes the files from src instead of this repo.
func sandbox(t *testing.T, files ...string) string {
	t.Helper()
	return sandboxFrom(t, repoRoot(t), files...)
}

func sandboxFrom(t *testing.T, src string, files ...string) string {
	t.Helper()
	dir := gitRepo(t, "main")
	for _, f := range append([]string{"scripts/harness/layout.sh", layoutFile}, files...) {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			continue // a caller naming the layout files too
		}
		place(t, filepath.Join(src, f), filepath.Join(dir, f))
	}
	return dir
}

// gitRepo returns a new repository (symlinks resolved) on branch.
func gitRepo(t *testing.T, branch string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "init", "-q", "--template=", "-b", branch)
	return dir
}

// linkRepo makes a git repo holding files (path → lines); untracked files count, as in the sensors.
func linkRepo(t *testing.T, files map[string][]string) string {
	t.Helper()
	root := gitRepo(t, "main")
	for p, lines := range files {
		writeLines(t, root, p, lines...)
	}
	return root
}

// add appends lines to a file of the repo, creating it.
func add(t *testing.T, root, p string, lines ...string) {
	t.Helper()
	f := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
}

// replace rewrites a file of the repo with old replaced by new.
func replace(t *testing.T, root, p, old, new string) {
	t.Helper()
	f := filepath.Join(root, p)
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// templateLayout is the template's scripts/harness/layout.env, without comments.
var templateLayout = []string{
	"API_DIR=apps/api",
	"SPEC=api/openapi.yaml",
	"MIGRATIONS_DIR=apps/api/db/migrations",
	"QUERIES_DIR=apps/api/db/queries",
	"API_CLIENT_DIR=packages/api-client",
	"WEB_GLOBS=apps/*:packages/*",
	"GENERATED_GLOBS=*.gen.go:apps/api/internal/*/store/*:packages/api-client/src/gen/*:docs/generated/*",
	"PRODUCT_GLOBS=apps/*:api/*",
	"LAYER_GLOB=internal/*/*",
	"STACK=go:db:web:ios",
	"IOS_DIR=apps/ios",
}

// withLayout is templateLayout with each key, value pair of kv set ("" drops the key).
func withLayout(kv ...string) []string {
	set := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		set[kv[i]] = kv[i+1]
	}
	var out []string
	for _, l := range templateLayout {
		k, _, _ := strings.Cut(l, "=")
		switch v, ok := set[k]; {
		case !ok:
			out = append(out, l)
		case v != "":
			out = append(out, k+"="+v)
		}
	}
	return out
}

// protectedList is the protected-paths.txt of templateRepo: the harness's own tests and fixtures are in it.
var protectedList = []string{"# harness files", "apps/api/tools/harness/* config", "scripts/harness/* config", "AGENTS.md"}

// templateRepo is a linkRepo with the template's layout and protected paths plus files (path → lines).
func templateRepo(t *testing.T, files map[string][]string) string {
	t.Helper()
	all := map[string][]string{layoutFile: templateLayout, "scripts/harness/protected-paths.txt": protectedList}
	for p, lines := range files {
		all[p] = lines
	}
	return linkRepo(t, all)
}

// gitT runs git in dir as a fixed author with no signing and no background maintenance, and fails the test when
// git fails. A commit otherwise starts a detached "git maintenance run", whose lock file copyOf can list and then
// not find. Go tests run git only through it, execIn and execInput; testscript scripts run it with their own exec.
func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitEnvT(t, dir, nil, args...)
}

// gitEnvT is gitT with the variables env added to the environment, such as fixed commit dates.
func gitEnvT(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@localhost",
		"-c", "commit.gpgsign=false", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "--no-verify", "-m", msg)
}

// writeLines writes lines to the repo file p, creating its directories.
func writeLines(t *testing.T, root, p string, lines ...string) {
	t.Helper()
	f := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// linkHarness puts the test binary into the sandbox dir as .bin/harness; TestMain then runs it as the harness.
func linkHarness(t *testing.T, dir string) {
	t.Helper()
	linkTestBinary(t, filepath.Join(dir, ".bin", "harness"))
}

// linkTestBinary puts the test binary at dst; TestMain runs it as what dst's name says.
func linkTestBinary(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	place(t, exe, dst)
}

// place puts the file src at dst. An executable is hardlinked: macOS assesses every newly written executable on
// its first exec, about 0.35 s each (exec plan 0002). A data file is copied, and so is an executable when the
// link fails (another volume). A link writes through to src: call own before writing to it; TestMain fails the
// run otherwise.
func place(t *testing.T, src, dst string) {
	t.Helper()
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o100 != 0 && os.Link(src, dst) == nil {
		if _, ok := linked.Load(src); !ok {
			sum, err := checksum(src)
			if err != nil {
				t.Fatal(err)
			}
			linked.LoadOrStore(src, sum)
		}
		return
	}
	if err := copyFile(src, dst, info.Mode()); err != nil {
		t.Fatal(err)
	}
}

// own replaces a sandboxed file with a private copy (same content and mode), breaking its hardlink to the real
// file before a test writes to it.
func own(t *testing.T, file string) {
	t.Helper()
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(file, file+".own", info.Mode()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".own", file); err != nil {
		t.Fatal(err)
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// testEnv is the test process's environment without any HARNESS_* setting, BASE_REF, PR_TITLE or a PR label's
// waiver, with env added (env wins). A caller's or CI's settings cannot reach a test: no latency budgets (a loaded
// machine must not add warnings to tested output), no scope or stack override, like scripts/test/helpers.bash, no
// HARNESS_EDIT (a human's session would let every protect-harness case through), no HARNESS_ROOT or BASE_REF from
// the CI job, no NO_SPEC_NEEDED or BREAKING_CHANGE_APPROVED (each would pass a case that expects a finding).
func testEnv(env ...string) []string {
	var all []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(k, "HARNESS_") && !slices.Contains(testEnvDropped, k) {
			all = append(all, kv)
		}
	}
	return append(append(all, "HARNESS_BUDGETS=/dev/null"), env...)
}

var testEnvDropped = []string{"BASE_REF", "PR_TITLE", "NO_SPEC_NEEDED", "BREAKING_CHANGE_APPROVED"}

// wantFindings fails unless check printed exactly want (nothing when want is empty) and reported it.
func wantFindings(t *testing.T, check func(io.Writer) (bool, error), want []string) {
	t.Helper()
	var out bytes.Buffer
	bad, err := check(&out)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 {
		if bad || out.Len() != 0 {
			t.Fatalf("want no findings, got bad=%v:\n%s", bad, out.String())
		}
		return
	}
	if got := strings.TrimSuffix(out.String(), "\n"); !bad || got != strings.Join(want, "\n") {
		t.Fatalf("got bad=%v:\n%s\nwant:\n%s", bad, got, strings.Join(want, "\n"))
	}
}

// testWorld is the world of an in-process subcommand: testEnv(env...) as its environment, both for lookupEnv and
// the processes it runs, the test's working directory, empty stdin, stdout into out and stderr to the test's.
func testWorld(t *testing.T, out io.Writer, env ...string) world {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	environ := testEnv(env...)
	return world{stdin: strings.NewReader(""), stdout: out, stderr: os.Stderr, lookupEnv: lookupIn(environ), environ: environ, cwd: cwd}
}

// execIn runs a file in dir with testEnv(env...) and returns its exit code and combined output. execInput also
// gives it stdin and returns its two outputs apart.
func execIn(t *testing.T, dir string, env []string, name string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := exitCode(t, startIn(t, dir, env, "", &out, &out, name, args...))
	return code, out.String()
}

func execInput(t *testing.T, dir string, env []string, stdin, name string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = exitCode(t, startIn(t, dir, env, stdin, &out, &errOut, name, args...))
	return code, out.String(), errOut.String()
}

// startIn starts what execIn and execInput run; exitCode waits for it.
func startIn(t *testing.T, dir string, env []string, stdin string, stdout, stderr io.Writer, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, testEnv(env...), strings.NewReader(stdin), stdout, stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return cmd
}

func exitCode(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	var exit *exec.ExitError
	if err := cmd.Wait(); err != nil && !errors.As(err, &exit) {
		t.Fatalf("%s: %v", cmd.Path, err)
	}
	return cmd.ProcessState.ExitCode()
}

// keyOf is root's key, taken with env.
func keyOf(t *testing.T, root string, env ...string) treeKey {
	t.Helper()
	k, err := testWorld(t, &bytes.Buffer{}, env...).treeKey(root)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// stampRepo is a template repo on branch work with one commit, the same as main's.
func stampRepo(t *testing.T, files map[string][]string) string {
	t.Helper()
	root := templateRepo(t, files)
	writeLines(t, root, ".gitignore", ".bin/", ".cache/")
	commitAll(t, root, "start")
	gitT(t, root, "checkout", "-q", "-b", "work")
	return root
}

// TestSandbox checks the sandbox helper itself (exec plan 0005, A2): executables are the real files, a write
// through one is caught, and own breaks the link.
func TestSandbox(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	dir := sandbox(t, "scripts/git-hooks/commit-msg", "docs/harness/rules.md")
	for f, same := range map[string]bool{"scripts/git-hooks/commit-msg": true, "scripts/harness/layout.sh": true,
		"docs/harness/rules.md": false, layoutFile: false} {
		real, err := os.Stat(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		boxed, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(real, boxed) != same {
			t.Errorf("%s: same file as the real one is %v, want %v", f, !same, same)
		}
	}

	tool := func(name string) (src, dst string) {
		src = filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(src, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		dst = filepath.Join(dir, name)
		place(t, src, dst)
		t.Cleanup(func() { linked.Delete(src) }) // t.TempDir removes src
		return src, dst
	}
	src, dst := tool("written-through")
	if err := os.WriteFile(dst, []byte("changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := writtenThrough(); !slices.Contains(got, src) {
		t.Errorf("writtenThrough() = %v, want it to hold %s", got, src)
	}

	src, dst = tool("owned")
	own(t, dst)
	if err := os.WriteFile(dst, []byte("changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := writtenThrough(); slices.Contains(got, src) {
		t.Errorf("writtenThrough() = %v after own, want it without %s", got, src)
	}
}
