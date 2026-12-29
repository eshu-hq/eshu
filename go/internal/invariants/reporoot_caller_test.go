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
	"strconv"
	"strings"
	"testing"
)

var repoRootMarkers = map[string]bool{
	"go.mod":          true,
	"specs":           true,
	".git":            true,
	"testdata":        true,
	"REPOSITORIES.md": true,
	"deploy":          true,
	"scripts":         true,
}

// TestNoRepoRootRuntimeCallerEscapes forbids using runtime.Caller to locate
// the repository root (either by escaping above go/ with ".." chains or by
// walking up with filepath.Dir looking for repository-root markers). Tests in
// go/ must use go/internal/testutil/reporoot; tools in go/tools/ must use
// go/tools/internal/reporoot. Package-local scans that stay within go/ are
// allowed.
func TestNoRepoRootRuntimeCallerEscapes(t *testing.T) {
	t.Parallel()
	violations, err := repoRootCallerViolations(repoRoot)
	if err != nil {
		t.Fatalf("repoRootCallerViolations: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("found %d runtime.Caller repo-root escape(s) (use internal/testutil/reporoot or go/tools/internal/reporoot instead):\n%s",
			len(violations), strings.Join(violations, "\n"))
	}
}

// TestRepoRootCallerViolationsSeeded proves the AST guard catches both
// depth-escape chains (e.g. 4x ".." from depth 3) and runtime.Caller walk-up
// loops seeking repo-root markers, while allowing within-go/ scans and
// comments that mention runtime.Caller.
func TestRepoRootCallerViolationsSeeded(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod": "module example.invalid/go\n",
		// Depth 3 under go/: internal/a/b -> 4x ".." escapes above go/.
		"go/internal/a/b/escape_test.go": `package b

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestEscape(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed")
	}
	_ = filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "specs")
}
`,
		// Caller + walk-up loop seeking repo-root markers.
		"go/internal/a/b/walkup_test.go": `package b

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWalkUp(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "specs")); err == nil {
			_ = dir
			return
		}
		if filepath.Dir(dir) == dir {
			return
		}
	}
}
`,
		// Caller passed to same-file walk-up helper (like old tools/internal/reporoot).
		"go/tools/internal/helper/helper.go": `package helper

import (
	"os"
	"path/filepath"
	"runtime"
)

func Root() string {
	if _, file, _, ok := runtime.Caller(0); ok {
		return walkUp(filepath.Dir(file))
	}
	return ""
}

func walkUp(dir string) string {
	for {
		if isRoot(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func isRoot(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "go", "go.mod"))
	return err == nil
}
`,
		// Depth 3 under go/: 3x ".." reaches go/ (still within go/) -> allowed.
		"go/internal/a/b/local_scan_test.go": `package b

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestWithinGoScan(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed")
	}
	_ = filepath.Join(filepath.Dir(file), "..", "..", "..", "internal", "other")
}
`,
		// Comment mentioning runtime.Caller only -> allowed.
		"go/internal/a/b/comment_only_test.go": `package b

import "testing"

// Do not use runtime.Caller(0) with filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
// or walk up with filepath.Dir looking for go.mod / specs.
func TestCommentOnly(t *testing.T) {}
`,
	})

	got, err := repoRootCallerViolations(root)
	if err != nil {
		t.Fatalf("repoRootCallerViolations: %v", err)
	}
	wantSubstrings := []string{
		"go/internal/a/b/escape_test.go:14",
		"go/internal/a/b/walkup_test.go:12",
		"go/tools/internal/helper/helper.go:11",
	}
	if len(got) != len(wantSubstrings) {
		t.Fatalf("got %d violations:\n%s\nwant %d matching:\n%s",
			len(got), strings.Join(got, "\n"), len(wantSubstrings), strings.Join(wantSubstrings, "\n"))
	}
	for i, want := range wantSubstrings {
		if !strings.Contains(got[i], want) {
			t.Errorf("violation[%d] = %q, want substring %q", i, got[i], want)
		}
	}
}

func repoRootCallerViolations(root string) ([]string, error) {
	var files []string
	goDir := filepath.Join(root, "go")
	err := filepath.WalkDir(goDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != goDir && (name == "testdata" || name == "vendor" || name == "node_modules" || name[0] == '.' || name[0] == '_') {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || name[0] == '.' || name[0] == '_' {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk go/: %w", err)
	}

	var violations []string
	for _, rel := range files {
		fileViolations, err := checkRepoRootCallerFile(root, rel)
		if err != nil {
			return nil, err
		}
		violations = append(violations, fileViolations...)
	}
	slices.Sort(violations)
	return violations, nil
}

func goDirDepth(rel string) int {
	dir := path.Dir(rel)
	if dir == "go" {
		return 0
	}
	sub := strings.TrimPrefix(dir, "go/")
	return strings.Count(sub, "/") + 1
}

type callerFileAnalyzer struct {
	rel          string
	fset         *token.FileSet
	file         *ast.File
	fileDirDepth int
	runtimePkg   string
	filepathPkg  string
	funcs        map[string]*ast.FuncDecl
	returnDepth  map[string]int
	walkUpFuncs  map[string]bool
	seenLines    map[string]bool
	violations   []string
}

func checkRepoRootCallerFile(root, rel string) ([]string, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", rel, err)
	}

	runtimePkg, filepathPkg := "", ""
	for _, spec := range parsed.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: import %s: %w", rel, spec.Path.Value, err)
		}
		localName := path.Base(imp)
		if spec.Name != nil {
			localName = spec.Name.Name
		}
		if localName == "_" {
			continue
		}
		switch imp {
		case "runtime":
			runtimePkg = localName
		case "path/filepath":
			filepathPkg = localName
		}
	}
	if runtimePkg == "" {
		return nil, nil
	}

	a := &callerFileAnalyzer{
		rel:          rel,
		fset:         fset,
		file:         parsed,
		fileDirDepth: goDirDepth(rel),
		runtimePkg:   runtimePkg,
		filepathPkg:  filepathPkg,
		funcs:        map[string]*ast.FuncDecl{},
		returnDepth:  map[string]int{},
		walkUpFuncs:  map[string]bool{},
		seenLines:    map[string]bool{},
	}
	for _, decl := range parsed.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			if fn.Recv == nil {
				a.funcs[fn.Name.Name] = fn
			}
		}
	}

	// Precompute which same-file helper functions contain a walk-up loop
	// seeking repo-root markers (directly or via a helper like isRoot).
	for name, fn := range a.funcs {
		if a.blockHasMarkerWalkUp(fn.Body, map[string]bool{}) {
			a.walkUpFuncs[name] = true
		}
	}

	// Fixed-point pass for same-file helpers returning a runtime.Caller-derived path.
	for range 3 {
		changed := false
		for name, fn := range a.funcs {
			if _, ok := a.returnDepth[name]; ok {
				continue
			}
			if d, ok := a.returnedCallerDepth(fn.Body); ok {
				a.returnDepth[name] = d
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	for _, decl := range parsed.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			a.analyzeBlock(fn.Body, map[string]int{})
		}
	}
	return a.violations, nil
}

func (a *callerFileAnalyzer) addViolation(node ast.Node, msg string) {
	loc := fmt.Sprintf("%s:%d", a.rel, a.fset.Position(node.Pos()).Line)
	key := loc + " " + msg
	if a.seenLines[key] {
		return
	}
	a.seenLines[key] = true
	a.violations = append(a.violations, loc+": "+msg)
}

func (a *callerFileAnalyzer) isPkgCall(call *ast.CallExpr, pkg, fn string) bool {
	if pkg == "" {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != fn {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

func (a *callerFileAnalyzer) evalPath(expr ast.Expr, taint map[string]int) (depth int, tainted bool, escaped bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.evalPath(e.X, taint)
	case *ast.Ident:
		d, ok := taint[e.Name]
		return d, ok, false
	case *ast.CompositeLit:
		if len(e.Elts) >= 1 {
			return a.evalJoinElems(e.Elts[0], e.Elts[1:], taint)
		}
	case *ast.CallExpr:
		if a.isPkgCall(e, a.filepathPkg, "Dir") && len(e.Args) == 1 {
			d, ok, esc := a.evalPath(e.Args[0], taint)
			if !ok {
				return 0, false, false
			}
			nd := d - 1
			return nd, true, esc || nd < 0
		}
		if (a.isPkgCall(e, a.filepathPkg, "Clean") || a.isPkgCall(e, a.filepathPkg, "Abs")) && len(e.Args) == 1 {
			return a.evalPath(e.Args[0], taint)
		}
		if a.isPkgCall(e, a.filepathPkg, "Join") && len(e.Args) >= 1 {
			return a.evalJoinElems(e.Args[0], e.Args[1:], taint)
		}
		if id, ok := e.Fun.(*ast.Ident); ok {
			if id.Name == "append" && len(e.Args) >= 1 {
				return a.evalJoinElems(e.Args[0], e.Args[1:], taint)
			}
			if d, ok := a.returnDepth[id.Name]; ok {
				return d, true, false
			}
		}
	}
	return 0, false, false
}

func (a *callerFileAnalyzer) evalJoinElems(base ast.Expr, elems []ast.Expr, taint map[string]int) (int, bool, bool) {
	d, ok, esc := a.evalPath(base, taint)
	if !ok {
		return 0, false, false
	}
	cur := d
	minD := d
	for _, arg := range elems {
		lit, ok := stringLiteral(arg)
		if !ok {
			continue
		}
		for _, seg := range strings.FieldsFunc(lit, func(r rune) bool { return r == '/' || r == '\\' }) {
			switch seg {
			case "", ".":
			case "..":
				cur--
				if cur < minD {
					minD = cur
				}
			default:
				cur++
			}
		}
	}
	return cur, true, esc || minD < 0
}

func (a *callerFileAnalyzer) returnedCallerDepth(body *ast.BlockStmt) (int, bool) {
	taint := map[string]int{}
	a.collectTaintInBlock(body, taint)
	var found bool
	var depth int
	ast.Inspect(body, func(n ast.Node) bool {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		for _, res := range ret.Results {
			if d, ok, _ := a.evalPath(res, taint); ok {
				if !found || d < depth {
					depth = d
					found = true
				}
			}
		}
		return true
	})
	return depth, found
}

func (a *callerFileAnalyzer) collectTaintInBlock(body *ast.BlockStmt, taint map[string]int) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			a.applyAssignTaint(stmt, taint, false)
		case *ast.ValueSpec:
			a.applyValueSpecTaint(stmt, taint, false)
		}
		return true
	})
}

func (a *callerFileAnalyzer) applyAssignTaint(stmt *ast.AssignStmt, taint map[string]int, report bool) {
	if len(stmt.Rhs) == 1 {
		if call, ok := stmt.Rhs[0].(*ast.CallExpr); ok && a.isPkgCall(call, a.runtimePkg, "Caller") {
			if len(stmt.Lhs) >= 2 {
				if id, ok := stmt.Lhs[1].(*ast.Ident); ok && id.Name != "_" {
					taint[id.Name] = a.fileDirDepth + 1
				}
			}
			return
		}
	}
	for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
		d, ok, esc := a.evalPath(stmt.Rhs[i], taint)
		if esc && report {
			a.addViolation(stmt.Rhs[i], "runtime.Caller path escapes above go/")
		}
		if ok {
			if id, isIdent := stmt.Lhs[i].(*ast.Ident); isIdent && id.Name != "_" {
				taint[id.Name] = d
			}
		}
	}
}

func (a *callerFileAnalyzer) applyValueSpecTaint(spec *ast.ValueSpec, taint map[string]int, report bool) {
	for i := 0; i < len(spec.Names) && i < len(spec.Values); i++ {
		d, ok, esc := a.evalPath(spec.Values[i], taint)
		if esc && report {
			a.addViolation(spec.Values[i], "runtime.Caller path escapes above go/")
		}
		if ok && spec.Names[i].Name != "_" {
			taint[spec.Names[i].Name] = d
		}
	}
}

func (a *callerFileAnalyzer) analyzeBlock(body *ast.BlockStmt, initialTaint map[string]int) {
	taint := map[string]int{}
	for k, v := range initialTaint {
		taint[k] = v
	}
	for _, stmt := range body.List {
		a.analyzeStmt(stmt, taint)
	}
}

func (a *callerFileAnalyzer) analyzeStmt(stmt ast.Stmt, taint map[string]int) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		a.applyAssignTaint(s, taint, true)
		for _, rhs := range s.Rhs {
			a.inspectExpr(rhs, taint)
		}
	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					a.applyValueSpecTaint(vs, taint, true)
					for _, val := range vs.Values {
						a.inspectExpr(val, taint)
					}
				}
			}
		}
	case *ast.IfStmt:
		branchTaint := cloneTaint(taint)
		a.analyzeStmt(s.Init, branchTaint)
		a.inspectExpr(s.Cond, branchTaint)
		a.analyzeBlock(s.Body, branchTaint)
		a.analyzeStmt(s.Else, branchTaint)
	case *ast.ForStmt:
		loopTaint := cloneTaint(taint)
		a.analyzeStmt(s.Init, loopTaint)
		if a.forLoopWalksUpTainted(s, loopTaint) && a.nodeHasRepoRootMarker(s, map[string]bool{}) {
			a.addViolation(s, "runtime.Caller feeds a filepath.Dir walk-up loop seeking repo-root markers")
			return
		}
		a.inspectExpr(s.Cond, loopTaint)
		a.analyzeBlock(s.Body, loopTaint)
		a.analyzeStmt(s.Post, loopTaint)
	case *ast.RangeStmt:
		loopTaint := cloneTaint(taint)
		a.inspectExpr(s.X, loopTaint)
		a.analyzeBlock(s.Body, loopTaint)
	case *ast.BlockStmt:
		a.analyzeBlock(s, taint)
	case *ast.SwitchStmt:
		swTaint := cloneTaint(taint)
		a.analyzeStmt(s.Init, swTaint)
		a.inspectExpr(s.Tag, swTaint)
		for _, clause := range s.Body.List {
			if cc, ok := clause.(*ast.CaseClause); ok {
				for _, e := range cc.List {
					a.inspectExpr(e, swTaint)
				}
				cTaint := cloneTaint(swTaint)
				for _, bs := range cc.Body {
					a.analyzeStmt(bs, cTaint)
				}
			}
		}
	case *ast.ReturnStmt:
		for _, res := range s.Results {
			a.inspectExpr(res, taint)
		}
	case *ast.ExprStmt:
		a.inspectExpr(s.X, taint)
	case *ast.DeferStmt:
		a.inspectExpr(s.Call, taint)
	case *ast.GoStmt:
		a.inspectExpr(s.Call, taint)
	}
}

func (a *callerFileAnalyzer) inspectExpr(expr ast.Expr, taint map[string]int) {
	if expr == nil {
		return
	}
	ast.Inspect(expr, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			a.analyzeBlock(node.Body, taint)
			return false
		case *ast.CallExpr:
			if _, ok, esc := a.evalPath(node, taint); ok && esc {
				a.addViolation(node, "runtime.Caller path escapes above go/")
				return false
			}
			if id, ok := node.Fun.(*ast.Ident); ok && a.walkUpFuncs[id.Name] {
				for _, arg := range node.Args {
					if _, tainted, _ := a.evalPath(arg, taint); tainted {
						a.addViolation(node, fmt.Sprintf("runtime.Caller feeds walk-up helper %s seeking repo-root markers", id.Name))
						break
					}
				}
			}
		}
		return true
	})
}

func (a *callerFileAnalyzer) forLoopWalksUpTainted(loop *ast.ForStmt, taint map[string]int) bool {
	found := false
	check := func(node ast.Node) {
		if node == nil || found {
			return
		}
		ast.Inspect(node, func(n ast.Node) bool {
			if found {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok || !a.isPkgCall(call, a.filepathPkg, "Dir") || len(call.Args) != 1 {
				return true
			}
			if _, tainted, _ := a.evalPath(call.Args[0], taint); tainted {
				found = true
				return false
			}
			return true
		})
	}
	check(loop.Post)
	check(loop.Body)
	return found
}

func (a *callerFileAnalyzer) blockHasMarkerWalkUp(body *ast.BlockStmt, visited map[string]bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		loop, ok := n.(*ast.ForStmt)
		if !ok {
			return true
		}
		hasDir := false
		ast.Inspect(loop, func(inner ast.Node) bool {
			if call, ok := inner.(*ast.CallExpr); ok && a.isPkgCall(call, a.filepathPkg, "Dir") {
				hasDir = true
				return false
			}
			return true
		})
		if hasDir && a.nodeHasRepoRootMarker(loop, visited) {
			found = true
			return false
		}
		return true
	})
	return found
}

func (a *callerFileAnalyzer) nodeHasRepoRootMarker(node ast.Node, visited map[string]bool) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				if val, err := strconv.Unquote(x.Value); err == nil && isRepoRootMarkerLiteral(val) {
					found = true
					return false
				}
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && !visited[id.Name] {
				if fn, exists := a.funcs[id.Name]; exists {
					visited[id.Name] = true
					if a.nodeHasRepoRootMarker(fn.Body, visited) {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

func isRepoRootMarkerLiteral(s string) bool {
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if repoRootMarkers[seg] {
			return true
		}
	}
	return false
}

func stringLiteral(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func cloneTaint(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
