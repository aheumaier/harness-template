package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// world is everything a subcommand reads from outside its arguments (ADR 0045): run builds it from the process,
// a test builds its own, so subcommands run in-process and in parallel. Nothing else reads the environment or the
// working directory. A <root> argument is resolved with abs too.
//
// The environment is two fields because a testscript world can look a variable up but not list them: run and
// testWorld build lookupEnv from environ (lookupIn).
type world struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	lookupEnv      func(key string) (string, bool) // the environment the subcommand reads
	environ        []string                        // the environment of the processes it runs (git)
	cwd            string                          // where relative paths start
	ctx            context.Context                 // when set, its end ends the processes and all they started
}

func (w world) getenv(key string) string {
	v, _ := w.lookupEnv(key)
	return v
}

// isMakeVar reports whether an environment variable is one make passes down or reads its flags from: a child
// that runs its own make must not inherit a caller's (stop-gate, agent-evals).
func isMakeVar(name string) bool {
	return strings.HasPrefix(name, "MAKE") || name == "MFLAGS" || name == "GNUMAKEFLAGS"
}

// lookupIn is os.LookupEnv on environ: the last entry of a key wins, as for exec.Cmd.
func lookupIn(environ []string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		for _, kv := range slices.Backward(environ) {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v, true
			}
		}
		return "", false
	}
}

// harnessRoot is the tree a git-reading sensor checks, made absolute: HARNESS_ROOT when set (CI runs the base
// branch's binary on the PR head, harness-integrity.yml), else root. HARNESS_ROOT is the change under review:
// a sensor reads its own config (layout.env, protected-paths.txt) from root, never from harnessRoot, or the
// change would rewrite the rules that gate it (integrity-check's own and root).
func (w world) harnessRoot(root string) (string, error) {
	if r := w.getenv("HARNESS_ROOT"); r != "" {
		return w.abs(r)
	}
	return w.abs(root)
}

// abs is p joined to the working directory when it is relative; an error when there is none (run could not
// read it).
func (w world) abs(p string) (string, error) {
	switch {
	case filepath.IsAbs(p):
		return p, nil
	case w.cwd == "":
		return "", fmt.Errorf("%s: no working directory to resolve the relative path against", p)
	}
	return filepath.Join(w.cwd, p), nil
}

// command is exec.Command for the world: name is looked up in its PATH, not the process's, and the process gets
// its environment and starts in its working directory. A name that is not found fails when the command starts,
// as with exec.Command.
func (w world) command(name string, args ...string) *exec.Cmd {
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env, cmd.Dir = w.environ, w.cwd
	if !strings.Contains(name, string(filepath.Separator)) {
		cmd.Path, cmd.Err = lookPath(name, w.environ)
	}
	if w.ctx != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { endGroup(cmd.Process.Pid); return nil }
		cmd.WaitDelay = killGrace // for a pipe that a process outside the group keeps open
	}
	return cmd
}

// killGrace is the time a process group gets to end on TERM.
const killGrace = 2 * time.Second

// endGroup ends a process group: TERM, and KILL when a process is left after killGrace. Signalling a group that is
// gone is an error (ESRCH, EPERM on macOS for zombies; on Linux a zombie nobody reaps costs the whole killGrace).
func endGroup(pgid int) {
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	for end := time.Now().Add(killGrace); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if syscall.Kill(-pgid, 0) != nil {
			return
		}
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// lookPath finds an executable name in environ's PATH (its last PATH=, the one exec.Cmd passes on), with
// exec.LookPath's test of each candidate (one this user may run). Relative PATH entries are skipped, as
// exec.LookPath refuses what they find (exec.ErrDot).
func lookPath(name string, environ []string) (string, error) {
	dirs, _ := lookupIn(environ)("PATH")
	for _, dir := range filepath.SplitList(dirs) {
		if filepath.IsAbs(dir) {
			if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return p, nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// git runs git in root and returns its stdout; git's stderr goes to the world's.
func (w world) git(root string, args ...string) ([]byte, error) {
	cmd := w.command("git", append([]string{"-C", root, "-c", "core.quotePath=false"}, args...)...)
	cmd.Stderr = w.stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}

// gitFiles is gitKnown without skippedPath (paths under fixtures/ or node_modules/).
func (w world) gitFiles(root string, pathspecs ...string) ([]string, error) {
	known, err := w.gitKnown(root, pathspecs...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range known {
		if !skippedPath.MatchString(f) {
			files = append(files, f)
		}
	}
	return files, nil
}

// gitKnown lists tracked and untracked, not ignored files matching the pathspecs, without tracked files
// deleted from the working tree (`rm docs/x.md` leaves them in ls-files -c): their links are gone, and links
// to them are reported where they are.
func (w world) gitKnown(root string, pathspecs ...string) ([]string, error) {
	return w.lsFiles(root, append([]string{"-co", "--exclude-standard", "--"}, pathspecs...)...)
}

// lsFiles runs git ls-files with args and keeps the files that still exist in the working tree.
func (w world) lsFiles(root string, args ...string) ([]string, error) {
	out, err := w.git(root, append([]string{"ls-files", "-z"}, args...)...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, f)); err == nil {
			files = append(files, f)
		}
	}
	return files, nil
}

// isCommit reports whether ref names a commit in root.
func (w world) isCommit(root, ref string) bool {
	return w.command("git", "-C", root, "rev-parse", "-q", "--verify", ref+"^{commit}").Run() == nil
}

// defaultRef is the BASE_REF when none is set: origin/main if it exists in root, else main.
func (w world) defaultRef(root string) string {
	if w.isCommit(root, "origin/main") {
		return "origin/main"
	}
	return "main"
}

// baseRef is the ref the branch is compared with: ref when set, else defaultRef.
func (w world) baseRef(root, ref string) (string, error) {
	if _, err := lookPath("git", w.environ); err != nil { // else every ref below would read as missing
		return "", err
	}
	if ref == "" {
		ref = w.defaultRef(root)
	}
	if !w.isCommit(root, ref) {
		return "", fmt.Errorf("BASE_REF '%s' is not a commit in this clone: fetch it (git fetch origin main) or pass BASE_REF=<branch|sha>.", ref)
	}
	return ref, nil
}

// mergeBase is `harness merge-base` in root: the merge base of HEAD with baseRef. A sensor that cannot find its
// base would compare nothing and pass.
func (w world) mergeBase(root, ref string) (string, error) {
	ref, err := w.baseRef(root, ref)
	if err != nil {
		return "", err
	}
	out, err := w.command("git", "-C", root, "merge-base", "HEAD", ref).Output()
	if err != nil {
		return "", fmt.Errorf("HEAD and BASE_REF '%s' have no merge base: fetch full history (git fetch --unshallow; CI: actions/checkout with fetch-depth: 0).", ref)
	}
	return strings.TrimSpace(string(out)), nil
}
