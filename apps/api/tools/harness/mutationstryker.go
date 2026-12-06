package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The Stryker half of harness mutation (mutation.go): one JS workspace's run, its report and its config.

// strykerSetup is what a workspace with tests needs for Stryker.
func strykerSetup(ws string) string {
	return fmt.Sprintf(`add "mutation": "stryker run" to %[1]s/package.json, the devDependencies @stryker-mutator/core and`+
		` @stryker-mutator/vitest-runner at the versions apps/web/package.json pins (pnpm -C %[1]s add -D --save-exact ...)`+
		` and a stryker.config.json copied from apps/web (apps/web/AGENTS.md)`, ws)
}

var (
	strykerNotFoundRE = regexp.MustCompile(`stryker: (command )?not found`)
	// Stryker's warning for a --mutate glob that matches no file it reads (one under node_modules/ or reports/).
	strykerNoFilesRE = regexp.MustCompile(`Glob pattern "([^"]*)" did not result in any files`)
)

// runStryker mutates the files (repo paths) of the workspace ws with its mutation script and returns their
// mutants.tsv rows; a workspace without tests gives a notests row per file.
func runStryker(w world, root, out, ws string, files []string, opts strykerOpts) ([]string, error) {
	// Keys match exactly, as in JavaScript: encoding/json's struct fields would take "Scripts" too.
	var pkg map[string]any
	if err := readJSON(filepath.Join(root, ws, "package.json"), &pkg); err != nil {
		return nil, fmt.Errorf("cannot read %s/package.json: %w", ws, err)
	}
	scripts, ok := pointer(pkg, "/scripts").(map[string]any)
	if pkg == nil || (!ok && pointer(pkg, "/scripts") != nil) {
		return nil, fmt.Errorf("%s/package.json is not an object with an object or null \"scripts\": fix its JSON", ws)
	}
	switch {
	case scripts["mutation"] == "stryker run":
	case truthy(scripts["mutation"]):
		return nil, fmt.Errorf("%s/package.json's mutation script must be exactly `stryker run`: the harness reads Stryker's report", ws)
	case truthy(scripts["test"]):
		return nil, fmt.Errorf("%s has a test script but no mutation script: %s", ws, strykerSetup(ws))
	default:
		var rows []string
		for _, f := range files {
			rows = append(rows, ws+"\t"+f+"\t-\tnotests")
		}
		return rows, nil
	}
	if scripts["premutation"] != nil || scripts["postmutation"] != nil { // pnpm run runs them around the script
		return nil, fmt.Errorf("%s/package.json has a premutation or postmutation script: remove it, the harness reads Stryker's report", ws)
	}
	if err := needTools(w, "pnpm", "node"); err != nil { // pnpm runs on node
		return nil, err
	}
	if err := strykerConfigOK(root, ws); err != nil {
		return nil, err
	}
	// Stryker reads --mutate as globs: [ and ] are escaped. A range is `<glob>:<first>-<last>`.
	var mutate []string
	for _, f := range files {
		glob := strings.NewReplacer("[", `\[`, "]", `\]`).Replace(strings.TrimPrefix(f, ws+"/"))
		if _, ok := opts.ranges[f]; !ok {
			mutate = append(mutate, glob)
		}
		for _, r := range opts.ranges[f] {
			mutate = append(mutate, fmt.Sprintf("%s:%d-%d", glob, r[0], r[1]))
		}
	}
	reports := filepath.Join(root, ws, "reports")
	report := filepath.Join(reports, "mutation", "mutation.json")
	if err := os.Remove(report); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	args := []string{"run", "--silent", "mutation", "stryker.config.json", "--mutate", strings.Join(mutate, ","),
		"--reporters", "json", "--cleanTempDir", "always", "--logLevel", "info"} // info: strykerNoFilesRE's warning
	var fingerprint string
	if opts.incremental != "" {
		incremental := filepath.Join(opts.incremental, strings.ReplaceAll(ws, "/", "_")+".json")
		fingerprint = incremental + ".sha256"
		if err := keepIncremental(opts.fingerprint, incremental, fingerprint); err != nil {
			return nil, err
		}
		args = append(args, "--incremental", "--incrementalFile", incremental)
	}
	cmd := w.command("pnpm", args...)
	cmd.Dir = filepath.Join(root, ws)
	log, failed, err := runLogged(w, cmd, filepath.Join(out, "run.log"))
	switch {
	case err != nil:
		return nil, err
	case failed && strykerNotFoundRE.Match(log):
		return nil, fmt.Errorf("%s cannot run stryker: %s", ws, strykerSetup(ws))
	case failed:
		return nil, testsFail(fmt.Sprintf("pnpm run mutation failed in %s (make test-web shows a test failure; otherwise run make setup)", ws))
	case strykerNoFilesRE.Match(log):
		return nil, fmt.Errorf("Stryker did not read %s in %s (a path it ignores, such as node_modules/): move the file", strykerNoFilesRE.FindSubmatch(log)[1], ws)
	}
	if _, err := os.Stat(report); err != nil {
		return nil, fmt.Errorf("no Stryker json report at %s (the mutation script of %s must be stryker run)", report, ws)
	}
	kept := filepath.Join(out, "ws", strings.ReplaceAll(ws, "/", "_")+".json")
	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		return nil, err
	}
	if err := moveFile(report, kept); err != nil {
		return nil, err
	}
	_ = os.Remove(filepath.Dir(report)) // only when empty: anything else there is not ours
	_ = os.Remove(reports)
	rows, err := strykerRows(kept, ws, files)
	if err != nil {
		return nil, fmt.Errorf("unparseable Stryker report %s: %v", kept, err)
	}
	if fingerprint != "" {
		if err := os.MkdirAll(filepath.Dir(fingerprint), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(fingerprint, []byte(opts.fingerprint), 0o644); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// keepIncremental removes Stryker's incremental file and the fingerprint file it was made at unless that holds
// sum: a failed run then cannot leave a stale pair.
func keepIncremental(sum, incremental, fingerprint string) error {
	if b, err := os.ReadFile(fingerprint); err == nil && string(b) == sum {
		return nil
	}
	for _, f := range []string{fingerprint, incremental} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// strykerFingerprint hashes what Stryker's incremental file does not track: every file, as on disk (git's tracked
// and untracked ones), of every workspace (a WEB_GLOBS directory with a package.json; one may import another) and
// at the repo's root (package.json, the lockfile, tsconfig.base.json). Stryker trusts a mutant's earlier result
// while its own file and tests are unchanged, even after a change to a helper, a config or a dependency; the gate
// keeps its incremental file only while this is the same.
func strykerFingerprint(w world, root string, l layout) (string, error) {
	specs := []string{":(glob)*"}
	for _, g := range l.list("WEB_GLOBS") {
		manifests, err := w.lsFiles(root, "-co", "--exclude-standard", "--", ":(glob)"+g+"/package.json")
		if err != nil {
			return "", err
		}
		for _, m := range manifests {
			specs = append(specs, ":(literal)"+strings.TrimSuffix(m, "package.json"))
		}
	}
	files, err := w.lsFiles(root, append([]string{"-co", "--exclude-standard", "--"}, specs...)...)
	if err != nil {
		return "", err
	}
	return w.contentHash(root, files)
}

// truthy is JavaScript's truthiness for a package.json script: a non-empty string, true or a non-zero number.
func truthy(v any) bool {
	return v != nil && v != "" && v != false && v != 0.0
}

// strykerConfigOK fails unless the workspace's stryker.config.json is readable and loosens nothing.
func strykerConfigOK(root, ws string) error {
	file := filepath.Join(root, ws, "stryker.config.json")
	if _, err := os.Stat(file); err != nil {
		return fmt.Errorf("%s has no stryker.config.json: %s", ws, strykerSetup(ws))
	}
	var c map[string]any
	if err := readJSON(file, &c); err != nil {
		return fmt.Errorf("unparseable %s/stryker.config.json: %w", ws, err)
	}
	if c == nil {
		return fmt.Errorf("unparseable %s/stryker.config.json: not an object", ws)
	}
	var set []string
	for _, k := range []string{"/thresholds/break", "/excludedMutations", "/mutator/excludedMutations"} {
		if pointer(c, k) != nil { // a json null is unset, as in JavaScript
			set = append(set, strings.ReplaceAll(k[1:], "/", "."))
		}
	}
	if len(set) > 0 {
		return fmt.Errorf("%s/stryker.config.json sets %s: the harness, not Stryker, decides what fails (ADR 0023, ADR 0051); remove it",
			ws, strings.Join(set, ", "))
	}
	return nil
}
