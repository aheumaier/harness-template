package main

// affected: the affected set the scoped sensors of make check run on (rules.md#harness-scope, ADR 0014, exec plan
// 0002 phase 2), for the Makefile's scoped macro.
//
//	harness affected go    the Go packages of API_DIR to lint and test, as ./dir relative to API_DIR
//	harness affected web   the JS workspaces to lint and cruise, as dirs relative to the repo
//
// Exit 0: the affected set, one per line, sorted; empty means no input of these sensors changed, and the macro
// skips the sensor. Exit 1, with nothing on stdout: run on everything. The change set is everything between the
// merge base (merge-base) and the working tree plus untracked files, Markdown aside. A changed package or
// workspace pulls in everything that depends on it: a changed type can break its importers, and the type-aware
// ESLint rules and the Go compiler judge the importer.
//
// Everything runs (exit 1) in any scope but `changed` (make check-all, CI); when a harness file, a go.mod, go.sum,
// go.work or go.work.sum, a package.json, the lockfile or the workspace config changed; on a changed non-Go file
// under API_DIR (an embedded file, a migration; with API_DIR=. any non-Go file); on a changed .go file outside
// API_DIR or outside a current package (deleted or tagged out); on a changed JS/TS/JSON file outside a workspace
// (but not in an asset catalog of IOS_DIR, the iOS app, when STACK has ios); and on any error (no merge base,
// layout.env invalid, `go list` or `turbo` failing).
// It runs in the working directory, the repo root for the Makefile.

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// errRunAll means the set cannot be narrowed safely: the caller runs the sensor on everything.
var errRunAll = errors.New("run on everything")

var (
	// turboPathRE takes a workspace path from a line of `turbo ls --output=json`; the greedy `.*` takes the
	// line's last one, as sed does.
	turboPathRE = regexp.MustCompile(`^.*"path": *"([^"]*)"`)
	// webCodeRE is a file ESLint or a tsconfig reads.
	webCodeRE = regexp.MustCompile(`\.(js|mjs|cjs|jsx|ts|tsx|mts|cts|json)$`)
)

func init() {
	commands.register(command{name: "affected", usage: "harness affected go|web",
		about: "the Go packages (go) or JS workspaces (web) a change affects, with their dependents, one per line; " +
			"empty when none, exit 1 to run on everything: the Makefile's scoped macro (make check)",
		run: func(w world, args []string) int {
			if len(args) != 1 || (args[0] != "go" && args[0] != "web") {
				return exitBadArgs
			}
			set, err := affected(w, w.cwd, args[0])
			if err != nil {
				if !errors.Is(err, errRunAll) {
					fmt.Fprintf(w.stderr, "harness affected: %v\n", err)
				}
				return 1
			}
			for _, s := range set {
				fmt.Fprintln(w.stdout, s)
			}
			return 0
		}})
}

// affected is the sorted affected set of kind (go or web) in root. Any error means run on everything: errRunAll
// when there is nothing to tell (the tools said it on stderr, or the change is one that runs everything).
func affected(w world, root, kind string) ([]string, error) {
	l, err := loadLayout(w, root)
	if err != nil {
		return nil, err
	}
	if !unchanged(w, root, []string{"*go.mod", "*go.sum", "*go.work", "*go.work.sum", "*package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "turbo.json"}) {
		return nil, errRunAll
	}
	base, err := w.mergeBase(root, w.getenv("BASE_REF"))
	if err != nil {
		return nil, errRunAll
	}
	changed, err := changedSince(w, root, base)
	if err != nil {
		return nil, errRunAll
	}
	var set []string
	if kind == "go" {
		set, err = goPackages(w, root, l, changed)
	} else {
		set, err = webWorkspaces(w, root, l, changed)
	}
	slices.Sort(set)
	return set, err
}

// changedSince lists the files changed between base and the working tree, staged or not, and the untracked ones,
// without Markdown, which feeds none of the scoped sensors. --no-renames: a moved file counts at its old path too.
func changedSince(w world, root, base string) ([]string, error) {
	diff, err := w.git(root, "diff", "--name-only", "--no-renames", "-z", base, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := w.lsFiles(root, "-o", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range append(strings.Split(string(diff), "\x00"), untracked...) {
		if f != "" && !strings.HasSuffix(f, ".md") {
			files = append(files, f)
		}
	}
	return files, nil
}

// goPackages is the go set: the packages of API_DIR's module with a changed .go file, and every package whose
// code or tests import one of them. A changed .go file outside API_DIR runs everything: the module may compile it
// (a replace directory, a linked file). The harness's own modules under tools/ are harness files, which run
// everything before this.
func goPackages(w world, root string, l layout, changed []string) ([]string, error) {
	var files []string
	for _, f := range changed {
		rel, ok := strings.CutPrefix(f, l.apiPrefix())
		if !ok {
			if strings.HasSuffix(f, ".go") {
				return nil, errRunAll
			}
			continue
		}
		if !strings.HasSuffix(rel, ".go") {
			return nil, errRunAll
		}
		files = append(files, rel)
	}
	if len(files) == 0 {
		return nil, nil
	}
	dir := filepath.Join(root, l.get("API_DIR"))
	mod, err := goOutput(w, dir, "list", "-m")
	if err != nil || mod == "" || strings.Contains(mod, "\n") { // a workspace of several modules: no single root
		return nil, errRunAll
	}
	// -test adds the test variants (`p [p.test]`, `p_test [p.test]`, `p.test`): their Deps carry the imports of the
	// tests. Deps is transitive, so one listing finds every package that depends on a changed one.
	listing, err := goOutput(w, dir, "list", "-test", "-f", `{{.ImportPath}}|{{join .Deps "|"}}`, "./...")
	if err != nil {
		return nil, errRunAll
	}
	return dependents(mod, files, splitLines([]byte(listing)))
}

// goOutput runs go in dir and returns its stdout without trailing newlines; go's stderr goes to the world's.
func goOutput(w world, dir string, args ...string) (string, error) {
	cmd := w.command("go", args...)
	cmd.Dir, cmd.Stderr = dir, w.stderr
	out, err := cmd.Output()
	return strings.TrimRight(string(out), "\n"), err
}

// pkgKey is the package a `go list -test` import path belongs to: p for `p`, `p [p.test]`, `p_test [p.test]` and
// `p.test`.
func pkgKey(p string) string {
	if i := strings.Index(p, " ["); i >= 0 {
		p = p[:i]
	}
	return strings.TrimSuffix(strings.TrimSuffix(p, ".test"), "_test")
}

// dependents reads the listing's `<import path>|<dep>|<dep>…` lines and returns, as ./dir relative to the
// module mod ("." for its root), every package that is or depends on the package of a changed file (relative to
// the module). A changed file whose directory is no listed package (deleted, or tagged out) is errRunAll.
func dependents(mod string, files, listing []string) ([]string, error) {
	dirs := map[string]bool{}
	for _, f := range files {
		dirs[path.Join(mod, path.Dir(f))] = true
	}
	known := map[string]bool{}
	for _, line := range listing {
		p, _, _ := strings.Cut(line, "|")
		known[pkgKey(p)] = true
	}
	for d := range dirs {
		if !known[d] {
			return nil, errRunAll
		}
	}
	hit := map[string]bool{}
	for _, line := range listing {
		fields := strings.Split(line, "|")
		if slices.ContainsFunc(fields, func(f string) bool { return dirs[pkgKey(f)] }) {
			hit[pkgKey(fields[0])] = true
		}
	}
	var set []string
	for p := range hit {
		if p == mod {
			set = append(set, ".")
		} else {
			set = append(set, "./"+strings.TrimPrefix(p, mod+"/"))
		}
	}
	return set, nil
}

// webWorkspaces is the web set: the workspaces turbo lists that hold a changed file, and every workspace that
// depends on one of them. Files under API_DIR (unless it is the repo root) are no web code.
func webWorkspaces(w world, root string, l layout, changed []string) ([]string, error) {
	all, err := turboPaths(w, root, "ls", "--output=json")
	if err != nil {
		return nil, err
	}
	workspaces := strings.Fields(all)
	var hit []string
	for _, f := range changed {
		if (l.get("API_DIR") != "." && strings.HasPrefix(f, l.apiPrefix())) || iosAsset(l, f) {
			continue
		}
		i := slices.IndexFunc(workspaces, func(ws string) bool { return strings.HasPrefix(f, ws+"/") })
		switch {
		case i >= 0 && !slices.Contains(hit, workspaces[i]):
			hit = append(hit, workspaces[i])
		case i < 0 && webCodeRE.MatchString(f): // read by ESLint or a tsconfig, in no workspace
			return nil, errRunAll
		}
	}
	if len(hit) == 0 {
		return nil, nil
	}
	args := []string{"ls"}
	for _, ws := range hit {
		args = append(args, "--filter=...{./"+ws+"}") // `...`: and its dependents
	}
	out, err := turboPaths(w, root, append(args, "--output=json")...)
	if err != nil {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// iosAsset reports whether f is in an asset catalog of the iOS app (IOS_DIR/…*.xcassets/…*.json): no web code.
// Its other JSON, JS or TS still is, as for `eslint .`. Only with ios in STACK: layout-check checks IOS_DIR only
// then.
func iosAsset(l layout, f string) bool {
	ios := l.get("IOS_DIR")
	if !l.has("ios") || ios == "" {
		return false
	}
	rest, ok := strings.CutPrefix(f, ios+"/")
	if !ok {
		return false
	}
	i := strings.Index(rest, ".xcassets/")
	return i >= 0 && strings.HasSuffix(rest[i+len(".xcassets/"):], ".json")
}

// turboPaths runs turbo in root and returns the workspace paths its JSON names, one per line; errRunAll when
// turbo fails (its stderr is dropped) or names none.
func turboPaths(w world, root string, args ...string) (string, error) {
	cmd := w.command("turbo", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", errRunAll
	}
	var paths []string
	for _, line := range splitLines(out) {
		if m := turboPathRE.FindStringSubmatch(line); m != nil {
			paths = append(paths, m[1])
		}
	}
	joined := strings.TrimRight(strings.Join(paths, "\n"), "\n")
	if joined == "" {
		return "", errRunAll
	}
	return joined, nil
}
