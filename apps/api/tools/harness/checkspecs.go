package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// check-specs: spec-kit specs (specs/NNN-slug/, written by /speckit-specify, /speckit-plan, /speckit-tasks), for
// make specs and CI's pr-conventions job.
//
// specs-structure: every specs/<dir> is a real directory named NNN-kebab-slug with a unique NNN, has spec.md, has
// plan.md once it has tasks.md, no .md in it has an open clarification (`[NEEDS CLARIFICATION: …]` from
// /speckit-specify, a plan field left as `: NEEDS CLARIFICATION`; checklists/ only names the marker), and it holds
// no OpenAPI document (the contract lives only in the layout's SPEC).
// specs-required-for-features: when a `feat` commit since the merge base with BASE_REF (or a feat PR_TITLE) changes
// product code (PRODUCT_GLOBS of layout.env) outside the harness files (protected-paths.txt), the change must also
// add or change (not just delete) a committed specs/<dir>/. NO_SPEC_NEEDED=1 (the `no-spec-needed` PR label) skips
// this rule only.
//
// <root> holds the config (layout.env, protected-paths.txt); the specs and the commits are read from HARNESS_ROOT
// (world.harnessRoot), so CI runs the base branch's binary against the PR head. Fails closed (exit 2) when the
// layout, the tree, the base or a git command cannot be read. As grep -r did, it follows no link inside a spec
// and reports a file it cannot read on stderr without failing.

const (
	checkSpecsStructureRule = "specs-structure"
	checkSpecsFeatureRule   = "specs-required-for-features"
)

var (
	checkSpecsNameRE    = regexp.MustCompile(`^([0-9]{3,})-[a-z0-9]+(-[a-z0-9]+)*$`) // specDirRE's directory name
	checkSpecsOpenRE    = regexp.MustCompile(`\[NEEDS CLARIFICATION:|: NEEDS CLARIFICATION[[:space:]]*$`)
	checkSpecsOpenAPIRE = regexp.MustCompile(`^(openapi:|[[:space:]]*"openapi"[[:space:]]*:)`)
	checkSpecsFeatRE    = regexp.MustCompile(`^feat(\([^)]*\))?!?:`)
	checkSpecsChangedRE = regexp.MustCompile(`(?m)^specs/[^/]+/`)
)

func init() {
	commands.register(rootSensor("check-specs",
		"specs-structure, specs-required-for-features: specs/ are well formed, and a feat change to product code "+
			"comes with a spec (make specs; env BASE_REF, HARNESS_ROOT, PR_TITLE, NO_SPEC_NEEDED)",
		checkSpecs))
}

// checkSpecs prints the findings of both rules to stdout and reports whether there was any.
func checkSpecs(w world, own string) (bool, error) {
	l, err := loadLayout(w, own)
	if err != nil {
		return false, err
	}
	root, err := w.harnessRoot(own)
	if err != nil {
		return false, err
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return false, fmt.Errorf("%s is not a directory to check", root)
	}
	bad := checkSpecsStructure(w, root, l.get("SPEC"))
	if w.getenv("NO_SPEC_NEEDED") == "1" {
		return bad, nil
	}
	missing, err := checkSpecsFeatures(w, own, root, l.list("PRODUCT_GLOBS"))
	return bad || missing, err
}

// checkSpecsStructure checks each specs/<dir>/ of root as bash's `specs/*/` lists them (in byte order here): no
// hidden entry, and a link only when it points to a directory. An unreadable specs/ holds nothing, as for the glob.
func checkSpecsStructure(w world, root, spec string) bool {
	entries, _ := os.ReadDir(filepath.Join(root, "specs"))
	bad, seen := false, map[string]bool{}
	for _, e := range entries {
		d := "specs/" + e.Name()
		// Ifs, not a switch: go test -cover counts no block for a case line, so mutation-gate could not see its test.
		if strings.HasPrefix(e.Name(), ".") || !checkSpecsIs(root, d, fs.FileInfo.IsDir) {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 { // CI reads an untrusted tree: never follow a link out of it
			fmt.Fprintf(w.stdout, "%s: is a symlink, not a directory [%s]\n", d, checkSpecsStructureRule)
			bad = true
			continue
		}
		bad = checkSpecsDir(w, root, d, spec, seen) || bad
	}
	return bad
}

// checkSpecsIs reports whether root's d exists and, links followed, is what it says.
func checkSpecsIs(root, d string, is func(fs.FileInfo) bool) bool {
	fi, err := os.Stat(filepath.Join(root, d))
	return err == nil && is(fi)
}

func checkSpecsRegular(fi fs.FileInfo) bool { return fi.Mode().IsRegular() }

// checkSpecsDir checks the spec directory d; seen holds the numbers of the directories before it.
func checkSpecsDir(w world, root, d, spec string, seen map[string]bool) bool {
	m := checkSpecsNameRE.FindStringSubmatch(strings.TrimPrefix(d, "specs/"))
	if m == nil {
		fmt.Fprintf(w.stdout, "%s: name is not NNN-kebab-slug (create it with /speckit-specify) [%s]\n", d, checkSpecsStructureRule)
		return true
	}
	var found []string
	if seen[m[1]] {
		found = append(found, "number "+m[1]+" is used by another spec")
	}
	seen[m[1]] = true
	found = append(found, checkSpecsFiles(root, d)...)
	for _, f := range found {
		fmt.Fprintf(w.stdout, "%s: %s [%s]\n", d, f, checkSpecsStructureRule)
	}
	open := checkSpecsOpen(w, root, d)
	api := checkSpecsOpenAPI(w, root, d, spec)
	return len(found) > 0 || open || api
}

// checkSpecsFiles names the files d lacks: spec.md, and plan.md once it has tasks.md.
func checkSpecsFiles(root, d string) []string {
	var found []string
	if !checkSpecsIs(root, d+"/spec.md", checkSpecsRegular) {
		found = append(found, "no spec.md")
	}
	if checkSpecsIs(root, d+"/tasks.md", checkSpecsRegular) && !checkSpecsIs(root, d+"/plan.md", checkSpecsRegular) {
		found = append(found, "tasks.md without plan.md")
	}
	return found
}

// checkSpecsOpen prints each line of a .md under d (checklists/ left out) that holds an open clarification.
func checkSpecsOpen(w world, root, d string) bool {
	bad := false
	checkSpecsGrep(w, root, d, "checklists", []string{"*.md"}, func(f string, lines []string) {
		for i, line := range lines {
			if checkSpecsOpenRE.MatchString(line) {
				printFinding(w.stdout, f, i+1, checkSpecsStructureRule, "open NEEDS CLARIFICATION (resolve it with /speckit-clarify)")
				bad = true
			}
		}
	})
	return bad
}

// checkSpecsOpenAPI prints each YAML or JSON file under d that is an OpenAPI document.
func checkSpecsOpenAPI(w world, root, d, spec string) bool {
	bad := false
	checkSpecsGrep(w, root, d, "", []string{"*.yaml", "*.yml", "*.json"}, func(f string, lines []string) {
		if slices.ContainsFunc(lines, checkSpecsOpenAPIRE.MatchString) {
			fmt.Fprintf(w.stdout, "%s: is an OpenAPI document: change %s instead and describe the change here [%s]\n",
				f, spec, checkSpecsStructureRule)
			bad = true
		}
	})
	return bad
}

// checkSpecsGrep is `grep -r --include=<glob>… [--exclude-dir=<skipDir>] <d>` in root: fn gets the root-relative
// name and the lines of each regular file under d whose name matches a glob, in lexical order. Like grep -r, it
// follows no link below d, skips a directory named skipDir at any depth, and reports what it cannot read on stderr
// and goes on (the script's `|| true`).
func checkSpecsGrep(w world, root, d, skipDir string, globs []string, fn func(f string, lines []string)) {
	_ = filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
		if err != nil { // ifs, not a switch: see checkSpecsStructure
			fmt.Fprintf(w.stderr, "harness check-specs: %v\n", err)
			return nil
		}
		if e.IsDir() && e.Name() == skipDir {
			return filepath.SkipDir
		}
		if !e.Type().IsRegular() || !slices.ContainsFunc(globs, func(g string) bool { ok, _ := path.Match(g, e.Name()); return ok }) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintf(w.stderr, "harness check-specs: %v\n", err)
			return nil
		}
		rel, _ := filepath.Rel(root, p) // p is under root
		fn(filepath.ToSlash(rel), splitLines(b))
		return nil
	})
}

// checkSpecsFeatures prints the specs-required-for-features finding: a feat commit since the merge base (or the
// whole change under a feat PR_TITLE) changes product code, PRODUCT_GLOBS minus own's protected paths, and the
// change adds or changes no committed file under specs/<dir>/.
func checkSpecsFeatures(w world, own, root string, globs []string) (bool, error) {
	base, err := w.mergeBase(root, w.getenv("BASE_REF"))
	if err != nil {
		return false, err
	}
	feat, err := checkSpecsFeat(w, root, base, checkSpecsProduct(w, own, globs))
	if err != nil {
		return false, err
	}
	// Committed only: CI sees no untracked files, so a local pass must not depend on them. Plain git, not w.git:
	// the script matched names as git printed them, quoted under the default core.quotePath.
	cmd := w.command("git", "-C", root, "diff", "--name-only", "--diff-filter=d", base, "HEAD")
	cmd.Stderr = w.stderr
	changed, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("git diff: %w", err)
	}
	if !feat || checkSpecsChangedRE.Match(changed) {
		return false, nil
	}
	fmt.Fprintf(w.stdout, "a feat change touches product code (%s) but adds or changes no committed specs/<NNN-slug>/ "+
		"(write it with /speckit-specify and commit it, or label the PR no-spec-needed) [%s]\n",
		strings.Join(globs, " "), checkSpecsFeatureRule)
	return true, nil
}

// checkSpecsProduct is the product code as git pathspecs: globs minus the entries of own's protected-paths.txt.
// Without that file it is all of globs (the script's grep error was not fatal), and the reason goes to stderr.
func checkSpecsProduct(w world, own string, globs []string) []string {
	product := slices.Clone(globs)
	entries, err := protectedPaths(filepath.Join(own, protectedPathsFile))
	if err != nil {
		fmt.Fprintf(w.stderr, "harness check-specs: %v\n", err)
	}
	for _, e := range entries {
		product = append(product, ":(exclude)"+e.pattern)
	}
	return product
}

// checkSpecsFeat reports whether a feat commit since base (merges left out), or the whole change when PR_TITLE is
// a feat, changes a file of product.
func checkSpecsFeat(w world, root, base string, product []string) (bool, error) {
	log, err := w.git(root, "log", "--no-merges", "--format=%H %s", base+"..HEAD")
	if err != nil {
		return false, err
	}
	feat := false
	for _, entry := range strings.Split(string(log), "\n") {
		sha, subject, _ := strings.Cut(entry, " ")
		if !checkSpecsFeatRE.MatchString(strings.TrimLeft(subject, " \t")) { // bash's read dropped the blanks
			continue
		}
		files, err := w.git(root, append([]string{"show", "--format=", "--name-only", sha, "--"}, product...)...)
		if err != nil {
			return false, err
		}
		feat = feat || len(bytes.Trim(files, "\n")) > 0
	}
	title, err := checkSpecsTitle(w, root, base, product)
	return feat || title, err
}

// checkSpecsTitle reports whether PR_TITLE is a feat (any of its lines, as grep read it) and the change since base
// touches a file of product.
func checkSpecsTitle(w world, root, base string, product []string) (bool, error) {
	if !slices.ContainsFunc(strings.Split(w.getenv("PR_TITLE"), "\n"), checkSpecsFeatRE.MatchString) {
		return false, nil
	}
	files, err := w.git(root, append([]string{"diff", "--name-only", base, "HEAD", "--"}, product...)...)
	if err != nil {
		return false, err
	}
	return len(bytes.Trim(files, "\n")) > 0, nil
}
