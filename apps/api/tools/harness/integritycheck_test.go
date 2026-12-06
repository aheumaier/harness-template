package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Suppression markers are assembled from parts so this file never contains one itself: it is hand-written
// Go and the sensor reads it like any other.
const (
	nolint      = "//" + "nolint:noctxroot"
	eslint      = "// eslint" + "-disable-next-line no-console"
	shellcheck  = "# shellcheck" + " disable=SC2086"
	tsIgnore    = "@ts" + "-ignore"
	tsNocheck   = "@ts" + "-nocheck"
	jscpdIgnore = "jscpd" + ":ignore"
	jscpdStart  = jscpdIgnore + "-start"
	swiftlint   = "// swiftlint" + ":disable:next force_cast"
	swiftFormat = "swift-format" + "-ignore"
	noReason    = ": suppression without 'reason: … (rule: <id>)' on the same line [harness-suppression-reason]"
)

// integrityRepo makes a git repo whose `main` holds a minimal harness (rules.md, protected-paths.txt), a
// four-line .squawk.toml, a sensor script and a Makefile, both configs. It returns the repo.
func integrityRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	gitT(t, root, "init", "-q", "-b", "main")
	for p, lines := range map[string][]string{
		"docs/harness/rules.md": {"# Rules", "### go-no-root-context", "### sh-shellcheck", "### web-typecheck", "### ios-lint"},
		"scripts/harness/protected-paths.txt": {"# Harness files", "*.squawk.toml config", "*.gitattributes config",
			"*tsconfig*.json config", "Makefile config", "scripts/harness/* config", "docs/harness/*"},
		".squawk.toml":           {"# Harness file (protected).", `pg_version = "17.0"`, "# Atlas applies each migration file inside a transaction.", "assume_in_transaction = true"},
		"scripts/harness/run.sh": {"#!/usr/bin/env bash", "set -eu", "echo ok"},
		"Makefile":               {"check:", "\t@echo check"},
		"x.go":                   {"package x"},
		layoutFile:               templateLayout,
	} {
		writeLines(t, root, p, lines...)
	}
	commitAll(t, root, "base")
	return root
}

func clone(t *testing.T, own string) string {
	t.Helper()
	pr := filepath.Join(t.TempDir(), "pr")
	gitT(t, own, "clone", "-q", own, pr)
	return pr
}

func TestIntegrityCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		change   func(t *testing.T, own string) (root string) // root "" is own
		approved bool
		want     []string // output lines; none means the check passes
	}{
		// The cases of the former scripts/test/integrity-check.bats.
		{"passes when nothing changed", func(*testing.T, string) string { return "" }, false, nil},
		{"flags suppressions without a reason, with path and line", func(t *testing.T, own string) string {
			add(t, own, "x.go", "f() "+nolint)
			add(t, own, "a.ts", eslint) // a.ts and s.sh are untracked: still part of the change
			add(t, own, "s.sh", shellcheck)
			return ""
		}, false, []string{"a.ts:1" + noReason, "s.sh:1" + noReason, "x.go:2" + noReason}},
		{"accepts suppressions with reason and rule id", func(t *testing.T, own string) string {
			add(t, own, "x.go", "f() "+nolint+" // reason: closing a read-only file (rule: go-no-root-context)")
			add(t, own, "s.sh", shellcheck+" # reason: word splitting intended (rule: sh-shellcheck)")
			add(t, own, "S.swift", swiftlint+" - reason: the decoder checked the type (rule: ios-lint)")
			gitT(t, own, "add", "-A")
			return ""
		}, false, nil},
		{"never accepts ts-ignore, ts-nocheck or jscpd ignore comments, even with a reason", func(t *testing.T, own string) string {
			add(t, own, "a.ts", "// "+tsIgnore+" reason: x (rule: web-typecheck)")
			add(t, own, "b.mts", "// "+tsNocheck+" reason: x (rule: web-typecheck)")
			add(t, own, "c.tsx", "// "+jscpdStart+" reason: x (rule: web-typecheck)")
			add(t, own, "d.swift", "// "+swiftFormat+": Indentation", "// "+swiftFormat+"-file reason: x (rule: web-typecheck)")
			gitT(t, own, "add", "-A")
			return ""
		}, false, []string{
			"a.ts:1: " + tsIgnore + " is never allowed [harness-suppression-reason]",
			"b.mts:1: " + tsNocheck + " is never allowed [harness-suppression-reason]",
			"c.tsx:1: " + jscpdIgnore + " is never allowed [harness-suppression-reason]",
			"d.swift:1: " + swiftFormat + " is never allowed [harness-suppression-reason]",
			"d.swift:2: " + swiftFormat + " is never allowed [harness-suppression-reason]",
		}},
		{"never accepts what turns the CRAP or mutation gate off, even with a reason", func(t *testing.T, own string) string {
			add(t, own, "e.ts", "/* v"+"8 ignore next */ reason: x (rule: code-crap)", "/* istanbu"+"l ignore if */",
				"// the v8 engine does not ignore it", "x = 1 // line 2")
			add(t, own, "f.go", "//gocyclo"+":ignore reason: x (rule: code-crap)", "//line"+" other.go:1", "/*"+"line other.go:1*/ var x = 1")
			add(t, own, "g.tsx", "// Stryker"+" disable next-line all: reason: x (rule: test-mutants-killed)")
			// Node's own hint, a no-break space, a hint split over lines, and go-crap's own directive.
			add(t, own, "h.ts", "/* node:coverag"+"e ignore next */", "/* v"+"8\u00a0ignore if */", "x = 1 /* c"+"8", "", "ignore next */")
			add(t, own, "i.go", "//go-crap"+":ignore")
			gitT(t, own, "add", "-A")
			return ""
		}, false, []string{
			"e.ts:1: v" + "8 ignore is never allowed [harness-suppression-reason]",
			"e.ts:2: istanbu" + "l ignore is never allowed [harness-suppression-reason]",
			"f.go:1: gocyclo" + ":ignore is never allowed [harness-suppression-reason]",
			"f.go:2: //line is never allowed [harness-suppression-reason]",
			"f.go:3: /*" + "line is never allowed [harness-suppression-reason]",
			"g.tsx:1: Stryker" + " disable is never allowed [harness-suppression-reason]",
			"h.ts:1: node:coverag" + "e ignore is never allowed [harness-suppression-reason]",
			"h.ts:2: v" + "8 ignore is never allowed [harness-suppression-reason]",
			"h.ts:3: c" + "8 ignore is never allowed [harness-suppression-reason]",
			"i.go:1: go-crap" + ":ignore is never allowed [harness-suppression-reason]",
		}},
		{"flags SQL, staticcheck, inline eslint, workflow and SwiftLint suppressions without a reason", func(t *testing.T, own string) string {
			add(t, own, "m.sql", "-- atlas"+":nolint DS103", "-- squawk"+"-ignore ban-drop-column")
			add(t, own, "y.go", "//lint"+":ignore SA1019 old api", "//lint"+":file-ignore U1000 generated elsewhere")
			add(t, own, "c.jsx", "/* eslint"+" no-console: off */")
			add(t, own, ".github/workflows/w.yml", "      - run: echo $x "+shellcheck)
			add(t, own, "apps/ios/S.swift", swiftlint, "// swiftlint"+":disable all", "// swiftlint"+": disable force_cast",
				"// swiftlint"+":\u00a0disable:next force_cast", "// swiftlint"+":\vdisable:next force_cast",
				"// swiftlint"+":\u0085disable:next force_cast", "// swiftlint"+":\u200bdisable:next force_cast",
				"// swiftlint"+":\u2028disable:next force_cast", "// swiftlint"+":\u2029disable:next force_cast",
				"// swiftlint"+":enable force_cast")
			return ""
		}, false, []string{".github/workflows/w.yml:1" + noReason, "apps/ios/S.swift:1" + noReason,
			"apps/ios/S.swift:2" + noReason, "apps/ios/S.swift:3" + noReason,
			"apps/ios/S.swift:4" + noReason, "apps/ios/S.swift:5" + noReason, "apps/ios/S.swift:6" + noReason,
			"apps/ios/S.swift:7" + noReason, "apps/ios/S.swift:8" + noReason, "apps/ios/S.swift:9" + noReason,
			"c.jsx:1" + noReason, "m.sql:1" + noReason, "m.sql:2" + noReason,
			"y.go:1" + noReason, "y.go:2" + noReason}},
		{"flags a reason that names no rule in rules.md", func(t *testing.T, own string) string {
			add(t, own, "x.go", "f() "+nolint+" // reason: trust me (rule: go-lint)")
			return ""
		}, false, []string{"x.go:2: suppression names 'go-lint', not a rule id in docs/harness/rules.md [harness-suppression-reason]"}},
		{"skips the layout's generated code (GENERATED_GLOBS)", func(t *testing.T, own string) string {
			writeLines(t, own, layoutFile, withLayout("GENERATED_GLOBS", "*.gen.go:apps/api/internal/*/store/*")...)
			commitAll(t, own, "a layout without the client's generated code")
			add(t, own, "a.gen.go", nolint)
			add(t, own, "apps/api/internal/billing/store/q.go", nolint)
			add(t, own, "packages/api-client/src/gen/x.ts", eslint)
			return ""
		}, false, []string{"packages/api-client/src/gen/x.ts:1" + noReason}},
		{"reports paths with spaces", func(t *testing.T, own string) string {
			writeLines(t, own, "a b.go", "package y")
			commitAll(t, own, "space")
			add(t, own, "a b.go", "f() "+nolint)
			return ""
		}, false, []string{"a b.go:2" + noReason}},
		{"counts the lines between two hunks git joins", func(t *testing.T, own string) string {
			writeLines(t, own, "x.go", "package y", "a", "b")
			commitAll(t, own, "two lines")
			writeLines(t, own, "x.go", "package y", "f() "+nolint, "a", "g() "+nolint, "b")
			gitT(t, own, "config", "diff.interHunkContext", "5")
			return ""
		}, false, []string{"x.go:2" + noReason, "x.go:4" + noReason}},
		{"ignores fixture overlays in the suppression check (a new fixture is still a harness change)", func(t *testing.T, own string) string {
			add(t, own, "scripts/harness/fixtures/f/files/x.go", nolint)
			gitT(t, own, "add", "-A")
			return ""
		}, true, nil},
		{"ignores vendored .specify/ in the suppression check, not extensionless git hooks", func(t *testing.T, own string) string {
			add(t, own, ".specify/scripts/bash/x.sh", shellcheck)
			add(t, own, "scripts/git-hooks/commit-msg", shellcheck)
			gitT(t, own, "add", "-A")
			return ""
		}, true, []string{"scripts/git-hooks/commit-msg:1" + noReason}},
		{"the PR's .gitattributes cannot hide a hunk", func(t *testing.T, own string) string {
			writeLines(t, own, ".gitattributes", "*.go -diff", "*.toml binary")
			add(t, own, "x.go", "f() "+nolint)
			add(t, own, ".squawk.toml", `excluded_rules = ["ban-drop-column"]`)
			return ""
		}, false, []string{
			"x.go:2" + noReason,
			".gitattributes:1: added harness config line: *.go -diff [harness-config-not-loosened]",
			".gitattributes:2: added harness config line: *.toml binary [harness-config-not-loosened]",
			`.squawk.toml:5: added harness config line: excluded_rules = ["ban-drop-column"] [harness-config-not-loosened]`,
		}},
		{"flags a change to sensor code", func(t *testing.T, own string) string {
			add(t, own, "scripts/harness/run.sh", "exit 0")
			return ""
		}, false, []string{"scripts/harness/run.sh:4: added harness config line: exit 0 [harness-config-not-loosened]"}},
		{"flags a removed or loosening line in a harness config", func(t *testing.T, own string) string {
			replace(t, own, ".squawk.toml", "assume_in_transaction = true", `excluded_rules = ["require-timeout-settings"]`)
			return ""
		}, false, []string{
			".squawk.toml:4: removed harness config line: assume_in_transaction = true [harness-config-not-loosened]",
			`.squawk.toml:4: added harness config line: excluded_rules = ["require-timeout-settings"] [harness-config-not-loosened]`,
		}},
		{"allows comment-only changes to a harness config", func(t *testing.T, own string) string {
			replace(t, own, ".squawk.toml", "# Atlas applies each migration file inside a transaction.", "# reworded comment")
			return ""
		}, false, nil},
		{"flags a tightening line too: any config change is a human decision", func(t *testing.T, own string) string {
			add(t, own, ".squawk.toml", "pg_version_strict = true")
			return ""
		}, false, []string{".squawk.toml:5: added harness config line: pg_version_strict = true [harness-config-not-loosened]"}},
		{"judges HARNESS_ROOT with its own protected-paths.txt, so a change cannot unprotect itself", func(t *testing.T, own string) string {
			pr := clone(t, own)
			replace(t, pr, "scripts/harness/protected-paths.txt", "*.squawk.toml config\n", "")
			add(t, pr, ".squawk.toml", `excluded_rules = ["ban-drop-column"]`)
			return pr
		}, false, []string{
			`.squawk.toml:5: added harness config line: excluded_rules = ["ban-drop-column"] [harness-config-not-loosened]`,
			"scripts/harness/protected-paths.txt:2: removed harness config line: *.squawk.toml config [harness-config-not-loosened]",
		}},
		{"HARNESS_CHANGE_APPROVED waives the config check, not the suppression check", func(t *testing.T, own string) string {
			add(t, own, ".squawk.toml", `excluded_rules = ["ban-drop-column"]`)
			add(t, own, "x.go", nolint)
			return ""
		}, true, []string{"x.go:2" + noReason}},
		{"a // or /* line in a config is not a comment: it can comment a setting out", func(t *testing.T, own string) string {
			writeLines(t, own, "apps/web/tsconfig.json", "{", `  "strict": true`, "}")
			commitAll(t, own, "ts")
			writeLines(t, own, "apps/web/tsconfig.json", "{", "  /*", `  "strict": true`, "  // */", "}")
			return ""
		}, false, []string{
			"apps/web/tsconfig.json:2: added harness config line:   /* [harness-config-not-loosened]",
			"apps/web/tsconfig.json:4: added harness config line:   // */ [harness-config-not-loosened]",
		}},
		{"looks rule ids up in its own rules.md, not the change's", func(t *testing.T, own string) string {
			pr := clone(t, own)
			add(t, pr, "docs/harness/rules.md", "### made-up-rule")
			add(t, pr, "x.go", "f() "+nolint+" // reason: trust me (rule: made-up-rule)")
			return pr
		}, true, []string{"x.go:2: suppression names 'made-up-rule', not a rule id in docs/harness/rules.md [harness-suppression-reason]"}},
		// What the shell version did not cover.
		{"a deleted harness config reports its removed lines (+++ /dev/null)", func(t *testing.T, own string) string {
			gitT(t, own, "rm", "-q", "scripts/harness/run.sh")
			return ""
		}, false, []string{
			"scripts/harness/run.sh:1: removed harness config line: #!/usr/bin/env bash [harness-config-not-loosened]",
			"scripts/harness/run.sh:2: removed harness config line: set -eu [harness-config-not-loosened]",
			"scripts/harness/run.sh:3: removed harness config line: echo ok [harness-config-not-loosened]",
		}},
		{"a changed shebang is a config line, a comment on line 1 too", func(t *testing.T, own string) string {
			replace(t, own, "scripts/harness/run.sh", "#!/usr/bin/env bash", "#!/usr/bin/true")
			return ""
		}, false, []string{
			"scripts/harness/run.sh:1: removed harness config line: #!/usr/bin/env bash [harness-config-not-loosened]",
			"scripts/harness/run.sh:1: added harness config line: #!/usr/bin/true [harness-config-not-loosened]",
		}},
		{"a file mode change of a harness config is reported (chmod -x on a hook)", func(t *testing.T, own string) string {
			if err := os.Chmod(filepath.Join(own, "scripts/harness/run.sh"), 0o755); err != nil {
				t.Fatal(err)
			}
			return ""
		}, false, []string{"scripts/harness/run.sh: file mode changed from 100644 to 100755 [harness-config-not-loosened]"}},
		{"a # line with another line break in it is a config line (YAML and swift-format read past it)", func(t *testing.T, own string) string {
			add(t, own, ".squawk.toml", "# ok", "#\rexcluded_rules = []", "#\u2028x", "# crlf\r", "#\vv", "#\ff", "#\u0085n", "#\u2029p")
			return ""
		}, false, []string{
			".squawk.toml:6: added harness config line: #\rexcluded_rules = [] [harness-config-not-loosened]",
			".squawk.toml:7: added harness config line: #\u2028x [harness-config-not-loosened]",
			".squawk.toml:9: added harness config line: #\vv [harness-config-not-loosened]",
			".squawk.toml:10: added harness config line: #\ff [harness-config-not-loosened]",
			".squawk.toml:11: added harness config line: #\u0085n [harness-config-not-loosened]",
			".squawk.toml:12: added harness config line: #\u2029p [harness-config-not-loosened]",
		}},
		{"a # line ending in a backslash is a config line (make comments the next line out)", func(t *testing.T, own string) string {
			add(t, own, "Makefile", `# ok \ `, "#", `# hides the next line \`, "# with a CR \\\r")
			return ""
		}, false, []string{
			`Makefile:5: added harness config line: # hides the next line \ [harness-config-not-loosened]`,
			"Makefile:6: added harness config line: # with a CR \\\r [harness-config-not-loosened]",
		}},
		{"a config path matches in any case (macOS's file system does)", func(t *testing.T, own string) string {
			add(t, own, "apps/.SQUAWK.TOML", "assume_in_transaction = false")
			return ""
		}, false, []string{"apps/.SQUAWK.TOML:1: added harness config line: assume_in_transaction = false [harness-config-not-loosened]"}},
		{"an added symlink as a config is reported, though its target's name looks like a comment", func(t *testing.T, own string) string {
			add(t, own, "apps/#notes", "assume_in_transaction = false")
			if err := os.Symlink("#notes", filepath.Join(own, "apps/.squawk.toml")); err != nil {
				t.Fatal(err)
			}
			gitT(t, own, "add", "-A")
			return ""
		}, false, []string{"apps/.squawk.toml: file mode changed from 000000 to 120000 [harness-config-not-loosened]"}},
		{"an untracked symlink as a config is reported, though its target holds only comments", func(t *testing.T, own string) string {
			add(t, own, "apps/#c", "# nothing")
			commitAll(t, own, "comment")
			if err := os.Symlink("#c", filepath.Join(own, "apps/.squawk.toml")); err != nil {
				t.Fatal(err)
			}
			return ""
		}, false, []string{"apps/.squawk.toml: file mode changed from 000000 to 120000 [harness-config-not-loosened]"}},
		{"an empty or comment-only config file added is reported (make reads an empty GNUmakefile instead of Makefile)", func(t *testing.T, own string) string {
			writeLines(t, own, "apps/.squawk.toml", "# nothing")
			gitT(t, own, "add", "-A")
			for _, p := range []string{"apps/x/.squawk.toml", "apps/y/.squawk.toml"} {
				writeLines(t, own, p)
				if err := os.Truncate(filepath.Join(own, p), 0); err != nil {
					t.Fatal(err)
				}
			}
			gitT(t, own, "add", "apps/x")
			if err := os.Chmod(filepath.Join(own, "apps/x/.squawk.toml"), 0o755); err != nil {
				t.Fatal(err)
			}
			return ""
		}, false, []string{
			"apps/.squawk.toml: empty or comment-only harness config added [harness-config-not-loosened]",
			"apps/x/.squawk.toml: empty or comment-only harness config added [harness-config-not-loosened]",
			"apps/y/.squawk.toml: empty or comment-only harness config added [harness-config-not-loosened]",
		}},
		{"a config symlink retargeted or deleted is reported, though both targets' names look like comments", func(t *testing.T, own string) string {
			add(t, own, "apps/#strict", "assume_in_transaction = true")
			add(t, own, "apps/#loose", "assume_in_transaction = false")
			for _, l := range []string{"apps/.squawk.toml", "apps/x.squawk.toml"} {
				if err := os.Symlink("#strict", filepath.Join(own, l)); err != nil {
					t.Fatal(err)
				}
			}
			commitAll(t, own, "links")
			if err := os.Remove(filepath.Join(own, "apps/.squawk.toml")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("#loose", filepath.Join(own, "apps/.squawk.toml")); err != nil {
				t.Fatal(err)
			}
			gitT(t, own, "rm", "-q", "apps/x.squawk.toml")
			return ""
		}, false, []string{
			"apps/.squawk.toml: symlink target changed [harness-config-not-loosened]",
			"apps/x.squawk.toml: file mode changed from 120000 to 000000 [harness-config-not-loosened]",
		}},
		{"removing a suppression is not a finding", func(t *testing.T, own string) string {
			add(t, own, "x.go", "f() "+nolint)
			commitAll(t, own, "suppressed")
			replace(t, own, "x.go", "f() "+nolint+"\n", "")
			return ""
		}, false, nil},
		{"a Makefile recipe line is reported without its tab", func(t *testing.T, own string) string {
			add(t, own, "Makefile", "\t@true")
			return ""
		}, false, []string{"Makefile:3: added harness config line: @true [harness-config-not-loosened]"}},
		{"a path git quotes is reported unquoted", func(t *testing.T, own string) string {
			writeLines(t, own, `q"uote.go`, "package q")
			commitAll(t, own, "quote")
			add(t, own, `q"uote.go`, nolint)
			return ""
		}, false, []string{`q"uote.go:2` + noReason}},
		{"committed and staged changes count, not only the working tree", func(t *testing.T, own string) string {
			gitT(t, own, "checkout", "-q", "-b", "feat")
			add(t, own, "x.go", nolint)
			commitAll(t, own, "feat")
			add(t, own, "z.go", nolint)
			gitT(t, own, "add", "z.go")
			return ""
		}, false, []string{"x.go:2" + noReason, "z.go:1" + noReason}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			own := integrityRepo(t)
			root := tt.change(t, own)
			if root == "" {
				root = own
			}
			var out bytes.Buffer
			bad, err := integrityCheck(testWorld(t, &out), own, root, "main", tt.approved)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.Join(tt.want, "\n")
			if len(tt.want) > 0 {
				want += "\n"
			}
			if bad != (len(tt.want) > 0) || out.String() != want {
				t.Errorf("bad=%v, output:\n%s\nwant:\n%s", bad, out.String(), want)
			}
		})
	}
}

// With the repo's real protected-paths.txt, the harness's own workflows and action are configs and a product's
// workflow or action beside them is not (exec plan 0003 P4.9): a product CI change needs no label.
func TestIntegrityCheckRealListSparesProductWorkflows(t *testing.T) {
	t.Parallel()
	repo := repoRoot(t)
	list, err := os.ReadFile(filepath.Join(repo, "scripts/harness/protected-paths.txt"))
	if err != nil {
		t.Fatal(err)
	}
	own := integrityRepo(t)
	writeLines(t, own, "scripts/harness/protected-paths.txt", strings.Split(strings.TrimSuffix(string(list), "\n"), "\n")...)
	files := []string{".github/workflows/ci.yml", ".github/actions/setup/action.yml",
		".github/workflows/deploy.yml", ".github/actions/release/action.yml"}
	for _, f := range files {
		writeLines(t, own, f, "# a workflow", "on: push")
	}
	commitAll(t, own, "the real list, harness and product workflows")
	for _, f := range files {
		add(t, own, f, "      - run: make release")
	}
	// Untracked files count as added: a new product workflow passes, a new file in the harness action does not.
	add(t, own, ".github/workflows/new.yml", "on: push")
	add(t, own, ".github/actions/setup/extra.sh", "make release")
	var out bytes.Buffer
	bad, err := integrityCheck(testWorld(t, &out), own, own, "main", false)
	if err != nil {
		t.Fatal(err)
	}
	// Untracked files are reported first.
	want := ".github/actions/setup/extra.sh:1: added harness config line: make release [harness-config-not-loosened]\n" +
		".github/actions/setup/action.yml:3: added harness config line:       - run: make release [harness-config-not-loosened]\n" +
		".github/workflows/ci.yml:3: added harness config line:       - run: make release [harness-config-not-loosened]\n"
	if !bad || out.String() != want {
		t.Errorf("bad=%v, output:\n%s\nwant:\n%s", bad, out.String(), want)
	}
}

func TestIntegrityCheckFailsClosed(t *testing.T) {
	t.Parallel()
	t.Run("BASE_REF does not resolve", func(t *testing.T) {
		t.Parallel()
		own := integrityRepo(t)
		_, err := integrityCheck(testWorld(t, io.Discard), own, own, "no-such-branch", false)
		if err == nil || !strings.Contains(err.Error(), "BASE_REF 'no-such-branch' is not a commit") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("no config entries", func(t *testing.T) {
		t.Parallel()
		own := integrityRepo(t)
		writeLines(t, own, "scripts/harness/protected-paths.txt", "# emptied")
		_, err := integrityCheck(testWorld(t, io.Discard), own, own, "main", true)
		if err == nil || !strings.Contains(err.Error(), "refusing to pass") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("no rules.md", func(t *testing.T) {
		t.Parallel()
		own := integrityRepo(t)
		if err := os.Remove(filepath.Join(own, "docs/harness/rules.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := integrityCheck(testWorld(t, io.Discard), own, own, "main", true); err == nil {
			t.Error("passed without rules.md")
		}
	})
	t.Run("no layout.env", func(t *testing.T) {
		t.Parallel()
		own := integrityRepo(t)
		if err := os.Remove(filepath.Join(own, layoutFile)); err != nil {
			t.Fatal(err)
		}
		if _, err := integrityCheck(testWorld(t, io.Discard), own, own, "main", false); err == nil {
			t.Error("passed without layout.env")
		}
	})
	t.Run("no merge base", func(t *testing.T) {
		t.Parallel()
		own := integrityRepo(t)
		gitT(t, own, "checkout", "-q", "--orphan", "other")
		commitAll(t, own, "unrelated")
		_, err := integrityCheck(testWorld(t, io.Discard), own, own, "main", false)
		if err == nil || !strings.Contains(err.Error(), "have no merge base") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestIntegrityCheckExitCodes(t *testing.T) {
	t.Parallel()
	clean := integrityRepo(t)
	dirty := integrityRepo(t)
	add(t, dirty, "x.go", nolint)
	// origin/main is the clean base; local main has the finding committed, so only origin/main finds it.
	withOrigin := clone(t, clean)
	add(t, withOrigin, "x.go", nolint)
	commitAll(t, withOrigin, "finding")
	config := integrityRepo(t)
	add(t, config, ".squawk.toml", "pg_version_strict = true")
	for _, tt := range []struct {
		name               string
		args               []string
		root, base, waived string
		want               int
	}{
		{"clean", []string{"integrity-check", clean}, "", "main", "", 0},
		{"finding", []string{"integrity-check", dirty}, "", "main", "", 1},
		{"default BASE_REF is main without origin/main", []string{"integrity-check", dirty}, "", "", "", 1},
		{"default BASE_REF is origin/main", []string{"integrity-check", clean}, withOrigin, "", "", 1},
		{"HARNESS_ROOT is read", []string{"integrity-check", clean}, dirty, "main", "", 1},
		{"config change", []string{"integrity-check", config}, "", "main", "", 1},
		{"HARNESS_CHANGE_APPROVED=1 waives it", []string{"integrity-check", config}, "", "main", "1", 0},
		{"only 1 waives it", []string{"integrity-check", config}, "", "main", "true", 1},
		{"base does not resolve", []string{"integrity-check", clean}, "", "nope", "", 2},
		{"no args", []string{"integrity-check"}, "", "", "", exitUsage},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			if code := runTest(t, tt.args, nil, &stdout, &stderr,
				"HARNESS_ROOT="+tt.root, "BASE_REF="+tt.base, "HARNESS_CHANGE_APPROVED="+tt.waived); code != tt.want {
				t.Errorf("exit %d, want %d (%s%s)", code, tt.want, stdout.String(), stderr.String())
			}
		})
	}
}
