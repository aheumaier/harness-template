package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	migrationsAppendOnlyMig    = "apps/api/db/migrations"
	migrationsAppendOnlySchema = "apps/api/db/schema"
)

// migrationsAppendOnlyRepo is the bats file's sandbox: a repo on main whose one commit holds layout as layout.env
// and the migrations 1_a.sql and 2_b.sql.
func migrationsAppendOnlyRepo(t *testing.T, layout []string) string {
	t.Helper()
	dir := gitRepo(t, "main")
	writeLines(t, dir, layoutFile, layout...)
	writeLines(t, dir, migrationsAppendOnlyMig+"/1_a.sql", "CREATE TABLE t (x int);")
	writeLines(t, dir, migrationsAppendOnlyMig+"/2_b.sql", "CREATE TABLE u (x int);")
	commitAll(t, dir, "base")
	return dir
}

// migrationsAppendOnlyMove is the bats helper move_dir: it moves (mv) or copies the migrations dir to schema/,
// points MIGRATIONS_DIR there and stages everything.
func migrationsAppendOnlyMove(t *testing.T, dir string, mv bool) {
	t.Helper()
	if mv {
		gitT(t, dir, "mv", migrationsAppendOnlyMig, migrationsAppendOnlySchema)
	} else if err := os.CopyFS(filepath.Join(dir, migrationsAppendOnlySchema), os.DirFS(filepath.Join(dir, migrationsAppendOnlyMig))); err != nil {
		t.Fatal(err)
	}
	writeLines(t, dir, layoutFile, withLayout("MIGRATIONS_DIR", migrationsAppendOnlySchema)...)
	gitT(t, dir, "add", "-A")
}

// migrationsAppendOnlyWant runs `harness migrations-append-only dir` with BASE_REF=main and env, and fails unless
// it exits code and prints exactly the finding lines want (each `<path>: migration on main was <how>`) and nothing
// on stderr.
func migrationsAppendOnlyWant(t *testing.T, dir string, env []string, code int, want ...string) {
	t.Helper()
	got, out, errOut := runAt(t, dir, []string{"migrations-append-only", dir}, append([]string{"BASE_REF=main"}, env...)...)
	var lines string
	for _, l := range want {
		lines += l + " [db-append-only-migrations]\n"
	}
	if got != code || out != lines || errOut != "" {
		t.Errorf("exit %d, want %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s", got, code, out, lines, errOut)
	}
}

// TestMigrationsAppendOnly holds the cases of scripts/test/migrations-append-only.bats, by name, with the same
// inputs, exit codes and lines (exact here, where bats looked for a part). The bats case "fails closed with a
// rebuild hint when .bin/harness is missing or out of date" moved to the caller: in process there is no binary
// to miss.
func TestMigrationsAppendOnly(t *testing.T) {
	t.Parallel()
	const mig, schema = migrationsAppendOnlyMig + "/", migrationsAppendOnlySchema + "/"
	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		code    int
		want    []string
	}{
		{name: "passes when a migration is added", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeLines(t, dir, mig+"3_c.sql", "CREATE TABLE v (x int);")
			gitT(t, dir, "add", "-A")
		}},
		{name: "flags edited and deleted migrations", prepare: func(t *testing.T, dir string) {
			t.Helper()
			add(t, dir, mig+"1_a.sql", "-- edited")
			if err := os.Remove(filepath.Join(dir, mig+"2_b.sql")); err != nil {
				t.Fatal(err)
			}
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified", mig + "2_b.sql: migration on main was deleted"}},
		{name: "flags a renamed migration as deleted", prepare: func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "mv", mig+"1_a.sql", mig+"9_a.sql")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was deleted"}},
		{name: "passes when MIGRATIONS_DIR moves with its migrations unchanged", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, true)
		}},
		{name: "flags a migration edited while MIGRATIONS_DIR moves", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, true)
			add(t, dir, schema+"1_a.sql", "-- edited")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified"}},
		{name: "passes when MIGRATIONS_DIR is copied with its migrations unchanged", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, false)
		}},
		{name: "passes a copy checked out with CRLF line endings under core.autocrlf", prepare: func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "config", "core.autocrlf", "true")
			migrationsAppendOnlyMove(t, dir, false)
			if err := os.WriteFile(filepath.Join(dir, schema+"1_a.sql"), []byte("CREATE TABLE t (x int);\r\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "flags an edit left in the base's MIGRATIONS_DIR after the layout points elsewhere", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, false)
			add(t, dir, mig+"1_a.sql", "-- edited")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified"}},
		{name: "flags an edit to the copy in the new MIGRATIONS_DIR while the base's dir stays unchanged", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, false)
			add(t, dir, schema+"1_a.sql", "-- edited")
			gitT(t, dir, "add", "-A")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified"}},
		{name: "flags a migration missing from the copy in the new MIGRATIONS_DIR", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, false)
			gitT(t, dir, "rm", "-qf", schema+"2_b.sql")
		}, code: 1, want: []string{mig + "2_b.sql: migration on main was deleted"}},
		{name: "reads a base layout.env written before STACK (9 keys) and still flags an edit (ADR 0033)", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeLines(t, dir, layoutFile, withLayout("STACK", "", "IOS_DIR", "")...)
			commitAll(t, dir, "no STACK")
			writeLines(t, dir, layoutFile, templateLayout...)
			add(t, dir, mig+"1_a.sql", "-- edited")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified"}},
		// Not in the bats file: the branches mutation-gate needs a test for.
		{name: "a base without layout.env (before ADR 0030) is read with the head's MIGRATIONS_DIR", prepare: func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "rm", "-q", "--cached", layoutFile)
			gitT(t, dir, "commit", "-q", "--no-verify", "-m", "no layout.env") // layout.env stays, untracked
			add(t, dir, mig+"1_a.sql", "-- edited")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was modified"}},
		{name: "flags a migration of the base deleted from the new MIGRATIONS_DIR, and one in a subdirectory", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeLines(t, dir, schema+"0_old.sql", "CREATE TABLE o (x int);")
			writeLines(t, dir, mig+"sub/4_d.sql", "CREATE TABLE d (x int);")
			commitAll(t, dir, "schema/ and a subdirectory")
			migrationsAppendOnlyMove(t, dir, false)
			gitT(t, dir, "rm", "-qf", schema+"0_old.sql", schema+"sub/4_d.sql")
		}, code: 1, want: []string{schema + "0_old.sql: migration on main was deleted", mig + "sub/4_d.sql: migration on main was deleted"}},
		// The script missed this one: git quoted the name in its content pass, so its `*.sql` filter skipped it.
		{name: "flags an edited copy of a migration whose name is not ASCII", prepare: func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "mv", mig+"1_a.sql", mig+"1_\u00e4.sql")
			commitAll(t, dir, "umlaut")
			migrationsAppendOnlyMove(t, dir, false)
			add(t, dir, schema+"1_\u00e4.sql", "-- edited")
		}, code: 1, want: []string{mig + "1_\u00e4.sql: migration on main was modified"}},
		// The port checked that the copy is a file it can hash; a link to the base's migration hashed the same.
		{name: "flags a copy that is a link to the base's migration as deleted", prepare: func(t *testing.T, dir string) {
			t.Helper()
			migrationsAppendOnlyMove(t, dir, false)
			gitT(t, dir, "rm", "-qf", schema+"1_a.sql")
			if err := os.Symlink("../migrations/1_a.sql", filepath.Join(dir, schema+"1_a.sql")); err != nil {
				t.Fatal(err)
			}
			gitT(t, dir, "add", "-A")
		}, code: 1, want: []string{mig + "1_a.sql: migration on main was deleted"}},
		{name: "a file that is no migration is never a finding", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeLines(t, dir, mig+"README.md", "# migrations")
			commitAll(t, dir, "readme")
			migrationsAppendOnlyMove(t, dir, false)
			add(t, dir, mig+"README.md", "edited")
			gitT(t, dir, "rm", "-qf", schema+"README.md")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := migrationsAppendOnlyRepo(t, templateLayout)
			tc.prepare(t, dir)
			migrationsAppendOnlyWant(t, dir, nil, tc.code, tc.want...)
		})
	}
	t.Run("the default BASE_REF names the findings", func(t *testing.T) {
		t.Parallel()
		dir := migrationsAppendOnlyRepo(t, templateLayout)
		add(t, dir, mig+"1_a.sql", "-- edited")
		gitT(t, dir, "branch", "-q", "trunk")
		gitT(t, dir, "update-ref", "refs/remotes/origin/main", "trunk")
		code, out, errOut := runAt(t, dir, []string{"migrations-append-only", "."}, "BASE_REF=")
		if want := mig + "1_a.sql: migration on origin/main was modified [db-append-only-migrations]\n"; code != 1 || out != want || errOut != "" {
			t.Errorf("exit %d, want 1\nstdout:\n%s\nwant:\n%s\nstderr:\n%s", code, out, want, errOut)
		}
	})
}

// TestMigrationsAppendOnlyFailsClosed holds the bats file's two fail-closed cases and the branches it did not reach:
// each exits 2 (64 for usage) with its reason, and prints no finding. git's own messages are not checked (they
// follow the locale).
func TestMigrationsAppendOnlyFailsClosed(t *testing.T) {
	t.Parallel()
	const invalid = "harness migrations-append-only: scripts/harness/layout.env on main is invalid (above), so its MIGRATIONS_DIR is unknown [db-append-only-migrations]\n"
	moved := func(t *testing.T, dir string) { t.Helper(); migrationsAppendOnlyMove(t, dir, false) }
	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		env     []string
		want    []string
	}{
		{name: "fails closed when BASE_REF does not resolve", env: []string{"BASE_REF=nope"},
			want: []string{"harness migrations-append-only: BASE_REF 'nope' is not a commit in this clone"}},
		{name: "fails closed when the base's layout.env is invalid", prepare: func(t *testing.T, dir string) {
			t.Helper()
			add(t, dir, layoutFile, "MIGRATIONS_DIR=$(id)")
			commitAll(t, dir, "broken")
			writeLines(t, dir, layoutFile, templateLayout...)
		}, want: []string{"scripts/harness/layout.env:12: not KEY=value (no spaces, quotes, $ or empty list entries) [harness-layout-valid]\n" + invalid}},
		{name: "a base layout.env the scanner cannot read", prepare: func(t *testing.T, dir string) {
			t.Helper()
			add(t, dir, layoutFile, "# "+strings.Repeat("x", 70000))
			commitAll(t, dir, "long line")
			writeLines(t, dir, layoutFile, templateLayout...)
		}, want: []string{"bufio.Scanner: token too long [harness-layout-valid]\n" + invalid}},
		{name: "no layout.env", prepare: func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, layoutFile)); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"harness migrations-append-only: open ", "no such file or directory"}},
		{name: "a bad layout.env", prepare: func(t *testing.T, dir string) { t.Helper(); add(t, dir, layoutFile, "SPEC=again") },
			want: []string{"harness migrations-append-only: scripts/harness/layout.env:12: SPEC set twice (run make layout-check)"}},
		// The script read a git error here as a base without layout.env, and checked the head's dir only.
		{name: "git cannot list the base", prepare: func(t *testing.T, dir string) { t.Helper(); dropObject(t, dir, "main^{tree}") },
			want: []string{"harness migrations-append-only: git ls-tree: exit status 128"}},
		{name: "git cannot read the base's layout.env", prepare: func(t *testing.T, dir string) { t.Helper(); dropObject(t, dir, "main:"+layoutFile) },
			want: []string{"harness migrations-append-only: git show: exit status 128"}},
		{name: "git cannot list the base's migrations", prepare: func(t *testing.T, dir string) {
			t.Helper()
			moved(t, dir)
			dropObject(t, dir, "main:"+migrationsAppendOnlyMig)
		}, want: []string{"harness migrations-append-only: git ls-tree: exit status "}}, // 1 here, from the subtree git cannot read
		// The script exited with git's 128 here.
		{name: "git cannot diff", prepare: func(t *testing.T, dir string) {
			t.Helper()
			moved(t, dir)
			if err := os.WriteFile(filepath.Join(dir, ".git/index"), []byte("garbage\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"harness migrations-append-only: git diff: exit status 128"}},
		// The script read a failed hash as a modified migration (exit 1). The copy is untracked, so git diff never
		// runs the failing clean filter on it.
		{name: "git cannot hash a copy", prepare: func(t *testing.T, dir string) {
			t.Helper()
			moved(t, dir)
			gitT(t, dir, "rm", "-rq", "--cached", migrationsAppendOnlySchema)
			writeLines(t, dir, ".gitattributes", migrationsAppendOnlySchema+"/*.sql filter=bad")
			gitT(t, dir, "config", "filter.bad.clean", "false")
			gitT(t, dir, "config", "filter.bad.required", "true")
		}, want: []string{"harness migrations-append-only: git hash-object: exit status 128"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := migrationsAppendOnlyRepo(t, templateLayout)
			if tc.prepare != nil {
				tc.prepare(t, dir)
			}
			code, out, errOut := runAt(t, dir, []string{"migrations-append-only", dir}, append([]string{"BASE_REF=main"}, tc.env...)...)
			if code != 2 || out != "" {
				t.Errorf("exit %d, want 2; stdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
			for _, w := range tc.want {
				if !strings.Contains(errOut, w) {
					t.Errorf("stderr lacks %q:\n%s", w, errOut)
				}
			}
		})
	}
	t.Run("usage", func(t *testing.T) {
		t.Parallel()
		wantRun(t, nil, exitUsage, []string{"harness migrations-append-only <root>"}, "migrations-append-only")
		wantRun(t, nil, exitUsage, []string{"harness migrations-append-only <root>"}, "migrations-append-only", "a", "b")
	})
	t.Run("no working directory for a relative root", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		w := testWorld(t, &out)
		w.cwd, w.stderr = "", &out
		if code := commands.dispatch(w, []string{"migrations-append-only", "."}); code != 2 ||
			out.String() != "harness migrations-append-only: .: no working directory to resolve the relative path against\n" {
			t.Errorf("exit %d, want 2:\n%s", code, out.String())
		}
	})
}
