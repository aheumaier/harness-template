package main

// contract-check (api-no-breaking-change, make contract-check, contract-gate.yml): the OpenAPI contract (SPEC in
// layout.env) against its copy at the merge base with BASE_REF, judged by oasdiff breaking at level ERR.
//
//	harness contract-check <root>
//
// <root> holds the config (layout.env: SPEC, CONTRACT_CONSUMERS); the spec and the commits are read from
// HARNESS_ROOT when set (CI runs the base branch's binary on the PR head), else from <root>. Exit 0 when the spec
// is new at the base or changes compatibly; 1 when it breaks clients (oasdiff exit 1) or has an external `$ref`
// (oasdiff would follow it, and a change in that file would not count as a spec change in contract-gate.yml);
// 2 when the base cannot be found, git cannot read the base's spec, or oasdiff cannot compare the two (any other
// exit, e.g. 102: cannot load).
// BREAKING_CHANGE_APPROVED=1 (CI: the breaking-change-approved PR label, set by a human) still prints oasdiff's
// findings but exits 0. A break also names CONTRACT_CONSUMERS, the repos that vendor this contract, which the
// approval must cover (ADR 0037). oasdiff's own output goes to stdout and stderr as it prints it, the verdict
// lines to stderr.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func init() {
	commands.register(command{name: "contract-check", usage: "harness contract-check <root>",
		about: "api-no-breaking-change: oasdiff breaking against the merge base (make contract-check, contract-gate.yml; " +
			"env BASE_REF, HARNESS_ROOT, BREAKING_CHANGE_APPROVED)",
		run: func(w world, args []string) int {
			if len(args) != 1 {
				return exitBadArgs
			}
			own, err := w.abs(args[0])
			if err == nil {
				var root string
				if root, err = w.harnessRoot(own); err == nil {
					return contractCheck(w, own, root)
				}
			}
			fmt.Fprintf(w.stderr, "harness contract-check: %v\n", err)
			return 2
		}})
}

// contractCheck reads SPEC and CONTRACT_CONSUMERS from own's layout and judges the spec in root, where it runs
// git and oasdiff; it returns the exit code.
func contractCheck(w world, own, root string) int {
	l, err := loadLayout(w, own)
	if err != nil {
		fmt.Fprintf(w.stderr, "harness contract-check: %v\n", err)
		return 2
	}
	w.cwd = root // the spec is named relative to root in every finding, as oasdiff and spec-refs print it
	spec := l.get("SPEC")
	ref, base, ok := contractCheckBase(w, root)
	if !ok {
		return 2
	}
	if code, ok := contractCheckRefs(w, spec); !ok {
		return code
	}
	// A spec the base does not have is new, so nothing can break. The script read any failure of `git cat-file -e`
	// as that; a git error here fails closed instead (contract-gate.yml fetches both sides in full).
	listed, err := w.git(root, "ls-tree", "--name-only", base, "--", spec)
	if err != nil {
		fmt.Fprintf(w.stderr, "harness contract-check: %v\n", err)
		return 2
	}
	if len(listed) == 0 {
		return 0
	}
	status, err := contractCheckOasdiff(w, root, base, spec)
	if err != nil {
		fmt.Fprintf(w.stderr, "harness contract-check: %v\n", err)
		return 2
	}
	return contractCheckVerdict(w, l, status, spec, ref, base)
}

// contractCheckBase is BASE_REF (default: origin/main, else main) and the merge base of root's HEAD with it; when
// there is none it prints why and reports false.
func contractCheckBase(w world, root string) (ref, base string, ok bool) {
	ref, err := w.baseRef(root, w.getenv("BASE_REF"))
	if err == nil {
		base, err = w.mergeBase(root, ref)
	}
	if err != nil {
		fmt.Fprintln(w.stderr, err)
		fmt.Fprintln(w.stderr, "contract-check: could not find the merge base with BASE_REF (reason above)")
		return "", "", false
	}
	return ref, base, true
}

// contractCheckRefs keeps the contract one file with internal refs only: oasdiff would follow an external $ref
// (URL or path) from the PR's spec. It prints the findings and reports false with the exit code when there is
// any (1) or the spec cannot be read (2).
func contractCheckRefs(w world, spec string) (int, bool) {
	bad, err := specRefs(w, []string{spec})
	if err != nil { // ifs, not a switch: go test -cover counts no block for a case line, so mutation-gate could not see its test
		fmt.Fprintf(w.stderr, "harness spec-refs: %v\n", err)
		fmt.Fprintf(w.stderr, "[api-no-breaking-change] cannot check the $refs of %s (above).\n", spec)
		return 2, false
	}
	if bad {
		fmt.Fprintf(w.stderr, "[api-no-breaking-change] %s has an external $ref (above): keep the contract in one file, refs as '#/...'.\n", spec)
		return 1, false
	}
	return 0, true
}

// contractCheckVerdict turns oasdiff's exit status into contract-check's, with its line on stderr.
func contractCheckVerdict(w world, l layout, status int, spec, ref, base string) int {
	switch status {
	case 0:
		return 0
	case 1:
		if consumers := l.list("CONTRACT_CONSUMERS"); len(consumers) > 0 {
			fmt.Fprintf(w.stderr, "[api-no-breaking-change] repos that vendor this contract (CONTRACT_CONSUMERS), which the approval must cover: %s\n",
				strings.Join(consumers, " "))
		}
		if w.getenv("BREAKING_CHANGE_APPROVED") == "1" {
			fmt.Fprintln(w.stderr, "[api-no-breaking-change] breaking change approved by a human (breaking-change-approved); migrate the clients.")
			return 0
		}
		fmt.Fprintf(w.stderr, "[api-no-breaking-change] %s breaks clients compared to %s (%s).\n", spec, ref, base)
		return 1
	}
	// Not a verdict, so the human label cannot approve it.
	fmt.Fprintf(w.stderr, "[api-no-breaking-change] cannot compare %s with %s (%s): oasdiff exit %d (above). Make both load with oasdiff breaking, then rerun.\n",
		spec, ref, base, status)
	return 2
}

// contractCheckOasdiff writes spec at base to a temporary .yaml file (oasdiff picks the parser by extension) and
// runs oasdiff breaking from it to spec in root, its output passed through; it returns oasdiff's exit code, 127
// when it cannot start (the shell's "not found"), -1 when a signal ended it.
func contractCheckOasdiff(w world, root, base, spec string) (int, error) {
	text, err := w.git(root, "show", base+":"+spec)
	if err != nil {
		return 0, err
	}
	f, err := os.CreateTemp(w.getenv("TMPDIR"), "base-openapi.*.yaml")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return 0, err
	}
	cmd := w.command("oasdiff", "breaking", f.Name(), spec, "--fail-on", "ERR", "--format", "text")
	cmd.Stdout, cmd.Stderr = w.stdout, w.stderr
	var exit *exec.ExitError
	err = cmd.Run()
	if err == nil { // an if, not a case: see contractCheckRefs
		return 0, nil
	}
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	fmt.Fprintf(w.stderr, "harness contract-check: %v\n", err)
	return 127, nil
}
