package main

// migrations-append-only (db-append-only-migrations; make migrations-append-only in check-all, migration-gate.yml,
// the migration hook): a migration that exists at the merge base with BASE_REF must not be modified, renamed or
// deleted.
//
//	harness migrations-append-only <root>
//
// It checks both the base's MIGRATIONS_DIR (from the base commit's copy of layout.env) and the head's, so a change
// that moves MIGRATIONS_DIR cannot hide an edit to an applied migration (ADR 0030). When the two differ, every
// migration of the base dir, moved or copied out of it, must be in the head dir under the same name and blob (as
// git would store it), and must not be edited where it was either. A base without layout.env (before ADR 0030)
// uses the head's dir. A rename is a deletion (--no-renames).
//
// <root> is both the config and the tree it checks, the working tree against the base commit: the hook runs it on
// a checkout, CI on the PR head with the PR's own binary. HARNESS_ROOT is not read. Fails closed (exit 2) when the
// layout, the base, the base's layout.env or a git command cannot be read.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const migrationsAppendOnlyRule = "db-append-only-migrations"

func init() {
	commands.register(rootSensor("migrations-append-only",
		"db-append-only-migrations: a migration at the merge base with BASE_REF is never modified, renamed or deleted, "+
			"also when MIGRATIONS_DIR moves (make migrations-append-only, migration-gate.yml; env BASE_REF)",
		migrationsAppendOnly))
}

// migrationsAppendOnlyBlob is one file of the base's migrations dir: its path and object id at the base.
type migrationsAppendOnlyBlob struct{ path, oid string }

// migrationsAppendOnly prints a finding per migration of the base that was modified or deleted and reports whether
// there was any.
func migrationsAppendOnly(w world, root string) (bool, error) {
	l, err := loadLayout(w, root)
	if err != nil {
		return false, err
	}
	ref, err := w.baseRef(root, w.getenv("BASE_REF"))
	var base string
	if err == nil {
		base, err = w.mergeBase(root, ref)
	}
	if err != nil {
		return false, err
	}
	dir := l.get("MIGRATIONS_DIR")
	baseDir, err := migrationsAppendOnlyBaseDir(w, root, base, ref, dir)
	if err != nil {
		return false, err
	}
	var applied []migrationsAppendOnlyBlob
	if baseDir != dir { // listed before the diff, so a test can break this git call alone
		if applied, err = migrationsAppendOnlyApplied(w, root, base, baseDir); err != nil {
			return false, err
		}
	}
	bad, err := migrationsAppendOnlyDiff(w, root, base, ref, baseDir, dir)
	if err != nil {
		return false, err
	}
	moved, err := migrationsAppendOnlyMoved(w, root, ref, dir, baseDir, applied)
	return bad || moved, err
}

// migrationsAppendOnlyBaseDir is MIGRATIONS_DIR in base's layout.env, parsed as layout-check parses it (HARNESS_STACK
// applied, a missing STACK allowed, ADR 0033), or dir when base has none. An invalid one is an error, its problems
// on stderr.
func migrationsAppendOnlyBaseDir(w world, root, base, ref, dir string) (string, error) {
	// The script read any failure of `git cat-file -e` as no layout.env; a git error fails closed here.
	listed, err := w.git(root, "ls-tree", "--name-only", base, "--", layoutFile)
	if err != nil || len(listed) == 0 {
		return dir, err
	}
	blob, err := w.git(root, "show", base+":"+layoutFile)
	if err != nil {
		return "", err
	}
	l, problems, err := parseLayoutText(w, blob)
	if err != nil { // a line too long to scan: the file is not valid
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(w.stderr, "%s [harness-layout-valid]\n", p)
		}
		return "", fmt.Errorf("%s on %s is invalid (above), so its MIGRATIONS_DIR is unknown [%s]", layoutFile, ref, migrationsAppendOnlyRule)
	}
	return l.get("MIGRATIONS_DIR"), nil
}

// migrationsAppendOnlyApplied lists the .sql files under baseDir at base (any depth, as the script's `*.sql`), with
// their object ids.
func migrationsAppendOnlyApplied(w world, root, base, baseDir string) ([]migrationsAppendOnlyBlob, error) {
	out, err := w.git(root, "ls-tree", "-r", "-z", base, "--", baseDir)
	if err != nil {
		return nil, err
	}
	var applied []migrationsAppendOnlyBlob
	for _, entry := range strings.Split(string(out), "\x00") {
		meta, p, _ := strings.Cut(entry, "\t") // <mode> <type> <oid>\t<path>
		if !strings.HasSuffix(p, ".sql") {
			continue
		}
		applied = append(applied, migrationsAppendOnlyBlob{path: p, oid: meta[strings.LastIndexByte(meta, ' ')+1:]})
	}
	return applied, nil
}

// migrationsAppendOnlyDiff prints each .sql file of baseDir or dir that the working tree modified or deleted since
// base. A deletion from baseDir after the layout moved is left to migrationsAppendOnlyMoved, which judges it against
// its copy. Names come NUL-separated (-z), so a finding names the path as it is, never C-quoted.
func migrationsAppendOnlyDiff(w world, root, base, ref, baseDir, dir string) (bool, error) {
	out, err := w.git(root, "diff", "-z", "--name-status", "--no-renames", "--diff-filter=MD", base, "--",
		baseDir+"/*.sql", dir+"/*.sql")
	if err != nil {
		return false, err
	}
	f := strings.Split(string(out), "\x00")
	bad := false
	for i := 0; i+1 < len(f); i += 2 {
		status, p := f[i], f[i+1]
		if status == "D" && baseDir != dir && strings.HasPrefix(p, baseDir+"/") {
			continue
		}
		how := "modified"
		if status == "D" {
			how = "deleted"
		}
		migrationsAppendOnlyReport(w, p, ref, how)
		bad = true
	}
	return bad, nil
}

// migrationsAppendOnlyMoved prints each migration of applied (baseDir at base) that dir lacks under the same name,
// or holds with another blob. hash-object hashes the working tree file through the eol and clean filters, as git
// add would, so a checkout with CRLF conversion does not flag every copy.
func migrationsAppendOnlyMoved(w world, root, ref, dir, baseDir string, applied []migrationsAppendOnlyBlob) (bool, error) {
	bad := false
	for _, a := range applied {
		moved := dir + "/" + strings.TrimPrefix(a.path, baseDir+"/")
		if fi, err := os.Stat(filepath.Join(root, moved)); err != nil || !fi.Mode().IsRegular() {
			migrationsAppendOnlyReport(w, a.path, ref, "deleted")
			bad = true
			continue
		}
		oid, err := w.git(root, "hash-object", "--", moved)
		if err != nil {
			return false, err
		}
		if string(bytes.TrimSpace(oid)) != a.oid {
			migrationsAppendOnlyReport(w, a.path, ref, "modified")
			bad = true
		}
	}
	return bad, nil
}

// migrationsAppendOnlyReport prints the finding for migration p of ref: how is deleted or modified.
func migrationsAppendOnlyReport(w world, p, ref, how string) {
	fmt.Fprintf(w.stdout, "%s: migration on %s was %s [%s]\n", p, ref, how, migrationsAppendOnlyRule)
}
