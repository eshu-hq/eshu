// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sourceFile is one parsed Go file of a checked package.
type sourceFile struct {
	name string // repository-relative path
	fset *token.FileSet
	ast  *ast.File
}

func (f sourceFile) at(node ast.Node) string {
	return fmt.Sprintf("%s:%d", f.name, f.fset.Position(node.Pos()).Line)
}

func (f sourceFile) isTest() bool { return strings.HasSuffix(f.name, "_test.go") }

// goFiles parses the Go files of dir, and of its subdirectories when
// recursive is set.
func goFiles(root, dir string, recursive bool) ([]sourceFile, error) {
	var files []sourceFile
	base := filepath.Join(root, dir)
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != base && (!recursive || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		set := token.NewFileSet()
		parsed, err := parser.ParseFile(set, p, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}
		files = append(files, sourceFile{name: filepath.ToSlash(rel), fset: set, ast: parsed})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	return files, nil
}

// memberDirs returns the package directories the ledger lists for the rules.
// A rule with no members, or a member that is gone, fails the test, so a check
// cannot pass by looking at nothing.
func memberDirs(t *testing.T, members map[string][]string, rules ...string) []string {
	t.Helper()
	var dirs []string
	for _, rule := range rules {
		if len(members[rule]) == 0 {
			t.Fatalf("ledger lists no packages for rule %s", rule)
		}
		dirs = append(dirs, members[rule]...)
	}
	slices.Sort(dirs)
	dirs = slices.Compact(dirs)
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(repoRoot, path.Clean(dir))); err != nil {
			t.Fatalf("ledger lists a missing package: %v", err)
		}
	}
	return dirs
}

// checkEach runs one directory check over every member of the rules.
func checkEach(t *testing.T, check func(root, dir string) ([]string, error), rules ...string) {
	t.Helper()
	_, parsed := loadLedger(t)
	members := parsed.members
	for _, dir := range memberDirs(t, members, rules...) {
		found, err := check(repoRoot, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range found {
			t.Error(finding)
		}
	}
}
