package main

// gen-check: generated code is current and never hand-edited (rules.md#gen-up-to-date). It runs `make gen` and
// fails if any generated file changed, appeared or disappeared. Hash-based, not `git diff`, so uncommitted
// hand-written work in progress does not trip it, while stale generated code and hand edits to generated files do.
//
//	harness gen-check               regenerate and compare; on green, stamp the generator inputs and outputs
//	harness gen-check --unchanged   exit 0 when scope is `changed` and the stamp matches (make check skips), else 1:
//	                                no stamp, a changed input or output, scope `full`, or any error
//	                                (rules.md#harness-scope)
//
// Both run in the working directory, the repo root for make. Without a flag it is a sensor: findings exit 1, an
// error (a layout.env it cannot read, a git error, a failing `make gen`) exits 2. With --unchanged it fails
// closed: every error is 1, run.
//
// The stamp is the SHA-256 of the effective STACK, the generator inputs and the generated files, each file by
// path and content. A stamp written by the earlier shell version has another format and never matches: the next
// make check regenerates once.

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// genStamp is the stamp of the last green gen-check, relative to the repo root.
const genStamp = ".cache/harness/gen-check.stamp"

func init() {
	c := sensor("gen-check", "harness gen-check [--unchanged]",
		"gen-up-to-date: run make gen and fail if a generated file changed; with --unchanged exit 0 only while the "+
			"inputs and outputs match the stamp of the last green run (make gen-check, part of make check)",
		func(w world, args []string) (bool, error) {
			if len(args) != 0 {
				return false, errUsage
			}
			return genCheck(w, w.cwd)
		})
	check := c.run
	c.run = func(w world, args []string) int {
		if len(args) == 1 && args[0] == "--unchanged" {
			if genUnchanged(w, w.cwd) {
				return 0
			}
			return 1
		}
		return check(w, args)
	}
	commands.register(c)
}

// genSet is what gen-check hashes: the effective STACK, and the pathspecs of what `make gen` reads and writes.
type genSet struct {
	stack           string
	inputs, outputs []string
}

// genSetOf reads root's layout.env.
func genSetOf(w world, root string) (genSet, error) {
	l, err := loadLayout(w, root)
	if err != nil {
		return genSet{}, err
	}
	domains, err := l.domainsDir()
	if err != nil {
		return genSet{}, err
	}
	client := l.get("API_CLIENT_DIR")
	return genSet{
		// The effective STACK too: a HARNESS_STACK run of make gen leaves generators out (ADR 0033).
		stack: l.get("STACK"),
		// What `make gen` reads: sources, generator configs, tool versions and the gen recipes themselves.
		inputs: []string{l.get("SPEC"), l.get("QUERIES_DIR"), l.get("MIGRATIONS_DIR"), domains + "/*oapi-codegen.yaml",
			l.apiPath("sqlc.yaml"), l.apiPath("atlas.hcl"), path.Join(client, "orval.config.ts"),
			path.Join(client, "package.json"), "pnpm-lock.yaml", "scripts/tool-versions.env", "Makefile",
			l.apiPath("tools/harness/gencheck.go"), layoutFile},
		// Every generated path (GENERATED_GLOBS, plus Atlas's checksum file), fixture overlays aside. Keep
		// GENERATED_GLOBS in sync with `make gen`.
		outputs: append(l.list("GENERATED_GLOBS"), path.Join(l.get("MIGRATIONS_DIR"), "atlas.sum"), ":!:"+fixturesDir+"/*"),
	}, nil
}

// genSums maps each git-known regular file the pathspecs match (a link counts as the file it points to) to the
// SHA-256 of its content. A file gone since git listed it, or a dangling link, is left out; any other error is
// returned.
func genSums(w world, root string, pathspecs []string) (map[string]string, error) {
	files, err := w.gitKnown(root, pathspecs...)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for _, f := range files {
		sum, err := w.regularSum(filepath.Join(root, f))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		case sum != "":
			sums[f] = sum
		}
	}
	return sums, nil
}

// regularSum is the fileSum of a regular file, "" for anything else (a directory, a FIFO).
func (w world) regularSum(file string) (string, error) {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", err
	}
	return w.fileSum(file)
}

// key is the stamp of the inputs' and outputs' sums under set's STACK.
func (set genSet) key(inputs, outputs map[string]string) string {
	h := sha256.New()
	fmt.Fprintf(h, "STACK=%s\n", set.stack)
	for _, part := range []map[string]string{inputs, outputs} {
		fmt.Fprintln(h, "--")
		for _, f := range slices.Sorted(maps.Keys(part)) {
			fmt.Fprintf(h, "%s %q\n", part[f], f)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// current is root's key now.
func (set genSet) current(w world, root string) (string, error) {
	inputs, err := genSums(w, root, set.inputs)
	if err != nil {
		return "", err
	}
	outputs, err := genSums(w, root, set.outputs)
	if err != nil {
		return "", err
	}
	return set.key(inputs, outputs), nil
}

// genUnchanged reports whether make check may skip gen-check: scope `changed` (empty means changed) and a stamp
// that matches root's key. Any error means run.
func genUnchanged(w world, root string) bool {
	if !scopeChanged(w) {
		return false
	}
	set, err := genSetOf(w, root)
	if err != nil {
		return false
	}
	key, err := set.current(w, root)
	return err == nil && stampHolds(root, genStamp, key)
}

// genCheck runs `make gen` in root and reports whether a generated file changed, printing the finding.
func genCheck(w world, root string) (bool, error) {
	set, err := genSetOf(w, root)
	if err != nil {
		return false, err
	}
	before, err := genSums(w, root, set.outputs)
	if err != nil {
		return false, err
	}
	// Keyed before regenerating: an edit made while `make gen` runs leaves the stamp stale, not wrongly green.
	inputs, inputsErr := genSums(w, root, set.inputs)
	pre := set.key(inputs, before)
	cmd := w.command("make", "gen") // stdout stays unset: discarded
	cmd.Dir, cmd.Stderr = root, w.stderr
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("make gen: %w", err)
	}
	after, err := genSums(w, root, set.outputs)
	if err != nil {
		return false, err
	}
	var changed []string
	for f, sum := range before {
		if after[f] != sum {
			changed = append(changed, f)
		}
	}
	for f := range after {
		if _, ok := before[f]; !ok {
			changed = append(changed, f)
		}
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		fmt.Fprintln(w.stdout, "Generated files were stale or hand-edited [gen-up-to-date]. `make gen` has now rewritten them:")
		for _, f := range changed {
			fmt.Fprintf(w.stdout, "  %s\n", f)
		}
		return true, nil
	}
	if inputsErr == nil {
		writeGenStamp(root, pre)
	}
	return false, nil
}

// writeGenStamp writes key to the stamp, best effort: without a stamp the next make check only regenerates again.
// A stamp it could not write is removed, so an older one cannot match.
func writeGenStamp(root, key string) {
	if writeStamp(root, genStamp, key) != nil {
		_ = os.Remove(filepath.Join(root, genStamp))
	}
}
