// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reporoot

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// EnvVar names the environment variable that pins the repository root.
const EnvVar = "ESHU_REPO_ROOT"

// Root returns the absolute repository root. It checks ESHU_REPO_ROOT first,
// then walks up from the current working directory, then from this source
// file's directory, looking for the checkout marker (a go/go.mod file next
// to a specs directory, or a .git entry).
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
	if _, file, _, ok := runtime.Caller(0); ok {
		if root, found := walkUp(filepath.Dir(file)); found {
			return root, nil
		}
	}
	return "", fmt.Errorf("eshu checkout root not found; set %s", EnvVar)
}

// MustRoot is Root for tests and main functions that cannot proceed without
// a checkout. It panics on failure; prefer Root in library code.
func MustRoot() string {
	root, err := Root()
	if err != nil {
		panic(err.Error())
	}
	return root
}

// Join returns root joined with the given repository-relative elements.
func Join(elem ...string) (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{root}, elem...)...), nil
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
	if st, err := os.Stat(filepath.Join(dir, "go", "go.mod")); err == nil && !st.IsDir() {
		if st, err := os.Stat(filepath.Join(dir, "specs")); err == nil && st.IsDir() {
			return true
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if st, err := os.Stat(filepath.Join(dir, "go", "tools", "go.mod")); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}
