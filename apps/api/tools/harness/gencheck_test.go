package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// genClient is the generated file of genRepo's fake `make gen`.
const genClient = "packages/api-client/src/gen/client.ts"

// genBox is a sandbox whose Makefile fakes `make gen`: a deterministic generator from api/openapi.yaml that logs
// each call to log, fails while GEN_FAIL is set, writes genExtra too while GEN_EXTRA is set and deletes genClient while GEN_DELETE is
// set. Its first make gen
// is committed as main.
type genBox struct{ dir, log string }

const (
	// genExtra is the file genRepo's make gen adds while GEN_EXTRA is set.
	genExtra = "packages/api-client/src/gen/extra.ts"
	// genFinding is gen-check's finding up to the first file.
	genFinding = "Generated files were stale or hand-edited [gen-up-to-date]. `make gen` has now rewritten them:\n  "
)

// noOuterMake keeps the make running the tests out of a sandbox's make.
var noOuterMake = []string{"MAKEFLAGS=", "MAKELEVEL=", "MFLAGS="}

func genRepo(t *testing.T) genBox {
	t.Helper()
	g := genBox{dir: sandbox(t), log: filepath.Join(t.TempDir(), "make.log")}
	writeLines(t, g.dir, layoutFile, templateLayout...) // not the repo's own: an adopter's paths differ from the tests'
	writeLines(t, g.dir, "api/openapi.yaml", "openapi: v1")
	writeLines(t, g.dir, "Makefile",
		"gen:",
		"\t@echo \"make $@\" >>\"$$GEN_LOG\"",
		"\t@test -z \"$$GEN_FAIL\"",
		"\t@mkdir -p "+filepath.Dir(genClient),
		"\t@sed 's/^/gen /' api/openapi.yaml >"+genClient,
		"\t@test -z \"$$GEN_EXTRA\" || echo x >"+genExtra,
		"\t@test -z \"$$GEN_DELETE\" || rm "+genClient)
	if code, out := execIn(t, g.dir, append([]string{"GEN_LOG=" + g.log}, noOuterMake...), "make", "gen"); code != 0 {
		t.Fatalf("make gen: exit %d\n%s", code, out)
	}
	commitAll(t, g.dir, "base")
	if err := os.Remove(g.log); err != nil {
		t.Fatal(err)
	}
	return g
}

// want runs `harness gen-check args...` in the sandbox with env, fails the test unless it exits code, and returns
// its stdout.
func (g genBox) want(t *testing.T, code int, args []string, env ...string) string {
	t.Helper()
	all := append(append([]string{"GEN_LOG=" + g.log}, noOuterMake...), env...)
	got, stdout, stderr := runAt(t, g.dir, append([]string{"gen-check"}, args...), all...)
	if got != code {
		t.Fatalf("harness gen-check %v (env %v): exit %d, want %d\nstdout:\n%s\nstderr:\n%s", args, env, got, code, stdout, stderr)
	}
	return stdout
}

// check is a gen-check run without flags, unchanged one with --unchanged.
func (g genBox) check(t *testing.T, code int, env ...string) string {
	t.Helper()
	return g.want(t, code, nil, env...)
}

func (g genBox) unchanged(t *testing.T, code int, env ...string) {
	t.Helper()
	g.want(t, code, []string{"--unchanged"}, env...)
}

// stamp is the stamp's content, "" when there is none.
func (g genBox) stamp(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(g.dir, genStamp))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// regenerated reports whether make gen ran since the log was last removed.
func (g genBox) regenerated(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(g.log)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// The cases of the former scripts/test/gen-check.bats, by their names there, then the fail-closed ones.
func TestGenCheck(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		run  func(t *testing.T, g genBox)
	}{
		{"a green run stamps; --unchanged then holds without regenerating", func(t *testing.T, g genBox) {
			g.unchanged(t, 1) // no stamp yet
			g.check(t, 0)
			if g.stamp(t) == "" {
				t.Fatal("a green run wrote no stamp")
			}
			if err := os.Remove(g.log); err != nil {
				t.Fatal(err)
			}
			g.unchanged(t, 0)
			if g.regenerated(t) {
				t.Fatal("--unchanged ran make gen")
			}
		}},
		{"a changed input (edited or new) breaks the stamp", func(t *testing.T, g genBox) {
			g.check(t, 0)
			writeLines(t, g.dir, "api/openapi.yaml", "openapi: v2")
			g.unchanged(t, 1)
			// Stale output: red, regenerated.
			if out, want := g.check(t, 1), genFinding+genClient+"\n"; out != want {
				t.Fatalf("stdout %q, want %q", out, want)
			}
			g.check(t, 0)
			g.unchanged(t, 0)

			writeLines(t, g.dir, "apps/api/db/queries/new.sql", "SELECT 1;")
			g.unchanged(t, 1)
		}},
		{"another effective STACK breaks the stamp: a narrower make gen ran fewer generators (ADR 0033)", func(t *testing.T, g genBox) {
			g.check(t, 0)
			g.unchanged(t, 1, "HARNESS_STACK=go")
			g.unchanged(t, 0)
		}},
		{"a hand edit of a generated file breaks the stamp, committed or not", func(t *testing.T, g genBox) {
			g.check(t, 0)
			add(t, g.dir, genClient, "// hand edit")
			g.unchanged(t, 1)
			commitAll(t, g.dir, "edit")
			g.unchanged(t, 1)
			if out := g.check(t, 1); !strings.Contains(out, "[gen-up-to-date]") {
				t.Fatalf("stdout %q, want it to contain [gen-up-to-date]", out)
			}
		}},
		{"a deleted generated file that make gen brings back is a finding", func(t *testing.T, g genBox) {
			if err := os.Remove(filepath.Join(g.dir, genClient)); err != nil {
				t.Fatal(err)
			}
			commitAll(t, g.dir, "delete")
			if out, want := g.check(t, 1), genFinding+genClient+"\n"; out != want {
				t.Fatalf("stdout %q, want %q", out, want)
			}
		}},
		{"a new file of make gen is a finding", func(t *testing.T, g genBox) {
			if out, want := g.check(t, 1, "GEN_EXTRA=1"), genFinding+genExtra+"\n"; out != want {
				t.Fatalf("stdout %q, want %q", out, want)
			}
		}},
		{"a generated file that make gen deletes is a finding, and no stamp", func(t *testing.T, g genBox) {
			if out, want := g.check(t, 1, "GEN_DELETE=1"), genFinding+genClient+"\n"; out != want {
				t.Fatalf("stdout %q, want %q", out, want)
			}
			if s := g.stamp(t); s != "" {
				t.Fatalf("a red run wrote the stamp %q", s)
			}
		}},
		{"a red run writes no stamp", func(t *testing.T, g genBox) {
			add(t, g.dir, genClient, "// hand edit")
			g.check(t, 1)
			if s := g.stamp(t); s != "" {
				t.Fatalf("a red run wrote the stamp %q", s)
			}
		}},
		{"a red run keeps the last green stamp, which no longer matches", func(t *testing.T, g genBox) {
			g.check(t, 0)
			green := g.stamp(t)
			add(t, g.dir, genClient, "// hand edit")
			g.check(t, 1)
			if s := g.stamp(t); s != green {
				t.Fatalf("stamp %q after a red run, want the green one %q", s, green)
			}
		}},
		{"scope full never skips (make check-all, CI)", func(t *testing.T, g genBox) {
			g.check(t, 0)
			g.unchanged(t, 1, "HARNESS_SCOPE=full")
			g.unchanged(t, 1, "HARNESS_SCOPE=other")
		}},
		{"a corrupt stamp means run", func(t *testing.T, g genBox) {
			g.check(t, 0)
			writeLines(t, g.dir, genStamp, "garbage")
			g.unchanged(t, 1)
		}},
		{"an empty HARNESS_SCOPE is scope changed", func(t *testing.T, g genBox) {
			g.check(t, 0)
			g.unchanged(t, 0, "HARNESS_SCOPE=")
			g.unchanged(t, 0, "HARNESS_SCOPE=changed")
		}},
		{"a fixture overlay is no generated file", func(t *testing.T, g genBox) {
			g.check(t, 0)
			writeLines(t, g.dir, "scripts/harness/fixtures/f/apps/x.gen.go", "package x")
			g.unchanged(t, 0)
			writeLines(t, g.dir, "apps/x.gen.go", "package x")
			g.unchanged(t, 1)
		}},
		{"an error means run with --unchanged and exit 2 without", func(t *testing.T, g genBox) {
			g.check(t, 0)
			if err := errors.Join(os.Remove(g.log), os.Remove(filepath.Join(g.dir, layoutFile))); err != nil {
				t.Fatal(err)
			}
			g.unchanged(t, 1)
			g.check(t, 2)
			if g.regenerated(t) {
				t.Fatal("make gen ran without a layout")
			}
		}},
		{"a failing make gen exits 2 and writes no stamp", func(t *testing.T, g genBox) {
			g.check(t, 2, "GEN_FAIL=1")
			if s := g.stamp(t); s != "" {
				t.Fatalf("stamp %q after a failing make gen", s)
			}
		}},
		{"a stamp it cannot write is best effort", func(t *testing.T, g genBox) {
			writeLines(t, g.dir, filepath.Dir(genStamp), "a file where the stamp's directory goes")
			g.check(t, 0)
			g.unchanged(t, 1)
		}},
		{"any other argument is a usage error", func(t *testing.T, g genBox) {
			g.want(t, exitUsage, []string{"--unchanged", "x"})
			g.want(t, exitUsage, []string{"--bogus"})
			if g.regenerated(t) {
				t.Fatal("a usage error ran make gen")
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t, genRepo(t))
		})
	}
}
