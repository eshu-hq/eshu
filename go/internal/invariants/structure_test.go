// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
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

const (
	projectorIntentImport = "github.com/eshu-hq/eshu/go/internal/projector/intent"

	// retiredMCPImportPrefix is the import path family retired to the
	// eshu-mcp satellite in #13258. No core Go file may import it again.
	retiredMCPImportPrefix = "github.com/eshu-hq/eshu/go/internal/mcp"

	// retiredLocalMCPImportPrefix is the temporary local stdio MCP package
	// retired once eshu-mcp gained --transport stdio --local-sqlite.
	retiredLocalMCPImportPrefix = "github.com/eshu-hq/eshu/go/internal/localmcp"

	// Wave 0 lane 0C (#13610) deleted the doc-only namespace stubs it
	// absorbed under go/internal/projector/, leaving go/internal/projector/cloud
	// as the only remaining namespace package there (10 remain across go/).
	minReducerSubdirs     = 28
	minNamespacePackages  = 10
	minProjectorSinglePkg = 11
)

const retiredQuerySurfaceModulePrefix = "github.com/eshu-hq/eshu/"

var retiredQuerySurfaceDirs = []string{
	"go/apilib",
	"go/coreserve",
	"go/internal/ask",
	"go/internal/askwiring",
	"go/internal/cli/support",
	"go/internal/core/admin",
	"go/internal/core/auth",
	"go/internal/githublogin",
	"go/internal/metrics",
	"go/internal/oidcbearer",
	"go/internal/oidclogin",
	"go/internal/proof",
	"go/internal/query",
	"go/internal/queryplan",
	"go/internal/replay/apirecording",
	"go/internal/replay/mcpreplay",
	"go/internal/samlauth",
	"go/internal/scopedtoken",
	"go/internal/serviceintelhttp",
}

var retiredQuerySurfaceImportPrefixes = retiredImportPrefixes(retiredQuerySurfaceDirs)

var retiredSupersededCLIDirs = []string{
	"go/internal/cli/answerqualityscorecard",
	"go/internal/cli/assistantguidance",
	"go/internal/cli/change",
	"go/internal/cli/compparity",
	"go/internal/cli/demo",
	"go/internal/cli/doctor",
	"go/internal/cli/entitymap",
	"go/internal/cli/evbundle",
	"go/internal/cli/evidpacket",
	"go/internal/cli/evidredact",
	"go/internal/cli/firstrun",
	"go/internal/cli/firstrunbench",
	"go/internal/cli/freshness",
	"go/internal/cli/hookpreflight",
	"go/internal/cli/hosted",
	"go/internal/cli/investigation",
	"go/internal/cli/mcpsetup",
	"go/internal/cli/opdigest",
	"go/internal/cli/playbooks",
	"go/internal/cli/report",
	"go/internal/cli/reposelector",
	"go/internal/cli/scan",
	"go/internal/cli/servicereport",
	"go/internal/cli/trace",
	"go/internal/cli/vulnscan",
}

var retiredSupersededCLIImportPrefixes = retiredImportPrefixes(retiredSupersededCLIDirs)

func retiredImportPrefixes(dirs []string) []string {
	out := make([]string, len(dirs))
	for i, rel := range dirs {
		out[i] = retiredQuerySurfaceModulePrefix + rel
	}
	return out
}

var (
	namespaceDocMarker = regexp.MustCompile(`(?i)\b(?:documentation(?:-only)?\s+namespace|namespace-only|path\s+namespace|projector\s+namespace|this\s+namespace\s+owns\s+no)\b`)

	// Wave 0 lane 0C (#13610) collapsed the deep stub chains under
	// go/internal/projector into shallow domain packages; the merged
	// code, iam, incident, and observability packages each export one
	// Build function per absorbed family and are multi-builder leaves.
	projectorMultiBuilderLeaves = map[string]bool{
		"go/internal/projector/cloud/aws/ec2": true,
		"go/internal/projector/cloud/aws/iam": true,
		"go/internal/projector/cloud/aws/s3":  true,
		"go/internal/projector/cloud/azure":   true,
		"go/internal/projector/cloud/gcp":     true,
		"go/internal/projector/code":          true,
		"go/internal/projector/incident":      true,
		"go/internal/projector/kubernetes":    true,
		"go/internal/projector/observability": true,
		"go/internal/projector/security":      true,
	}
)

// packageExports returns the non-test exported function names and any exported
// type findings for dir.
func packageExports(root, dir string) (functions []string, found []string, err error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, nil, err
	}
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
	return functions, found, nil
}

// exportSurface reports a projector leaf that exports anything other than one
// Build function and no types.
func exportSurface(root, dir string) ([]string, error) {
	functions, found, err := packageExports(root, dir)
	if err != nil {
		return nil, err
	}
	switch {
	case len(functions) != 1:
		found = append(found, fmt.Sprintf("%s exports %d functions %v, want one builder", dir, len(functions), functions))
	case !strings.HasPrefix(functions[0], "Build"):
		found = append(found, fmt.Sprintf("%s exports %s, not a Build function", dir, functions[0]))
	}
	return found, nil
}

// exportMultiBuilderSurface reports a multi-builder projector leaf that exports
// types, fewer than two functions, or any non-Build function.
func exportMultiBuilderSurface(root, dir string) ([]string, error) {
	functions, found, err := packageExports(root, dir)
	if err != nil {
		return nil, err
	}
	if len(functions) < 2 {
		found = append(found, fmt.Sprintf("%s exports %d functions %v, want at least 2 Build functions", dir, len(functions), functions))
		return found, nil
	}
	for _, fn := range functions {
		if !strings.HasPrefix(fn, "Build") {
			found = append(found, fmt.Sprintf("%s exports %s, not a Build function", dir, fn))
		}
	}
	return found, nil
}

func runStructureCheck(t *testing.T, dirs []string, minCount int, label string, check func(root, dir string) ([]string, error)) {
	t.Helper()
	if len(dirs) < minCount {
		t.Fatalf("discovered %d %s, want at least %d", len(dirs), label, minCount)
	}
	for _, dir := range dirs {
		found, err := check(repoRoot, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range found {
			t.Error(finding)
		}
	}
}

func reducerSubdirs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repoRoot, "go", "internal", "reducer"))
	if err != nil {
		t.Fatalf("read go/internal/reducer: %v", err)
	}
	var dirs []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == "testdata" || name[0] == '.' || name[0] == '_' {
			continue
		}
		dirs = append(dirs, "go/internal/reducer/"+name)
	}
	slices.Sort(dirs)
	return dirs
}

func discoverProdImportPackages(t *testing.T, prefix, wantedImport string, exclude map[string]bool) []string {
	t.Helper()
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, file := range files {
		if !strings.HasPrefix(file.repoRel, prefix) || strings.HasSuffix(file.repoRel, "_test.go") {
			continue
		}
		dir := path.Dir(file.repoRel)
		if exclude[dir] || seen[dir] {
			continue
		}
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: unquote import %s: %v", file.repoRel, spec.Path.Value, err)
			}
			if value == wantedImport {
				seen[dir] = true
				break
			}
		}
	}
	var dirs []string
	for dir := range seen {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

func discoverNamespacePackages(t *testing.T) []string {
	t.Helper()
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, file := range files {
		if path.Base(file.repoRel) != "doc.go" {
			continue
		}
		src, err := os.ReadFile(file.disk)
		if err != nil {
			t.Fatalf("read %s: %v", file.repoRel, err)
		}
		if namespaceDocMarker.Match(src) {
			seen[path.Dir(file.repoRel)] = true
		}
	}
	var dirs []string
	for dir := range seen {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

func TestNoDirgateSuppression(t *testing.T) {
	t.Parallel()
	runStructureCheck(t, reducerSubdirs(t), minReducerSubdirs, "reducer subpackages", dirgateSuppressions)
}

// TestInternalMCPRetired pins the #13258 satellite extraction and the
// subsequent retirement of go/internal/localmcp: neither in-tree MCP transport
// exists and no core Go file imports either package. Tool names and schemas
// come from internal/runtime/apicontract/toolcatalog; the eshu-mcp satellite owns
// registration, routing, and transport (including --transport stdio
// --local-sqlite).
func TestInternalMCPRetired(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "internal", "mcp")); !os.IsNotExist(err) {
		t.Fatalf("go/internal/mcp still exists (stat err=%v); the MCP transport retired to the eshu-mcp satellite in #13258", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "internal", "localmcp")); !os.IsNotExist(err) {
		t.Fatalf("go/internal/localmcp still exists (stat err=%v); local SQLite stdio MCP serving retired to eshu-mcp (--transport stdio --local-sqlite)", err)
	}
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", file.repoRel, err)
			}
			if value == retiredMCPImportPrefix || strings.HasPrefix(value, retiredMCPImportPrefix+"/") {
				t.Errorf("%s imports retired %s; use internal/runtime/apicontract/toolcatalog or the satellite surface", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
			}
			if value == retiredLocalMCPImportPrefix || strings.HasPrefix(value, retiredLocalMCPImportPrefix+"/") {
				t.Errorf("%s imports retired %s; delegate to eshu-mcp", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
			}
		}
	}
}

// TestQuerySurfaceRetired pins the #13261 retirement: every query/API tree
// listed in retiredQuerySurfaceDirs is deleted and no Go file under go/ imports
// any prefix in retiredQuerySurfaceImportPrefixes.
func TestQuerySurfaceRetired(t *testing.T) {
	t.Parallel()
	for _, rel := range retiredQuerySurfaceDirs {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s still exists (stat err=%v); retired to eshu-api in #13261", rel, err)
		}
	}
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", file.repoRel, err)
			}
			for _, prefix := range retiredQuerySurfaceImportPrefixes {
				if value == prefix || strings.HasPrefix(value, prefix+"/") {
					t.Errorf("%s imports retired %s (#13261)", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
				}
			}
		}
	}
}

// TestSupersededCLIRetired pins the #9671 Wave 2A retirement: every
// user-facing CLI support package listed in retiredSupersededCLIDirs moved to
// eshu-hq/eshu-cli and is deleted from core, and no Go file under go/ imports
// any prefix in retiredSupersededCLIImportPrefixes.
func TestSupersededCLIRetired(t *testing.T) {
	t.Parallel()
	for _, rel := range retiredSupersededCLIDirs {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s still exists (stat err=%v); retired to eshu-cli in #9671", rel, err)
		}
	}
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", file.repoRel, err)
			}
			for _, prefix := range retiredSupersededCLIImportPrefixes {
				if value == prefix || strings.HasPrefix(value, prefix+"/") {
					t.Errorf("%s imports retired %s (#9671)", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
				}
			}
		}
	}
}

// TestEshuLocalAPIRetired pins the #13260 retirement: go/cmd/eshu-local-api
// is deleted and no Go file imports it. The Wave 2 pure-Go excision retired
// go/cmd/core-api the same way: its CommitClaimFacts listener moved to
// go/cmd/ingester and its auth/session lifecycle moved to the eshu-api
// satellite, so the directory must stay deleted too.
func TestEshuLocalAPIRetired(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "cmd", "eshu-local-api")); !os.IsNotExist(err) {
		t.Fatalf("go/cmd/eshu-local-api still exists (stat err=%v); retired in #13260", err)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "cmd", "core-api")); !os.IsNotExist(err) {
		t.Fatalf("go/cmd/core-api still exists (stat err=%v); retired by the Wave 2 pure-Go excision", err)
	}
	const retiredLocalAPIPrefix = "github.com/eshu-hq/eshu/go/cmd/eshu-local-api"
	files, err := walkGoFiles(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		parsed, err := parser.ParseFile(fset, file.disk, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file.repoRel, err)
		}
		for _, spec := range parsed.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", file.repoRel, err)
			}
			if value == retiredLocalAPIPrefix || strings.HasPrefix(value, retiredLocalAPIPrefix+"/") {
				t.Errorf("%s imports retired %s", file.repoRel+":"+strconv.Itoa(fset.Position(spec.Pos()).Line), value)
			}
		}
	}
}

func TestNamespacePackagesAreDocumentationOnly(t *testing.T) {
	t.Parallel()
	runStructureCheck(t, discoverNamespacePackages(t), minNamespacePackages, "documentation-only namespace packages", documentationOnly)
}

func TestProjectorLeavesExportOneBuilder(t *testing.T) {
	t.Parallel()
	dirs := discoverProdImportPackages(t, "go/internal/projector/", projectorIntentImport, map[string]bool{
		"go/internal/projector/runtime": true,
	})
	var single, multi []string
	for _, dir := range dirs {
		if projectorMultiBuilderLeaves[dir] {
			multi = append(multi, dir)
			continue
		}
		single = append(single, dir)
	}
	for expected := range projectorMultiBuilderLeaves {
		if !slices.Contains(multi, expected) {
			t.Fatalf("multi-builder projector leaf %s was not discovered under go/internal/projector/", expected)
		}
	}
	runStructureCheck(t, single, minProjectorSinglePkg, "single-builder projector leaves", exportSurface)
	runStructureCheck(t, multi, len(projectorMultiBuilderLeaves), "multi-builder projector leaves", exportMultiBuilderSurface)
}
