// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reporoot

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// EnvVar names the environment variable that pins the repository root.
const EnvVar = "ESHU_REPO_ROOT"

// Root returns the absolute repository root. It checks ESHU_REPO_ROOT first,
// then walks up from the current working directory looking for the checkout
// marker (go/go.mod and go/tools/go.mod next to a specs directory or a .git
// entry). It never uses runtime.Caller.
func Root() (string, error) {
	if v := os.Getenv(EnvVar); v != "" {
		abs, err := filepath.Abs(v)
		if err != nil {
			return "", fmt.Errorf("resolve %s=%q: %w", EnvVar, v, err)
		}
		if !isRoot(abs) {
			return "", fmt.Errorf("%s=%q is not an eshu checkout root", EnvVar, abs)
		}
		return abs, nil
	}
	if wd, err := os.Getwd(); err == nil {
		if root, ok := walkUp(wd); ok {
			return root, nil
		}
	}
	return "", fmt.Errorf("eshu checkout root not found; set %s", EnvVar)
}

// MustRoot returns Root or fails the test immediately.
func MustRoot(t testing.TB) string {
	t.Helper()
	root, err := Root()
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	return root
}

// Join returns the repository root joined with the given path elements,
// failing the test if the repository root cannot be resolved.
func Join(t testing.TB, elem ...string) string {
	t.Helper()
	root := MustRoot(t)
	parts := make([]string, 0, len(elem)+1)
	parts = append(parts, root)
	parts = append(parts, elem...)
	return filepath.Join(parts...)
}

func walkUp(start string) (string, bool) {
	dir := start
	for {
		if isRoot(dir) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func isRoot(dir string) bool {
	for _, rel := range []string{filepath.Join("go", "go.mod"), filepath.Join("go", "tools", "go.mod")} {
		// #nosec G703 -- walking ancestor directories from os.Getwd to locate the local checkout root
		st, err := os.Stat(filepath.Join(dir, rel))
		if err != nil || st.IsDir() {
			return false
		}
	}
	// #nosec G703 -- walking ancestor directories from os.Getwd to locate the local checkout root
	st, err := os.Stat(filepath.Join(dir, "specs"))
	if err == nil && st.IsDir() {
		return true
	}
	// #nosec G703 -- walking ancestor directories from os.Getwd to locate the local checkout root
	_, err = os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}
