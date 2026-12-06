// Command harness holds the parts of the harness hooks and sensors that parse input (ADR 0012), plus the
// one-shot template rename, which needs the same portable file handling, and the harness logic ported from
// shell (ADR 0045). It is built into .bin/harness by make (setup, check); `harness help` lists the subcommands
// and their callers.
//
// Each subcommand lives in its own file and registers itself from init() (command.go). Exit 2 is a block (or
// unusable input) for Claude Code; the hooks pass it on. Sensors exit 1 on findings and 2 when they cannot run.
// A usage error (an unknown subcommand, a wrong argument) exits 64, which the wrappers and git hooks read as a
// stale binary (ADR 0045).
//
// # Stable surface
//
// A product's own subcommand is one more file of this package. It may use the names below; a template change
// to any of them is a breaking change and says so in its PR:
//
//   - command.go: the command type (name, usage, about, run), commands.register, sensor and rootSensor,
//     errUsage, exitBadArgs, the finding type, printFinding. A wrong call returns exitBadArgs (dispatch prints the
//     usage text); exitUsage (main.go) directly is only for a command that prints its own reason, as hook-input
//     does;
//   - world.go: the world type (stdin, stdout, stderr, lookupEnv, environ, cwd, ctx), lookupIn, and the methods
//     getenv, harnessRoot, abs, command, git, gitFiles, gitKnown, lsFiles, baseRef, mergeBase. A subcommand reads
//     the environment and the working directory only through its world, never through os; rootSensor and hookGuard
//     hand it <root> made absolute. A world is built by run or a test helper, lookupEnv always from environ
//     except where testscript cannot list its variables (scriptWorld);
//   - layout.go: loadLayout and parseLayout, the layout type and its methods get, list, has, apiPath, apiPrefix and
//     domainsDir, and isDomainDir;
//   - hookinput.go: parseHookInput and the hookInput type; hook.go: hookGuard, blockf, set, physicalDir and
//     segments;
//   - paths.go: rulesFile, protectedPathsFile, fixturesDir, skippedPath, specDirRE, commentRE, generatedGoRE,
//     packageClauseRE, generatedGo, generatedHeader, the protectedPath type, protectedPaths, pathspecMatch, pathspecMatchFold, matchesAny, matchesAnyFold, isRegular, resolveExisting;
//   - diff.go: the change type, diffLines, changes, splitLines;
//   - json.go: readJSON, pointer, jsonOf;
//   - treekey.go: the treeKey type, its methods source, stamped and stamp, greenStamp, noBase, stampHolds and
//     writeStamp (a stamp file holding any key), and the world methods treeKey, workingTree, contentHash and
//     fileSum (ADR 0048);
//   - markdown.go: markdown, plainText, hasLine, the ruleHeading type and ruleHeadings;
//   - in tests, helpers_test.go: testWorld builds a world from testEnv (the process's environment without a
//     caller's HARNESS_*, BASE_REF and PR_TITLE, plus the test's variables); runTest and runHook dispatch a
//     subcommand in it and set nothing in the process, so every test but TestRunPhysicalCwd (it tests run
//     itself) calls t.Parallel(). payload builds a hook payload and wantFindings checks a sensor's output.
//     In fakes_test.go, wantRun checks a subcommand's exit code and output, and fakesOnPath puts the test binary
//     on PATH as named fakes.
//     sandbox, sandboxFrom, place, own, linkHarness and repoRoot build a copy of the repo; gitRepo, linkRepo, stampRepo,
//     templateRepo, templateLayout, withLayout, protectedList, gitT, commitAll, writeLines, add and replace build a
//     git repo. keyOf takes such a repo's treeKey.
//     Go tests run git and other programs only through gitT, execIn, execInput and startIn (with exitCode);
//     testscript scripts use their own exec. helpers_test.go's other names (copyFile, checksum, writtenThrough,
//     linked) are the sandbox's own.
//
// A name two subcommands use lives in one of these shared files, not in either subcommand's file. The exceptions
// are a subcommand's own subject that others read: layout.go's layout, testfile.go's productTests,
// loadProductTests and testFilePathspecs (the one test-file predicate, ADR 0036) and skipsTest, and what
// mutation-gate reads to judge the same mutants on fewer lines (ADR 0051): mutation.go's mutable, mutationOut,
// changedFiles, selectMutable, nestedModules, mutablePkg, mutateFiles, strykerOpts and gremlinsTestsOwn,
// mutationstryker.go's strykerFingerprint, mutationreport.go's mutantRow and readMutants,
// crap.go's goPackage and goPackageFiles, and integritycheck.go's reasonRE (the one suppression reason).
package main

import (
	"io"
	"os"
	"path/filepath"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// exitUsage is the exit code of a usage error.
const exitUsage = 64

// run is the only place that reads the process's environment and working directory: it puts them into the
// world every subcommand gets.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd() // "" when unreadable: a relative path then fails (world.abs) or blocks
	if p, err := filepath.EvalSymlinks(cwd); err == nil && cwd != "" {
		cwd = p // world.abs cleans `..` lexically; on $PWD through a symlink that would name another tree
	}
	environ := os.Environ()
	w := world{stdin: stdin, stdout: stdout, stderr: stderr, lookupEnv: lookupIn(environ), environ: environ, cwd: cwd}
	return commands.dispatch(w, args)
}
