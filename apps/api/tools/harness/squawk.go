package main

// squawk (db-safe-locking, make squawk, the fast-check hook): squawk over every migration, the *.sql files in
// MIGRATIONS_DIR (layout.env) that a shell glob would match. Atlas wraps each file in a transaction unless it has
// the line `-- atlas:txmode none` (needed for CREATE INDEX CONCURRENTLY), so those files are checked with
// --no-assume-in-transaction and all others with .squawk.toml's assume_in_transaction = true.
//
//	harness squawk <root>
//
// <root> holds layout.env, .squawk.toml and the migrations; squawk runs there, its output passed through, once
// for each group that has a migration. Exit 0 when squawk passes; 1 when either squawk run fails (both always
// run); 2 when layout.env, the migrations directory or a migration cannot be read, there is no migration (the
// script failed too, with exit 1: it passed the unmatched glob to squawk), or squawk cannot start.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

func init() {
	commands.register(rootSensor("squawk",
		"db-safe-locking: squawk over every migration, `-- atlas:txmode none` files without the transaction "+
			"assumption (make squawk, the fast-check hook)", squawk))
}

// squawk runs squawk on root's migrations in two groups and reports whether either run failed.
func squawk(w world, root string) (bool, error) {
	l, err := loadLayout(w, root)
	if err != nil {
		return false, err
	}
	tx, notx, err := squawkSplit(root, l.get("MIGRATIONS_DIR"))
	if err != nil {
		return false, err
	}
	if len(tx)+len(notx) == 0 {
		return false, fmt.Errorf("%s has no *.sql migration, so squawk would check nothing: add a migration, or take db out of STACK in layout.env", l.get("MIGRATIONS_DIR"))
	}
	w.cwd = root // squawk names the files as given, relative to root, as the script ran it
	txBad, err := squawkRun(w, tx)
	if err != nil {
		return false, err
	}
	notxBad, err := squawkRun(w, notx, "--no-assume-in-transaction")
	return txBad || notxBad, err
}

// squawkSplit lists dir's migrations (relative to root, as dir/name) in name order, split into those Atlas runs in
// a transaction and those with the `-- atlas:txmode none` line (anywhere, the whole line, as grep -x).
func squawkSplit(root, dir string) (tx, notx []string, err error) {
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".sql") { // a glob's * skips dotfiles
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, dir, name))
		if err != nil {
			return nil, nil, err
		}
		if hasLine(b, "-- atlas:txmode none") {
			notx = append(notx, path.Join(dir, name))
		} else {
			tx = append(tx, path.Join(dir, name))
		}
	}
	return tx, notx, nil
}

// squawkRun runs squawk with .squawk.toml and flags on files, unless there are none (squawk would pass zero
// files), and reports whether it failed; an error when it cannot start.
func squawkRun(w world, files []string, flags ...string) (bool, error) {
	if len(files) == 0 {
		return false, nil
	}
	cmd := w.command("squawk", append(append([]string{"--config", ".squawk.toml"}, flags...), files...)...)
	cmd.Stdout, cmd.Stderr = w.stdout, w.stderr
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		return false, err
	}
	return cmd.ProcessState.ExitCode() != 0, nil
}
