// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemod

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
)

// Transform rewrites one structural pattern in a parsed Go file. Apply
// reports whether it changed the tree; a Transform that finds no match
// must report false and leave the tree untouched so Runner can skip the
// write and callers can rely on the changed bit for dry-run reporting.
type Transform interface {
	// Name identifies the transform in logs and errors.
	Name() string
	// Apply rewrites matching nodes in file in place.
	Apply(file *ast.File) (changed bool, err error)
}

// Runner applies an ordered list of Transforms to Go source files. The
// zero value is usable but rewrites nothing; use NewRunner to validate
// the transform list up front.
type Runner struct {
	Transforms []Transform
}

// NewRunner validates transforms (names must be unique and non-empty)
// and returns a Runner ready to rewrite files.
func NewRunner(transforms ...Transform) (*Runner, error) {
	seen := make(map[string]struct{}, len(transforms))
	for _, tr := range transforms {
		if tr == nil {
			return nil, fmt.Errorf("codemod: nil transform in runner list")
		}
		name := tr.Name()
		if name == "" {
			return nil, fmt.Errorf("codemod: transform with empty name")
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("codemod: duplicate transform name %q", name)
		}
		seen[name] = struct{}{}
	}
	return &Runner{Transforms: transforms}, nil
}

// RewriteFile parses path, applies every transform in order, and writes
// the file back formatted with go/format only when a transform reported
// a change and the formatted output differs from the input. It returns
// whether the file was rewritten. Parse and format failures are wrapped
// with the file path so a batch run can attribute them.
func (r *Runner) RewriteFile(path string) (bool, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path comes from the caller
	if err != nil {
		return false, fmt.Errorf("codemod: read %s: %w", path, err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, raw, parser.ParseComments)
	if err != nil {
		return false, fmt.Errorf("codemod: parse %s: %w", path, err)
	}
	changed := false
	for _, tr := range r.Transforms {
		got, err := tr.Apply(file)
		if err != nil {
			return false, fmt.Errorf("codemod: transform %q on %s: %w", tr.Name(), path, err)
		}
		changed = changed || got
	}
	if !changed {
		return false, nil
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return false, fmt.Errorf("codemod: format %s: %w", path, err)
	}
	if buf.Len() == len(raw) && buf.String() == string(raw) {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, fmt.Errorf("codemod: stat %s: %w", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), info.Mode().Perm()); err != nil {
		return false, fmt.Errorf("codemod: write %s: %w", path, err)
	}
	return true, nil
}
