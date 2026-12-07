package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func init() { fakeTools["squawk"] = squawkFake }

// squawkFake is the test binary run as squawk (TestMain), as the bats file's stub: it prints `squawk <args>` to
// stdout and exits FAKE_SQUAWK_EXIT (0 when unset), or 1 when one of its arguments is FAKE_SQUAWK_FAIL_ON.
func squawkFake(args []string) int {
	fmt.Println("squawk " + strings.Join(args, " "))
	if on := os.Getenv("FAKE_SQUAWK_FAIL_ON"); on != "" && slices.Contains(args, on) {
		return 1
	}
	code, _ := strconv.Atoi(os.Getenv("FAKE_SQUAWK_EXIT"))
	return code
}

// squawkMigrations is MIGRATIONS_DIR in templateLayout.
const squawkMigrations = "apps/api/db/migrations"

// squawkRepo is the bats file's sandbox: templateLayout as layout.env and the migrations 1_a.sql (in a
// transaction) and 2_b.sql (`-- atlas:txmode none`).
func squawkRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeLines(t, dir, layoutFile, templateLayout...)
	writeLines(t, dir, squawkMigrations+"/1_a.sql", "CREATE TABLE t (x int);")
	writeLines(t, dir, squawkMigrations+"/2_b.sql", "-- atlas:txmode none", "", "CREATE INDEX CONCURRENTLY i ON t (x);")
	return dir
}

// squawkWant runs `harness squawk .` in dir with squawkFake first on PATH plus env, and fails unless it exits
// code and prints exactly stdout and stderr.
func squawkWant(t *testing.T, dir string, env []string, code int, stdout, stderr string) {
	t.Helper()
	env = append([]string{fakesOnPath(t, t.TempDir(), "squawk")}, env...)
	got, out, errOut := runAt(t, dir, []string{"squawk", "."}, env...)
	if got != code || out != stdout || errOut != stderr {
		t.Errorf("exit %d, want %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s\nwant:\n%s", got, code, out, stdout, errOut, stderr)
	}
}

// squawkBoth is what squawkFake prints for squawkRepo: both runs, transactional first.
const squawkBoth = "squawk --config .squawk.toml apps/api/db/migrations/1_a.sql\n" +
	"squawk --config .squawk.toml --no-assume-in-transaction apps/api/db/migrations/2_b.sql\n"

// TestSquawk holds the cases of scripts/test/squawk.bats, by name, with the same inputs, exit codes and lines
// (exact here, where bats looked for a part), and what they left out.
func TestSquawk(t *testing.T) {
	t.Parallel()
	t.Run("splits migrations by txmode", func(t *testing.T) {
		t.Parallel()
		squawkWant(t, squawkRepo(t), nil, 0, squawkBoth, "")
	})

	t.Run("fails when squawk fails", func(t *testing.T) {
		t.Parallel()
		squawkWant(t, squawkRepo(t), []string{"FAKE_SQUAWK_EXIT=1"}, 1, squawkBoth, "")
	})

	t.Run("fails when only one of the two runs fails, after both ran", func(t *testing.T) {
		t.Parallel()
		for _, arg := range []string{"apps/api/db/migrations/1_a.sql", "--no-assume-in-transaction"} {
			squawkWant(t, squawkRepo(t), []string{"FAKE_SQUAWK_FAIL_ON=" + arg}, 1, squawkBoth, "")
		}
	})

	t.Run("takes the files a shell glob would, in name order, split by the whole directive line anywhere", func(t *testing.T) {
		t.Parallel()
		dir := squawkRepo(t)
		mig := filepath.Join(dir, squawkMigrations)
		// Last line, no newline: grep -x still matches it.
		if err := os.WriteFile(filepath.Join(mig, "10_c.sql"), []byte("SELECT 1;\n\n-- atlas:txmode none"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeLines(t, mig, "3_near.sql", " -- atlas:txmode none", "-- atlas:txmode none ", "SELECT 1; -- atlas:txmode none", "-- atlas:txmode none\r")
		writeLines(t, mig, ".hidden.sql", "-- atlas:txmode none")
		writeLines(t, mig, "notes.md", "-- atlas:txmode none")
		writeLines(t, mig, "4_d.sql.bak", "SELECT 1;")
		writeLines(t, mig, "sub/5_e.sql", "SELECT 1;")
		squawkWant(t, dir, nil, 0, "squawk --config .squawk.toml apps/api/db/migrations/1_a.sql apps/api/db/migrations/3_near.sql\n"+
			"squawk --config .squawk.toml --no-assume-in-transaction apps/api/db/migrations/10_c.sql apps/api/db/migrations/2_b.sql\n", "")
	})

	t.Run("runs squawk only for a group that has migrations", func(t *testing.T) {
		t.Parallel()
		for gone, want := range map[string]string{
			"2_b.sql": "squawk --config .squawk.toml apps/api/db/migrations/1_a.sql\n",
			"1_a.sql": "squawk --config .squawk.toml --no-assume-in-transaction apps/api/db/migrations/2_b.sql\n",
		} {
			dir := squawkRepo(t)
			squawkRemove(t, dir, squawkMigrations+"/"+gone)
			squawkWant(t, dir, nil, 0, want, "")
		}
	})
}

// TestSquawkRealSquawk runs the pinned squawk (.bin/squawk), not the fake: its flag spelling and its exit codes are
// what squawk judges by. The selftest fixture for db-safe-locking fails; a concurrent index passes only in a
// `-- atlas:txmode none` file. make setup installs squawk only when STACK has db (scripts/install-tools.sh), so a
// product without db (the adoption probe's STACK=go, or HARNESS_STACK without db, as install-tools.sh reads it)
// skips it.
func TestSquawkRealSquawk(t *testing.T) {
	t.Parallel()
	var env []string
	if v, ok := os.LookupEnv("HARNESS_STACK"); ok {
		env = append(env, "HARNESS_STACK="+v)
	}
	l, err := loadLayout(testWorld(t, io.Discard, env...), repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if !l.has("db") {
		t.Skip("no db in STACK, so make setup installs no squawk")
	}
	path := "PATH=" + onlyOnPath(t, filepath.Join(repoRoot(t), ".bin", "squawk"))
	index := []string{"SET lock_timeout = '2s';", "SET statement_timeout = '30s';", "CREATE INDEX CONCURRENTLY IF NOT EXISTS i ON t (x);"}
	for name, c := range map[string]struct {
		files map[string][]string
		code  int
		want  []string
	}{
		"fails the db-unsafe-lock fixture": {code: 1, want: []string{"require-concurrent-index-creation"}},
		"passes a concurrent index in a txmode none file": {files: map[string][]string{
			"30000000000000_idx.sql": append([]string{"-- atlas:txmode none"}, index...)}},
		"fails a concurrent index in a transaction": {code: 1, want: []string{"ban-concurrent-index-creation-in-transaction"},
			files: map[string][]string{"30000000000000_idx.sql": index}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeLines(t, dir, layoutFile, templateLayout...)
			writeLines(t, dir, ".squawk.toml", `pg_version = "17.0"`, "assume_in_transaction = true")
			fixture := filepath.Join(repoRoot(t), "scripts/harness/fixtures/db-unsafe-lock")
			place(t, filepath.Join(fixture, "base", squawkMigrations, "20990101000000_fx_items.sql"),
				filepath.Join(dir, squawkMigrations, "20990101000000_fx_items.sql"))
			if c.files == nil {
				place(t, filepath.Join(fixture, "files", squawkMigrations, "20990101000001_fx_items_name_idx.sql"),
					filepath.Join(dir, squawkMigrations, "20990101000001_fx_items_name_idx.sql"))
			}
			for f, lines := range c.files {
				writeLines(t, dir, squawkMigrations+"/"+f, lines...)
			}
			wantRun(t, []string{path}, c.code, c.want, "squawk", dir)
		})
	}
}

// TestSquawkFailsClosed covers what the bats file did not reach: each exits 2 (64 for usage) and runs no squawk.
func TestSquawkFailsClosed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		prepare func(t *testing.T, dir string)
		env     []string
		want    string
	}{
		"no layout.env": {prepare: func(t *testing.T, dir string) { t.Helper(); squawkRemove(t, dir, layoutFile) },
			want: "harness squawk: open %s/" + layoutFile + ": no such file or directory\n"},
		// The script passed the unmatched glob to squawk, which failed on it (exit 1).
		"no migrations directory": {prepare: func(t *testing.T, dir string) { t.Helper(); squawkRemove(t, dir, squawkMigrations) },
			want: "harness squawk: open %s/" + squawkMigrations + ": no such file or directory\n"},
		// The script's grep failed on it, so it went to squawk with the transactional files (exit 1).
		"a migration that cannot be read": {prepare: func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Mkdir(filepath.Join(dir, squawkMigrations, "3_dir.sql"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: "harness squawk: read %s/" + squawkMigrations + "/3_dir.sql: is a directory\n"},
		// The script's shell said "command not found" and exited 1.
		"no squawk": {env: []string{"PATH=" + t.TempDir()}, want: "harness squawk: exec: \"squawk\": executable file not found in $PATH\n"},
		// The script passed the unmatched glob to squawk, which failed on it (exit 1); zero files would pass any squawk.
		"no migration": {prepare: func(t *testing.T, dir string) {
			t.Helper()
			squawkRemove(t, dir, squawkMigrations+"/1_a.sql")
			squawkRemove(t, dir, squawkMigrations+"/2_b.sql")
			writeLines(t, dir, squawkMigrations+"/notes.md", "SELECT 1;")
		}, want: "harness squawk: " + squawkMigrations + " has no *.sql migration, so squawk would check nothing: add a migration, or take db out of STACK in layout.env\n"},
		"a bad layout.env": {prepare: func(t *testing.T, dir string) { t.Helper(); add(t, dir, layoutFile, "SPEC=again") },
			want: "harness squawk: " + layoutFile + ":12: SPEC set twice (run make layout-check)\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := squawkRepo(t)
			if c.prepare != nil {
				c.prepare(t, dir)
			}
			want := c.want
			if strings.Contains(want, "%s") {
				want = fmt.Sprintf(want, dir)
			}
			squawkWant(t, dir, append([]string{"FAKE_SQUAWK_EXIT=0"}, c.env...), 2, "", want)
		})
	}
	t.Run("usage", func(t *testing.T) {
		t.Parallel()
		wantRun(t, nil, exitUsage, []string{"harness squawk <root>"}, "squawk")
		wantRun(t, nil, exitUsage, []string{"harness squawk <root>"}, "squawk", "a", "b")
	})
}

// squawkRemove removes the file or directory p of the repo dir.
func squawkRemove(t *testing.T, dir, p string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
		t.Fatal(err)
	}
}
