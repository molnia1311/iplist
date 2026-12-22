package main

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A lint finding is fixed, not silenced. There is no //nolint in this module;
// when a rule is wrong, change the rule, in the open, in .golangci.yml.
func TestNoLintSuppression(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || filepath.Base(path) == "rules_test.go" {
			return err
		}
		return checkNoNolint(t, path)
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
}

func checkNoNolint(t *testing.T, path string) error {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		if strings.Contains(scanner.Text(), "nolint") {
			rel, _ := filepath.Rel(repoRoot(t), path)
			t.Errorf("%s:%d silences a linter with //nolint: fix the finding, or change the rule in .golangci.yml", rel, line)
		}
	}
	return scanner.Err()
}
