// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdklockstep

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/packages"
)

// Pin binds one exported wire constant to its local alias symbol, its pinned
// SDK symbol, and its historic literal value.
type Pin struct {
	Local any
	SDK   any
	Want  any
}

// Spec describes an exhaustive wire-constant lockstep check between a local
// core alias package and its pinned eshu-sdk/runtimecontract package.
type Spec struct {
	// LocalPkg is the import path of the local alias package under test.
	LocalPkg string
	// SDKPkg is the import path of the pinned eshu-sdk/runtimecontract package.
	SDKPkg string
	// Pins maps each checked constant name to its local symbol, SDK symbol,
	// and historic wire literal.
	Pins map[string]Pin
	// PeerPartitionPkgs lists sibling local packages whose direct SDKPkg
	// aliases partition ownership of SDKPkg with LocalPkg. When non-empty,
	// Check verifies that Pins plus all peers' direct SDKPkg aliases cover
	// SDKPkg with no gaps, overlaps, or value drift, instead of requiring
	// Pins alone to cover every constant in SDKPkg.
	PeerPartitionPkgs []string
	// LocalDirectAliasesOnly restricts local-package inspection to exported
	// constants declared directly as aliases of SDKPkg (const X = sdk.X),
	// excluding non-SDK constants and indirect re-exports from other local
	// packages (which must be pinned in their owning packages and are covered
	// transitively).
	LocalDirectAliasesOnly bool
}

type loadedPkg struct {
	pkg        *packages.Package
	withSyntax bool
}

var (
	pkgCacheMu sync.Mutex
	pkgCache   = map[string]loadedPkg{}
)

// MergePins combines pin tables split across sibling test files and fails t if
// any constant name appears more than once.
func MergePins(t testing.TB, tables ...map[string]Pin) map[string]Pin {
	t.Helper()
	total := 0
	for _, tbl := range tables {
		total += len(tbl)
	}
	merged := make(map[string]Pin, total)
	for _, tbl := range tables {
		for name, pin := range tbl {
			if _, exists := merged[name]; exists {
				t.Fatalf("sdklockstep: duplicate pin entry %q across split pin tables", name)
			}
			merged[name] = pin
		}
	}
	return merged
}

// Verify checks spec and reports every lockstep or literal-parity failure on t.
func Verify(t testing.TB, spec Spec) {
	t.Helper()
	for _, msg := range Check(spec) {
		t.Error(msg)
	}
}

// Check loads the configured packages and verifies exhaustive wire-constant
// parity and count lockstep. It returns an empty slice when all checks pass.
func Check(spec Spec) []string {
	if spec.LocalPkg == "" || spec.SDKPkg == "" {
		return []string{"sdklockstep: LocalPkg and SDKPkg are required"}
	}

	needSyntax := spec.LocalDirectAliasesOnly || len(spec.PeerPartitionPkgs) > 0
	patterns := make([]string, 0, 2+len(spec.PeerPartitionPkgs))
	patterns = append(patterns, spec.LocalPkg, spec.SDKPkg)
	patterns = append(patterns, spec.PeerPartitionPkgs...)

	pkgs, err := loadPackages(needSyntax, patterns...)
	if err != nil {
		return []string{err.Error()}
	}

	sdkConsts, errs := extractExportedConsts(pkgs[spec.SDKPkg], spec.SDKPkg)
	if len(errs) > 0 {
		return errs
	}

	var localConsts map[string]constValue
	if spec.LocalDirectAliasesOnly {
		localConsts, errs = extractDirectSDKAliases(pkgs[spec.LocalPkg], spec.SDKPkg)
	} else {
		localConsts, errs = extractExportedConsts(pkgs[spec.LocalPkg], spec.LocalPkg)
	}
	if len(errs) > 0 {
		return errs
	}

	peerConsts := make(map[string]map[string]constValue, len(spec.PeerPartitionPkgs))
	for _, peerPath := range spec.PeerPartitionPkgs {
		consts, peerErrs := extractDirectSDKAliases(pkgs[peerPath], spec.SDKPkg)
		if len(peerErrs) > 0 {
			return peerErrs
		}
		peerConsts[peerPath] = consts
	}

	return compareConsts(spec.LocalPkg, spec.SDKPkg, localConsts, sdkConsts, peerConsts, spec.Pins)
}

func loadPackages(needSyntax bool, paths ...string) (map[string]*packages.Package, error) {
	pkgCacheMu.Lock()
	defer pkgCacheMu.Unlock()

	var missing []string
	for _, p := range paths {
		cached, ok := pkgCache[p]
		if !ok || (needSyntax && !cached.withSyntax) {
			missing = append(missing, p)
		}
	}

	if len(missing) > 0 {
		mode := packages.NeedName | packages.NeedTypes
		if needSyntax {
			mode |= packages.NeedSyntax | packages.NeedTypesInfo
		}
		cfg := &packages.Config{
			Mode: mode,
			Env:  packageLoadEnv(),
		}
		loaded, err := packages.Load(cfg, missing...)
		if err != nil {
			return nil, fmt.Errorf("sdklockstep: load packages %v: %w", missing, err)
		}
		for _, pkg := range loaded {
			if len(pkg.Errors) > 0 {
				return nil, fmt.Errorf("sdklockstep: package %s load errors: %v", pkg.PkgPath, pkg.Errors)
			}
			pkgCache[pkg.PkgPath] = loadedPkg{pkg: pkg, withSyntax: needSyntax}
		}
	}

	out := make(map[string]*packages.Package, len(paths))
	for _, p := range paths {
		entry, ok := pkgCache[p]
		if !ok || entry.pkg == nil || entry.pkg.Types == nil {
			return nil, fmt.Errorf("sdklockstep: package %q was not loaded with type info", p)
		}
		out[p] = entry.pkg
	}
	return out, nil
}

func packageLoadEnv() []string {
	return packageLoadEnvFrom(os.Environ(), os.Getenv("GOROOT"))
}

func packageLoadEnvFrom(env []string, goroot string) []string {
	goroot = strings.TrimSpace(goroot)
	if goroot == "" {
		return env
	}
	gorootBin := filepath.Clean(filepath.Join(goroot, "bin"))
	out := append([]string(nil), env...)
	for i, kv := range out {
		if !strings.HasPrefix(kv, "PATH=") {
			continue
		}
		pathVal := strings.TrimPrefix(kv, "PATH=")
		for _, entry := range filepath.SplitList(pathVal) {
			if entry != "" && filepath.Clean(entry) == gorootBin {
				return out
			}
		}
		if pathVal == "" {
			out[i] = "PATH=" + gorootBin
		} else {
			out[i] = "PATH=" + gorootBin + string(os.PathListSeparator) + pathVal
		}
		return out
	}
	return append(out, "PATH="+gorootBin)
}

func extractExportedConsts(pkg *packages.Package, label string) (map[string]constValue, []string) {
	scope := pkg.Types.Scope()
	out := make(map[string]constValue)
	var errs []string
	for _, name := range scope.Names() {
		c, ok := scope.Lookup(name).(*types.Const)
		if !ok || !c.Exported() {
			continue
		}
		val, err := fromConstant(c.Val())
		if err != nil {
			errs = append(errs, fmt.Sprintf("sdklockstep: %s.%s: %v", label, name, err))
			continue
		}
		out[name] = val
	}
	return out, errs
}

func extractDirectSDKAliases(pkg *packages.Package, sdkPkgPath string) (map[string]constValue, []string) {
	out := make(map[string]constValue)
	var errs []string
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			collectSpecAliases(pkg, sdkPkgPath, gd.Specs, out, &errs)
		}
	}
	return out, errs
}

func collectSpecAliases(
	pkg *packages.Package,
	sdkPkgPath string,
	specs []ast.Spec,
	out map[string]constValue,
	errs *[]string,
) {
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, id := range vs.Names {
			if !id.IsExported() || i >= len(vs.Values) {
				continue
			}
			sel, ok := vs.Values[i].(*ast.SelectorExpr)
			if !ok {
				continue
			}
			used, ok := pkg.TypesInfo.Uses[sel.Sel].(*types.Const)
			if !ok || used.Pkg() == nil || used.Pkg().Path() != sdkPkgPath {
				continue
			}
			def, ok := pkg.TypesInfo.Defs[id].(*types.Const)
			if !ok {
				continue
			}
			val, err := fromConstant(def.Val())
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("sdklockstep: %s.%s: %v", pkg.PkgPath, id.Name, err))
				continue
			}
			out[id.Name] = val
		}
	}
}
