// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/ast"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var dirgateMarker = regexp.MustCompile(`^//nolint:[\w,-]*\bdirgate\b`)

// dirgateSuppressions reports //nolint markers that name dirgate anywhere under
// dir.
func dirgateSuppressions(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, true)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, file := range files {
		for _, group := range file.ast.Comments {
			for _, comment := range group.List {
				if dirgateMarker.MatchString(comment.Text) {
					found = append(found, file.at(comment)+" suppresses dirgate")
				}
			}
		}
	}
	return found, nil
}

// impure lists what a selection package may not import: an HTTP client, a
// query or storage layer, the clock, and the environment.
var impure = []string{
	"net", "net/http", "os", "os/exec", "time", "database/sql",
	"/go/internal/query", "/go/internal/storage", "/go/internal/graph",
}

// selectionPurity reports impure imports in the production files of dir.
func selectionPurity(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, spec := range file.ast.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file.name, err)
			}
			if slices.ContainsFunc(impure, func(banned string) bool {
				if strings.HasPrefix(banned, "/") {
					return strings.HasSuffix(value, banned) || strings.Contains(value, banned+"/")
				}
				return value == banned
			}) {
				found = append(found, fmt.Sprintf("%s imports %s", file.at(spec), value))
			}
		}
	}
	return found, nil
}

// documentationOnly reports anything in dir beyond a doc.go that holds only
// its package clause and comments.
func documentationOnly(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, err
	}
	var found []string
	hasDoc := false
	for _, file := range files {
		if path.Base(file.name) != "doc.go" {
			found = append(found, file.name+": only doc.go may be here")
			continue
		}
		hasDoc = true
		for _, decl := range file.ast.Decls {
			found = append(found, file.at(decl)+" declares something in a documentation-only package")
		}
	}
	if !hasDoc {
		found = append(found, dir+": no doc.go")
	}
	return found, nil
}

// noInit reports func init in the production files of dir.
func noInit(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, decl := range file.ast.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				found = append(found, file.at(fn)+" declares func init")
			}
		}
	}
	return found, nil
}

// exportSurface reports a projector leaf that exports anything other than one
// Build function and no types.
func exportSurface(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, err
	}
	var found, functions []string
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, decl := range file.ast.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Name.IsExported() {
					functions = append(functions, decl.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if typ, ok := spec.(*ast.TypeSpec); ok && typ.Name.IsExported() {
						found = append(found, fmt.Sprintf("%s exports type %s", file.at(typ), typ.Name.Name))
					}
				}
			}
		}
	}
	switch {
	case len(functions) != 1:
		found = append(found, fmt.Sprintf("%s exports %d functions %v, want one builder", dir, len(functions), functions))
	case !strings.HasPrefix(functions[0], "Build"):
		found = append(found, fmt.Sprintf("%s exports %s, not a Build function", dir, functions[0]))
	}
	return found, nil
}

func TestNoDirgateSuppression(t *testing.T) {
	t.Parallel()
	checkEach(t, dirgateSuppressions, "52b8b3dbdf")
}

func TestMCPRouteSelectionIsPure(t *testing.T) {
	t.Parallel()
	checkEach(t, selectionPurity, "b86fd5fb72")
}

func TestNamespacePackagesAreDocumentationOnly(t *testing.T) {
	t.Parallel()
	checkEach(t, documentationOnly, "665abc727a")
}

func TestMCPFamiliesDoNotRegisterInInit(t *testing.T) {
	t.Parallel()
	checkEach(t, noInit, "89174c0130")
}

func TestProjectorLeavesExportOneBuilder(t *testing.T) {
	t.Parallel()
	checkEach(t, exportSurface, "8674cffccd")
}
