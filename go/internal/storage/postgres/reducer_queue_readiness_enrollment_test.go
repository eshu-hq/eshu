// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// TestEveryReadinessFailureClassIsEnrolled is the drift guard for
// nonCountingReducerRetryFailureClasses.
//
// A readiness-gate miss is not a failure on the intent's own merits — it means
// an upstream phase has not published yet. Counting it toward maxAttempts
// dead-letters a still-pending intent, and the succeeded-only reopen path never
// reopens a dead letter, so the work is lost until someone notices.
//
// Enumerating the classes by hand is what failed, twice. At #5046 the list
// recognised eight of the twenty-five readiness classes the reducer actually
// returns; the other seventeen had gone in one at a time with nothing checking.
// And the hand sweep written to find them missed six, which this guard caught
// on its first run. So this test does not restate the list. It parses every non-test file in
// internal/reducer with go/ast, finds each type that both reports
// `Retryable() bool { return true }` and returns a `*_not_ready` string from
// `FailureClass() string`, and requires that class to be registered.
//
// go/ast rather than a regex: reordering, reformatting, or commenting the
// source cannot fool it, and a class assembled at runtime rather than returned
// as a literal is reported as unreadable instead of silently passing.
func TestEveryReadinessFailureClassIsEnrolled(t *testing.T) {
	t.Parallel()

	found, unreadable := readinessFailureClassesInReducer(t)
	if len(found) == 0 {
		t.Fatal("parsed internal/reducer and found no readiness failure classes at all; the scan is broken, not the registry")
	}

	// A FailureClass() the scan could not read is NOT a pass. Object resolution
	// is per-file, so a constant declared in a different file from its method
	// resolves to nothing — and without this the class would simply vanish from
	// `found` while the test stayed green on the other 25.
	for _, ref := range unreadable {
		t.Errorf(
			"FailureClass() in %s returns %s, which this scan cannot resolve to a string. "+
				"Object resolution is per-file, so the constant is probably declared in another "+
				"file. Move it beside its method, or teach returnedStringLiteral to resolve it — "+
				"leaving it unreadable would silently exempt the class from this guard.",
			ref.file, ref.ident,
		)
	}

	enrolled := make(map[string]bool, len(nonCountingReducerRetryFailureClasses))
	for _, class := range nonCountingReducerRetryFailureClasses {
		enrolled[class] = true
	}

	var missing []string
	for class := range found {
		if !enrolled[class] {
			missing = append(missing, class+" ("+found[class]+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf(
			"readiness failure classes returned by a Retryable() reducer error but NOT enrolled in "+
				"nonCountingReducerRetryFailureClasses:\n  %s\n"+
				"An unenrolled readiness miss counts toward maxAttempts and can dead-letter a "+
				"still-pending intent that the succeeded-only reopen path never reopens. Export a "+
				"constant for the class and add a WaitingDeferralMap row in reducer_waiting.go with Counting: false.",
			strings.Join(missing, "\n  "),
		)
	}
}

// unreadableFailureClassRef is a FailureClass() the scan could not reduce to a
// string: it returns a named constant whose declaration this pass never saw.
type unreadableFailureClassRef struct {
	ident string
	file  string
}

// readinessFailureClassesInReducer returns every `*_not_ready` failure class
// returned by a type in internal/reducer or one of its immediate family
// subpackages (awscloud, iamcan, secgroup, ...) whose Retryable() reports
// true, mapped to the reducerDir-relative file that declares it, plus every
// FailureClass() on such a type that the scan could NOT read. It also covers a
// type anywhere else in go/internal whose FailureClass() returns a
// reducer-tree constant (#7268); those map to a go/internal-relative file.
//
// The second return is what keeps the first honest. A class the scan cannot
// read is indistinguishable from a class that does not exist, so without it a
// constant declared away from its method would drop out of the results and the
// guard would pass while silently exempting that class.
func readinessFailureClassesInReducer(t *testing.T) (map[string]string, []unreadableFailureClassRef) {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	reducerDir := filepath.Join(filepath.Dir(thisFile), "..", "..", "reducer")

	// #6061 is moving readiness families out of the reducer root into their own
	// one-level-deep subpackages (awscloud, iamcan, secgroup, ...), and eight
	// classes had already gone dark this way before this scan was fixed: the
	// AST walk below only ever looked at reducerDir's own files, so a class
	// whose type moved into a subpackage silently dropped out of `found` while
	// this guard kept passing. Fixed by walking reducerDir AND each of its
	// immediate subdirectories -- but not deeper. Every *_not_ready class in the
	// tree today lives at one of those two depths; going deeper would start
	// descending into a family's own nested test-helper packages (for example
	// internal/reducer/factwrite/testutil), which declare no reducer types
	// at all.
	dirs := []string{reducerDir}
	topEntries, err := os.ReadDir(reducerDir)
	if err != nil {
		t.Fatalf("read %s: %v", reducerDir, err)
	}
	for _, entry := range topEntries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(reducerDir, entry.Name()))
		}
	}

	// Walked explicitly rather than with parser.ParseDir, which is deprecated as
	// of Go 1.25. Mode 0 (not SkipObjectResolution) is load-bearing: FailureClass
	// returns a named constant, and returnedStringLiteral follows Ident.Obj to its
	// declaration. Each constant is declared in the same file as its method --
	// true at the reducer root, and independently re-verified for every family
	// subpackage this scan covers when this was widened -- so per-file (not
	// per-package) resolution is enough.
	fset := token.NewFileSet()
	parsedFiles := make(map[string]*ast.File)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			parsed, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				t.Fatalf("parse %s: %v", path, parseErr)
			}
			parsedFiles[path] = parsed
		}
	}
	if len(parsedFiles) == 0 {
		t.Fatalf("no non-test Go files parsed under %s (root + immediate subpackages); the guard would pass vacuously", reducerDir)
	}

	// #7268: a reducer-queue class can be returned from outside the reducer
	// tree. The shared-edge writer's target-miss error returns
	// reducer.SharedEdgeTargetNotReadyFailureClass, so the scan also walks the
	// rest of go/internal for FailureClass() bodies returning a reducer-tree
	// constant. Outside the tree only such selectors count: a literal
	// *_not_ready class there belongs to another queue (collectors), not this
	// one.
	consts, aliases := reducerTreeConstants(reducerDir, parsedFiles)
	// The failure-class constants live in Layer 0 go/internal/contract/**
	// packages; the reducer tree re-exports them (recorded as aliases above).
	// Seed every contract package's string literals into consts so direct
	// selectors and alias chains resolve through reducerSelectorClass.
	for pkgPath, values := range contractConstValuesByImportPath() {
		consts[pkgPath] = values
	}
	internalDir := filepath.Join(reducerDir, "..")
	outsideFiles := parseReducerClassReferencesOutsideTree(t, fset, internalDir, parsedFiles)

	// Keys are "<dir>\x00<receiver type>": two packages may declare a type of
	// the same name, and only the same package's Retryable() may pair with it.
	retryable := map[string]bool{}
	classes := map[string][2]string{}
	unreadable := map[string]unreadableFailureClassRef{}

	scanFile := func(path string, file *ast.File, inTree bool) {
		location := reducerRelativePath(reducerDir, path)
		if !inTree {
			location = reducerRelativePath(internalDir, path)
		}
		for _, decl := range file.Decls {
			fn, isFunc := decl.(*ast.FuncDecl)
			if !isFunc || fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			recv := receiverTypeName(fn.Recv.List[0].Type)
			if recv == "" {
				continue
			}
			key := filepath.Dir(path) + "\x00" + recv
			switch fn.Name.Name {
			case "Retryable":
				if returnsTrue(fn) {
					retryable[key] = true
				}
			case "FailureClass":
				class, unresolvedIdent, isReducerSelector := reducerSelectorClass(file, fn, consts, aliases)
				if !isReducerSelector {
					if !inTree {
						continue
					}
					class, unresolvedIdent = returnedStringLiteral(file, fn)
				}
				switch {
				case strings.HasSuffix(class, "_not_ready"):
					classes[key] = [2]string{class, location}
				case unresolvedIdent != "":
					unreadable[key] = unreadableFailureClassRef{ident: unresolvedIdent, file: location}
				}
			}
		}
	}
	for path, file := range parsedFiles {
		scanFile(path, file, true)
	}
	for path, file := range outsideFiles {
		scanFile(path, file, false)
	}

	found := map[string]string{}
	for recv, class := range classes {
		if retryable[recv] {
			found[class[0]] = class[1]
		}
	}

	// Only unreadable classes on RETRYABLE types matter; a terminal error's
	// class is not this guard's business.
	var unreadableRefs []unreadableFailureClassRef
	for recv, ref := range unreadable {
		if retryable[recv] {
			unreadableRefs = append(unreadableRefs, ref)
		}
	}
	sort.Slice(unreadableRefs, func(i, j int) bool {
		return unreadableRefs[i].ident < unreadableRefs[j].ident
	})
	return found, unreadableRefs
}

// reducerRelativePath renders path relative to reducerDir, e.g.
// "aws_relationship_materialization.go" for a root file and
// "awscloud/aws_cloud_image_materialization.go" for a family-subpackage one.
// A bare base name is ambiguous once the scan covers subpackages -- two
// families could each have a file with the same name -- so this is what keeps
// the reported location unambiguous. Falls back to the base name only if path
// somehow is not under reducerDir, which parser.ParseFile could not have
// produced.
func reducerRelativePath(reducerDir, path string) string {
	rel, err := filepath.Rel(reducerDir, path)
	if err != nil {
		return filepath.Base(path)
	}
	return rel
}

func receiverTypeName(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.Ident:
		return typed.Name
	case *ast.StarExpr:
		return receiverTypeName(typed.X)
	default:
		return ""
	}
}

func returnsTrue(fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return false
	}
	ret, isReturn := fn.Body.List[0].(*ast.ReturnStmt)
	if !isReturn || len(ret.Results) != 1 {
		return false
	}
	ident, isIdent := ret.Results[0].(*ast.Ident)
	return isIdent && ident.Name == "true"
}

// returnedStringLiteral resolves a FailureClass body of the form
// `return "literal"` or `return SomeExportedConstant`, where the constant's own
// declaration carries the literal.
//
// It returns (value, "") when it could read the class, and ("", identifier)
// when the body returns a NAMED constant it could not reduce to a string —
// object resolution is per-file, so a constant declared in another file lands
// here. That second return exists so the caller can fail instead of treating an
// unreadable class as an absent one; silently returning "" for both was the
// hole (#6014 review).
//
// A body that returns neither a string literal nor a bare identifier yields
// ("", "") and is simply not scanned.
func returnedStringLiteral(file *ast.File, fn *ast.FuncDecl) (string, string) {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return "", ""
	}
	ret, isReturn := fn.Body.List[0].(*ast.ReturnStmt)
	if !isReturn || len(ret.Results) != 1 {
		return "", ""
	}
	switch result := ret.Results[0].(type) {
	case *ast.BasicLit:
		if result.Kind != token.STRING {
			return "", ""
		}
		value, err := strconv.Unquote(result.Value)
		if err != nil {
			return "", ""
		}
		return value, ""
	case *ast.Ident:
		if result.Obj == nil {
			return "", result.Name
		}
		spec, isSpec := result.Obj.Decl.(*ast.ValueSpec)
		if !isSpec || len(spec.Values) != 1 {
			return "", result.Name
		}
		if sel, isSelector := spec.Values[0].(*ast.SelectorExpr); isSelector {
			// The class constants live in Layer 0 go/internal/contract/**
			// packages; the reducer declaration re-exports them, so resolve
			// the selector against that contract package's literals — only
			// when sel.X actually binds to a Layer 0 contract package in this
			// file. An unbound or foreign selector fails closed as unreadable.
			pkgIdent, isIdent := sel.X.(*ast.Ident)
			if !isIdent {
				return "", result.Name
			}
			targetImport := importPathForName(file, pkgIdent.Name)
			if !isContractFailureClassImport(targetImport) {
				return "", result.Name
			}
			if value, found := contractStringConst(targetImport, sel.Sel.Name); found {
				return value, ""
			}
			return "", result.Name
		}
		lit, isLit := spec.Values[0].(*ast.BasicLit)
		if !isLit || lit.Kind != token.STRING {
			return "", result.Name
		}
		value, err := strconv.Unquote(lit.Value)
		if err != nil {
			return "", result.Name
		}
		return value, ""
	default:
		return "", ""
	}
}

var (
	contractConstValuesOnce sync.Once
	contractConstValues     map[string]map[string]string
)

// contractStringConst resolves a constant name in a Layer 0 contract package
// to its string literal, parsed once from that tree's non-test sources.
func contractStringConst(importPath, name string) (string, bool) {
	pkgConsts := contractConstValuesByImportPath()[importPath]
	value, found := pkgConsts[name]
	return value, found
}

// readinessConstValuesMap returns every string constant in
// go/internal/contract/readiness keyed by name.
func readinessConstValuesMap() map[string]string {
	return contractConstValuesByImportPath()[readinessImportPath]
}

// contractConstValuesByImportPath returns every string constant in every
// package under go/internal/contract/** keyed by (importPath -> constName),
// parsed once. Anchored via runtime.Caller(0), never CWD.
func contractConstValuesByImportPath() map[string]map[string]string {
	contractConstValuesOnce.Do(func() {
		contractConstValues = map[string]map[string]string{}
		_, thisFile, _, ok := runtime.Caller(0)
		if !ok {
			return
		}
		contractRoot := filepath.Join(filepath.Dir(thisFile), "..", "..", "contract")
		fset := token.NewFileSet()
		_ = filepath.WalkDir(contractRoot, func(filePath string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() {
				return nil
			}
			fileName := entry.Name()
			if !strings.HasSuffix(fileName, ".go") || strings.HasSuffix(fileName, "_test.go") {
				return nil
			}
			relDir, err := filepath.Rel(contractRoot, filepath.Dir(filePath))
			if err != nil {
				return nil
			}
			importPath := contractImportPath
			if relDir != "." {
				importPath = path.Join(contractImportPath, filepath.ToSlash(relDir))
			}
			parsed, parseErr := parser.ParseFile(fset, filePath, nil, 0)
			if parseErr != nil {
				return nil
			}
			pkgConsts := contractConstValues[importPath]
			if pkgConsts == nil {
				pkgConsts = map[string]string{}
				contractConstValues[importPath] = pkgConsts
			}
			for _, decl := range parsed.Decls {
				gen, isGen := decl.(*ast.GenDecl)
				if !isGen || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					valueSpec, isValueSpec := spec.(*ast.ValueSpec)
					if !isValueSpec {
						continue
					}
					for i, valueName := range valueSpec.Names {
						if i >= len(valueSpec.Values) {
							continue
						}
						lit, isLit := valueSpec.Values[i].(*ast.BasicLit)
						if !isLit || lit.Kind != token.STRING {
							continue
						}
						if unquoted, err := strconv.Unquote(lit.Value); err == nil {
							pkgConsts[valueName.Name] = unquoted
						}
					}
				}
			}
			return nil
		})
	})
	return contractConstValues
}
