package main

// unchanged: the scope gate (rules.md#harness-scope, ADR 0013). Exit 0 when a sensor may be skipped because none
// of its inputs changed, 1 when it must run.
//
//	harness unchanged <pathspec>...   (Makefile: lint-harness, test-harness, the sh_sensor macro, …; affected)
//
// Skips only in HARNESS_SCOPE=changed (the default, make check); make check-all and CI export HARNESS_SCOPE=full
// and run everything. A change is anything between the merge base (merge-base) and the working tree, staged or
// not, plus untracked files, in the given pathspecs or in any harness file (protected-paths.txt): a harness change
// can alter what every sensor does. The pathspecs and protected-paths.txt are those of the repo's top level, from
// whatever directory it runs (a fixture's own protected-paths.txt never counts). Fails closed: no merge base, no
// protected-paths.txt or any git error means run.

import (
	"path/filepath"
	"strings"
)

func init() {
	commands.register(command{name: "unchanged", usage: "harness unchanged <pathspec>...",
		about: "exit 0 when no file of the pathspecs and no harness file changed since the merge base (the scope " +
			"gate of make check), 1 otherwise: the Makefile, the shell sensors, ci.yml",
		run: func(w world, args []string) int {
			if len(args) == 0 {
				return exitBadArgs
			}
			if unchanged(w, w.cwd, args) {
				return 0
			}
			return 1
		}})
}

// unchanged reports whether a sensor reading pathspecs in the repo that holds dir may be skipped.
func unchanged(w world, dir string, pathspecs []string) bool {
	if !scopeChanged(w) {
		return false
	}
	top, err := w.git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	root := strings.TrimSuffix(string(top), "\n")
	base, err := w.mergeBase(root, w.getenv("BASE_REF"))
	if err != nil {
		return false
	}
	protected, err := protectedPaths(filepath.Join(root, protectedPathsFile))
	if err != nil {
		return false
	}
	specs := append([]string{"--"}, pathspecs...)
	for _, p := range protected {
		specs = append(specs, p.pattern)
	}
	if _, err := w.git(root, append([]string{"diff", "--quiet", base}, specs...)...); err != nil {
		return false
	}
	untracked, err := w.lsFiles(root, append([]string{"-o", "--exclude-standard"}, specs...)...)
	return err == nil && len(untracked) == 0
}

// scopeChanged reports whether HARNESS_SCOPE is `changed`, the only scope that may skip a sensor (empty means
// changed).
func scopeChanged(w world) bool {
	scope := w.getenv("HARNESS_SCOPE")
	return scope == "" || scope == "changed"
}
