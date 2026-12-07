package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Shared helpers for a subcommand that runs other tools: the test binary stands in for them (TestMain's
// fakeTools), and wantRun checks what the subcommand prints.

// fakesOnPath puts the test binary into dir/bin as each of names and returns the PATH that finds them first;
// TestMain runs each as the fake its name says.
func fakesOnPath(t *testing.T, dir string, names ...string) string {
	t.Helper()
	for _, n := range names {
		linkTestBinary(t, filepath.Join(dir, "bin", n))
	}
	return "PATH=" + filepath.Join(dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")
}

// onlyOnPath is a directory holding only tools (names looked up in PATH, or paths), each linked in by its base
// name, for a PATH without the fakes.
func onlyOnPath(t *testing.T, tools ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range tools {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("%v (make setup installs the pinned tools in .bin)", err)
		}
		if err := os.Symlink(p, filepath.Join(dir, filepath.Base(tool))); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// wantRun dispatches args (a subcommand and its arguments) with env, fails unless it exits code, and checks that
// its output, stdout and stderr together, holds each of want; it returns that output.
func wantRun(t *testing.T, env []string, code int, want []string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if got := runTest(t, args, nil, &out, &out, env...); got != code {
		t.Fatalf("%v: exit %d, want %d:\n%s", args, got, code, out.String())
	}
	for _, w := range want {
		if !strings.Contains(out.String(), w) {
			t.Errorf("%v: output lacks %q:\n%s", args, w, out.String())
		}
	}
	return out.String()
}
