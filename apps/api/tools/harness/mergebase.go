package main

// merge-base: the base commit of the diff-based sensors (ADR 0014), for the shell that still needs one
// (contract-check.sh, migrations-append-only.sh, check-specs.sh, trivy.sh). The Go sensors call world.mergeBase
// directly. The Makefile's BASE_REF mirrors --ref in plain git (make expands it before it can build the binary);
// TestMakeBaseRefIsMergeBaseRef keeps the two in step.
//
//	harness merge-base --ref   prints the default BASE_REF: origin/main if it exists, else main
//	harness merge-base         prints the merge base of HEAD with $BASE_REF (default: --ref)
//
// Both run git in the working directory. Fails closed (exit 2, the reason on stderr): a sensor that cannot find
// its base would compare nothing and pass.

import "fmt"

func init() {
	commands.register(command{name: "merge-base", usage: "harness merge-base [--ref]",
		about: "the merge base of HEAD with BASE_REF, or with --ref the default BASE_REF: for the shell sensors " +
			"that diff against the base",
		run: func(w world, args []string) int {
			switch {
			case len(args) == 1 && args[0] == "--ref":
				fmt.Fprintln(w.stdout, w.defaultRef(w.cwd))
				return 0
			case len(args) != 0:
				return exitBadArgs
			}
			base, err := w.mergeBase(w.cwd, w.getenv("BASE_REF"))
			if err != nil {
				fmt.Fprintln(w.stderr, err)
				return 2
			}
			fmt.Fprintln(w.stdout, base)
			return 0
		}})
}
