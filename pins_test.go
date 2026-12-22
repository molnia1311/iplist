package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Tool versions are pinned once, and the other files must agree. A failure here
// names the files to align: fix the pin, not the test.
func TestGoVersionPinsAgree(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	want := pin(t, filepath.Join(root, "go.mod"), `(?m)^go\s+(\S+)`)

	for _, f := range []struct {
		file, pattern, fix string
	}{
		{"Dockerfile", `(?m)^(?:ARG GO_VERSION=|FROM golang:)([0-9][^@\s-]*)`, "set GO_VERSION in the Dockerfile to the go.mod version"},
		{".woodpecker/tests.yaml", `(?m)^\s*image:\s*golang:([^@\s]+)`, "move the go line and the CI image together"},
	} {
		for _, got := range pins(t, filepath.Join(root, f.file), f.pattern) {
			if minor(got) != minor(want) {
				t.Errorf("go.mod declares go %s but %s uses %s: %s", want, f.file, got, f.fix)
			}
		}
	}
}

func TestLintVersionPinsAgree(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	want := pin(t, filepath.Join(root, "Makefile"), `(?m)^LINT_VERSION\s*:?=\s*v?(\S+)`)
	const ci = ".woodpecker/tests.yaml"

	for _, got := range pins(t, filepath.Join(root, ci), `(?m)^\s*image:\s*golangci/golangci-lint:v?([^@\s]+)`) {
		if got != want {
			t.Errorf("Makefile pins golangci-lint %s but %s lints with %s: change LINT_VERSION and the CI image together", want, ci, got)
		}
	}
}

// pin returns the first capture of pattern in file, or fails when it is absent.
func pin(t *testing.T, file, pattern string) string {
	t.Helper()
	got := pins(t, file, pattern)
	if len(got) == 0 {
		t.Fatalf("%s: no line matches %s", file, pattern)
	}
	return got[0]
}

// pins returns every capture of pattern in file. A missing file yields none.
func pins(t *testing.T, file, pattern string) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(string(data), -1) {
		out = append(out, m[1])
	}
	return out
}

// minor returns the first two components of a version: "1.27.0" becomes "1.27".
func minor(version string) string {
	first, rest, found := strings.Cut(version, ".")
	if !found {
		return first
	}
	second, _, _ := strings.Cut(rest, ".")
	return first + "." + second
}

// repoRoot walks up from the test's working directory to the module root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the working directory")
		}
		dir = parent
	}
}
