// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
)

var nonStoreContentPolicyPattern = regexp.MustCompile("(?i)" + contentpolicy.DefaultContentStorePathPattern)

// admittedExactDotfiles mirrors the dot-prefixed exact filenames admitted under
// the store content-store policy in parser.DefaultRegistry() (excluding
// .gitignore, which managed copy applies directly and must not copy).
var admittedExactDotfiles = map[string]struct{}{
	".nvmrc":              {},
	".node-version":       {},
	".tool-versions":      {},
	".python-version":     {},
	".php-version":        {},
	".perl-version":       {},
	".ruby-version":       {},
	".java-version":       {},
	".go-version":         {},
	".sdkmanrc":           {},
	".swift-version":      {},
	".terraform-version":  {},
	".terragrunt-version": {},
	".editorconfig":       {},
	".gitattributes":      {},
	".dockerignore":       {},
	".eslintrc":           {},
	".prettierrc":         {},
	".babelrc":            {},
	".npmignore":          {},
	".flake8":             {},
}

// admittedDotfileExtensions mirrors the parser extensions that can match
// dot-prefixed config filenames (e.g. .gitlab-ci.yml, .eslintrc.json,
// .golangci.yml) under the store content-store policy.
var admittedDotfileExtensions = map[string]struct{}{
	".c": {}, ".cs": {}, ".csx": {}, ".cc": {}, ".cpp": {}, ".cxx": {}, ".h": {}, ".hh": {}, ".hpp": {}, ".hxx": {},
	".dart": {}, ".ex": {}, ".exs": {}, ".go": {}, ".groovy": {}, ".hs": {}, ".hcl": {}, ".tf": {},
	".cjs": {}, ".js": {}, ".jsx": {}, ".mjs": {}, ".json": {}, ".jsonc": {}, ".csproj": {},
	".pl": {}, ".pm": {}, ".php": {}, ".ipynb": {}, ".py": {}, ".pyi": {}, ".pyw": {},
	".cnf": {}, ".cfg": {}, ".conf": {}, ".j2": {}, ".jinja": {}, ".jinja2": {}, ".tpl": {}, ".tftpl": {},
	".rb": {}, ".rs": {}, ".sql": {}, ".swift": {}, ".tsx": {}, ".cts": {}, ".mts": {}, ".ts": {},
	".yaml": {}, ".yml": {}, ".toml": {}, ".xml": {}, ".ini": {}, ".md": {}, ".txt": {}, ".sh": {},
}

// CleanManagedWorkspace removes stale repository copies from reposDir while
// retaining internal .eshu-* control files and .eshuignore.
func CleanManagedWorkspace(reposDir string) error {
	entries, err := os.ReadDir(reposDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read managed workspace %q: %w", reposDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".eshu-") || name == ".eshuignore" {
			continue
		}
		target := filepath.Join(reposDir, name)
		if entry.IsDir() {
			if err := os.RemoveAll(target); err != nil {
				return fmt.Errorf("remove managed directory %q: %w", target, err)
			}
			continue
		}
		if err := os.Remove(target); err != nil {
			return fmt.Errorf("remove managed file %q: %w", target, err)
		}
	}
	return nil
}

// PreserveHiddenPath reports whether managed-workspace copy preserves the
// dot-prefixed entry at rel without importing internal/parser.
func PreserveHiddenPath(rel string) bool {
	normalized := path.Clean(filepath.ToSlash(rel))
	if normalized == "." {
		return false
	}

	lowered := strings.ToLower(normalized)
	base := path.Base(lowered)
	if base == ".htaccess" || base == ".fvmrc" {
		return true
	}
	if base == ".mvn" || base == ".gitmodules" {
		return true
	}
	if lowered == ".github" ||
		lowered == ".github/workflows" ||
		strings.HasPrefix(lowered, ".github/workflows/") {
		return true
	}
	if !strings.HasPrefix(base, ".") || base == ".gitignore" {
		return false
	}
	if nonStoreContentPolicyPattern.MatchString(lowered) {
		return false
	}
	if _, ok := admittedExactDotfiles[base]; ok {
		return true
	}
	ext := path.Ext(base)
	if ext != "" && ext != base {
		_, ok := admittedDotfileExtensions[ext]
		return ok
	}
	return false
}
