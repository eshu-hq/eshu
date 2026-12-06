// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// pipelineSleepBannedDirs are the runtime pipeline packages where raw
// time.Sleep calls in production code are forbidden (#12037 AC-4).
var pipelineSleepBannedDirs = []string{
	"go/internal/queue",
	"go/internal/reducer",
	"go/internal/projector",
}

// allowedCompatFiles is the shrink-only allowlist of pre-existing compat_*.go
// files under go/ (golang-engineering/SKILL.md). Adding a new compat_*.go fails
// the test; deleting a listed file fails until its entry is removed here.
var allowedCompatFiles = map[string]bool{
	"go/internal/collector/gcpcloud/compat_extractor.go":             true,
	"go/internal/parser/golang/compat_prescan.go":                    true,
	"go/internal/parser/javascript/compat_test.go":                   true,
	"go/internal/query/compat_evidence.go":                           true,
	"go/internal/query/compat_supply_chain.go":                       true,
	"go/internal/reducer/compat_alias_retirement_bucket3_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_bucket4_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_bucket5_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_bucket6_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_bucket7_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_bucket8_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_cloud_test.go":      true,
	"go/internal/reducer/compat_alias_retirement_decode_test.go":     true,
	"go/internal/reducer/compat_alias_retirement_factloader_test.go": true,
	"go/internal/reducer/compat_alias_retirement_gpphase_test.go":    true,
	"go/internal/reducer/compat_alias_retirement_phase_test.go":      true,
	"go/internal/reducer/compat_alias_retirement_secretsiam_test.go": true,
	"go/internal/reducer/compat_alias_retirement_tail1_test.go":      true,
	"go/internal/reducer/compat_alias_retirement_tail2_test.go":      true,
	"go/internal/reducer/compat_alias_retirement_valueflow_test.go":  true,
	"go/internal/storage/postgres/compat_tfstate.go":                 true,
	"go/internal/telemetry/compat_contract.go":                       true,
	"go/internal/telemetry/compat_observability.go":                  true,
	"go/internal/telemetry/compat_thirdparty.go":                     true,
}

// stdlibShadowBannedNames lists Go standard-library package names that new
// packages under go/ must not shadow (golang-engineering/SKILL.md).
var stdlibShadowBannedNames = map[string]bool{
	"archive": true, "bufio": true, "bytes": true, "cmp": true, "compress": true,
	"container": true, "context": true, "crypto": true, "database": true, "debug": true,
	"embed": true, "encoding": true, "errors": true, "expvar": true, "flag": true,
	"fmt": true, "go": true, "hash": true, "html": true, "http": true,
	"image": true, "index": true, "io": true, "iter": true, "json": true,
	"log": true, "maps": true, "math": true, "mime": true, "net": true,
	"os": true, "path": true, "plugin": true, "reflect": true, "regexp": true,
	"runtime": true, "slices": true, "sort": true, "sql": true, "strconv": true,
	"strings": true, "structs": true, "sync": true, "syscall": true, "testing": true,
	"text": true, "time": true, "unicode": true, "unique": true, "unsafe": true,
	"url": true,
}

// allowedStdlibShadowPackages is the shrink-only allowlist of pre-existing
// package directories whose package name shadows a Go stdlib package.
var allowedStdlibShadowPackages = map[string]bool{
	"go/internal/collector/preflight/archive":         true,
	"go/internal/collector/repo/git/workflow/image":   true,
	"go/internal/mcp/container":                       true,
	"go/internal/parser/json":                         true,
	"go/internal/parser/sql":                          true,
	"go/internal/projector/cloud/aws/image":           true,
	"go/internal/projector/cloud/aws/runtime":         true,
	"go/internal/projector/cloud/runtime":             true,
	"go/internal/projector/container":                 true,
	"go/internal/projector/container/image":           true,
	"go/internal/projector/runtime":                   true,
	"go/internal/query/incident/sql":                  true,
	"go/internal/runtime":                             true,
	"go/internal/storage/cypher/cloud/aws/image":      true,
	"go/internal/storage/postgres/supply/chain/index": true,
	"go/pkg/log": true,
}

// rawTimeSleepProblems reports raw time.Sleep calls in production Go files
// under each directory in dirs (recursively, excluding testdata/).
func rawTimeSleepProblems(root string, dirs []string) ([]string, error) {
	var found []string
	for _, dir := range dirs {
		files, err := goFiles(root, dir, true)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			if file.isTest() {
				continue
			}
			var timeIdents []string
			dotImport := false
			for _, spec := range file.ast.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil || imp != "time" {
					continue
				}
				switch {
				case spec.Name == nil:
					timeIdents = append(timeIdents, "time")
				case spec.Name.Name == "_":
				case spec.Name.Name == ".":
					dotImport = true
				default:
					timeIdents = append(timeIdents, spec.Name.Name)
				}
			}
			if len(timeIdents) == 0 && !dotImport {
				continue
			}
			ast.Inspect(file.ast, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fn := call.Fun.(type) {
				case *ast.SelectorExpr:
					if ident, ok := fn.X.(*ast.Ident); ok && fn.Sel.Name == "Sleep" && slices.Contains(timeIdents, ident.Name) {
						found = append(found, file.at(call)+" calls time.Sleep in pipeline production code")
					}
				case *ast.Ident:
					if dotImport && fn.Name == "Sleep" {
						found = append(found, file.at(call)+" calls time.Sleep in pipeline production code")
					}
				}
				return true
			})
		}
	}
	slices.Sort(found)
	return found, nil
}

// testContextInsideCleanupProblems reports <t>.Context() calls inside
// <t>.Cleanup(func() { ... }) across all *_test.go files under <root>/go.
func testContextInsideCleanupProblems(root string) ([]string, error) {
	goFiles, err := walkGoFiles(root)
	if err != nil {
		return nil, err
	}
	var found []string
	cleanupNeedle := []byte(".Cleanup(")
	contextNeedle := []byte(".Context()")
	for _, f := range goFiles {
		if !strings.HasSuffix(f.repoRel, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f.disk)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.repoRel, err)
		}
		if !bytes.Contains(raw, cleanupNeedle) || !bytes.Contains(raw, contextNeedle) {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, f.disk, raw, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.repoRel, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Cleanup" {
				return true
			}
			recv, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			fnLit, ok := call.Args[0].(*ast.FuncLit)
			if !ok || fnLit.Body == nil {
				return true
			}
			ast.Inspect(fnLit.Body, func(inner ast.Node) bool {
				innerCall, ok := inner.(*ast.CallExpr)
				if !ok || len(innerCall.Args) != 0 {
					return true
				}
				innerSel, ok := innerCall.Fun.(*ast.SelectorExpr)
				if !ok || innerSel.Sel.Name != "Context" {
					return true
				}
				innerRecv, ok := innerSel.X.(*ast.Ident)
				if !ok || innerRecv.Name != recv.Name {
					return true
				}
				pos := fset.Position(innerCall.Pos())
				found = append(found, fmt.Sprintf("%s:%d calls %s.Context() inside %s.Cleanup (t.Context is already canceled during cleanup)",
					f.repoRel, pos.Line, innerRecv.Name, recv.Name))
				return true
			})
			return true
		})
	}
	slices.Sort(found)
	return found, nil
}

// compatFilesProblems enforces that no compat_*.go file exists under <root>/go
// outside allowed, and that allowed shrinks when entries are removed.
func compatFilesProblems(root string, allowed map[string]bool) ([]string, error) {
	goPaths, err := walkGoPaths(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var found []string
	for _, repoRel := range goPaths {
		if !strings.HasPrefix(path.Base(repoRel), "compat_") {
			continue
		}
		seen[repoRel] = true
		if !allowed[repoRel] {
			found = append(found, fmt.Sprintf("%s: new compat_*.go file is forbidden; move callers directly to the leaf package", repoRel))
		}
	}
	for listed := range allowed {
		if !seen[listed] {
			found = append(found, fmt.Sprintf("%s: allowlisted compat_*.go file no longer exists; remove it from allowedCompatFiles", listed))
		}
	}
	slices.Sort(found)
	return found, nil
}

// stdlibShadowPackageProblems enforces that no non-test package directory under
// <root>/go declares a package name in stdlibShadowBannedNames outside allowed.
func stdlibShadowPackageProblems(root string, allowed map[string]bool) ([]string, error) {
	goPaths, err := walkGoPaths(root)
	if err != nil {
		return nil, err
	}
	dirPkg := map[string]string{}
	for _, repoRel := range goPaths {
		if strings.HasSuffix(repoRel, "_test.go") {
			continue
		}
		dir := path.Dir(repoRel)
		if _, ok := dirPkg[dir]; ok {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(repoRel)), nil, parser.PackageClauseOnly)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", repoRel, err)
		}
		dirPkg[dir] = parsed.Name.Name
	}
	seenShadow := map[string]bool{}
	var found []string
	for dir, pkgName := range dirPkg {
		if !stdlibShadowBannedNames[pkgName] {
			continue
		}
		seenShadow[dir] = true
		if !allowed[dir] {
			found = append(found, fmt.Sprintf("%s declares package %q, shadowing Go stdlib package %q", dir, pkgName, pkgName))
		}
	}
	for listed := range allowed {
		if !seenShadow[listed] {
			found = append(found, fmt.Sprintf("%s: allowlisted stdlib-shadowing package is gone or renamed; remove it from allowedStdlibShadowPackages", listed))
		}
	}
	slices.Sort(found)
	return found, nil
}

func TestNoRawTimeSleepInPipelineProd(t *testing.T) {
	t.Parallel()
	found, err := rawTimeSleepProblems(repoRoot, pipelineSleepBannedDirs)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}

func TestNoTestContextInsideCleanup(t *testing.T) {
	t.Parallel()
	found, err := testContextInsideCleanupProblems(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}

func TestNoNewCompatFiles(t *testing.T) {
	t.Parallel()
	found, err := compatFilesProblems(repoRoot, allowedCompatFiles)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}

func TestNoStdlibShadowingPackages(t *testing.T) {
	t.Parallel()
	found, err := stdlibShadowPackageProblems(repoRoot, allowedStdlibShadowPackages)
	if err != nil {
		t.Fatal(err)
	}
	report(t, found)
}
