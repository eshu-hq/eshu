// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/packages"
)

type workspaceConcreteType struct {
	named     *types.Named
	uid       string
	path      string
	line      int
	methodSet map[string]struct{}
	fset      *token.FileSet
	pkg       *types.Package
	ptrType   types.Type
	isGeneric bool
}

type namedInterfaceInfo struct {
	iface   *types.Interface
	name    string
	pkgPath string
	uid     string
	path    string
}

func extractImplementsAndExternalRoots(
	ctx context.Context,
	pkgs []*packages.Package,
	resolver *nodeResolver,
) ([]workspaceConcreteType, []Edge, []RootHint, error) {
	concretes, wsIfaces, extIfaces, errIface := collectTypesForImplements(pkgs, resolver)
	var edges []Edge
	var roots []RootHint

	for _, c := range concretes {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, fmt.Errorf("extract implements canceled: %w", err)
		}
		if c.isGeneric || len(c.methodSet) == 0 {
			continue
		}

		// Arbiter Fork B.1: Every exported method of a workspace concrete type
		// implementing builtin error becomes a RootHint so stdlib/third-party
		// anonymous-interface assertions on errors (Unwrap, Is, As, Timeout,
		// Temporary, GRPCStatus, Cause, etc.) never produce false dead positives.
		// Unexported methods stay precise.
		if errIface != nil && (types.Implements(c.named, errIface) || types.Implements(c.ptrType, errIface)) {
			roots = append(roots, collectErrorTypeExportedMethodRoots(c, resolver)...)
		}

		for _, wsIface := range wsIfaces {
			if !hasAllMethodNames(c.methodSet, wsIface.iface) {
				continue
			}
			if types.Implements(c.named, wsIface.iface) || types.Implements(c.ptrType, wsIface.iface) {
				edges = append(edges, Edge{
					SourceUID:  c.uid,
					TargetUID:  wsIface.uid,
					EdgeKind:   EdgeKindImplements,
					SourcePath: c.path,
					TargetPath: wsIface.path,
					Line:       c.line,
				})
			}
		}

		for _, extIface := range extIfaces {
			if !hasAllMethodNames(c.methodSet, extIface.iface) {
				continue
			}
			if !types.Implements(c.named, extIface.iface) && !types.Implements(c.ptrType, extIface.iface) {
				continue
			}
			for i := 0; i < extIface.iface.NumMethods(); i++ {
				m := extIface.iface.Method(i)
				obj, _, _ := types.LookupFieldOrMethod(c.named, true, c.pkg, m.Name())
				implFn, ok := obj.(*types.Func)
				if !ok {
					continue
				}
				uid, relPath, resolved := resolver.resolveFunc(c.fset, implFn)
				if !resolved {
					continue
				}
				roots = append(roots, RootHint{
					UID:       uid,
					Path:      relPath,
					Category:  "framework_callback_roots",
					Kind:      "go.stdlib_or_external_interface_method",
					Framework: extIface.pkgPath,
					Detail:    extIface.name + "." + m.Name(),
				})
			}
		}
	}

	return concretes, edges, roots, nil
}

func collectErrorTypeExportedMethodRoots(c workspaceConcreteType, resolver *nodeResolver) []RootHint {
	seen := make(map[string]struct{})
	var roots []RootHint
	typeName := ""
	if c.named != nil && c.named.Obj() != nil {
		typeName = c.named.Obj().Name()
	}

	addFromSet := func(mset *types.MethodSet) {
		for i := 0; i < mset.Len(); i++ {
			fn, ok := mset.At(i).Obj().(*types.Func)
			if !ok || !ast.IsExported(fn.Name()) || fn.Name() == "Error" {
				continue
			}
			uid, relPath, resolved := resolver.resolveFunc(c.fset, fn)
			if !resolved {
				continue
			}
			if _, dup := seen[uid]; dup {
				continue
			}
			seen[uid] = struct{}{}
			detail := fn.Name()
			if typeName != "" {
				detail = typeName + "." + fn.Name()
			}
			roots = append(roots, RootHint{
				UID:       uid,
				Path:      relPath,
				Category:  "framework_callback_roots",
				Kind:      "go.error_type_exported_method",
				Framework: "errors",
				Detail:    detail,
			})
		}
	}

	addFromSet(types.NewMethodSet(c.ptrType))
	addFromSet(types.NewMethodSet(c.named))
	return roots
}

func collectTypesForImplements(
	pkgs []*packages.Package,
	resolver *nodeResolver,
) ([]workspaceConcreteType, []namedInterfaceInfo, []namedInterfaceInfo, *types.Interface) {
	seenConcrete := make(map[string]struct{})
	seenWSIface := make(map[string]struct{})
	seenExtIface := make(map[string]struct{})

	var concretes []workspaceConcreteType
	var wsIfaces []namedInterfaceInfo
	var extIfaces []namedInterfaceInfo
	var errIface *types.Interface

	if errObj := types.Universe.Lookup("error"); errObj != nil {
		if ei, ok := errObj.Type().Underlying().(*types.Interface); ok && ei.NumMethods() > 0 {
			errIface = ei
			seenExtIface["builtin.error"] = struct{}{}
			extIfaces = append(extIfaces, namedInterfaceInfo{
				iface:   ei,
				name:    "error",
				pkgPath: "builtin",
			})
		}
	}

	addExternalInterfaceInfo := func(info namedInterfaceInfo) {
		if info.iface == nil || info.iface.NumMethods() == 0 {
			return
		}
		key := info.pkgPath + "." + info.name
		if _, dup := seenExtIface[key]; dup {
			return
		}
		seenExtIface[key] = struct{}{}
		extIfaces = append(extIfaces, info)
	}

	addExternalInterface := func(tn *types.TypeName, iface *types.Interface) {
		if iface == nil || iface.NumMethods() == 0 {
			return
		}
		pkgPath := "builtin"
		if tn.Pkg() != nil && tn.Pkg().Path() != "" {
			pkgPath = tn.Pkg().Path()
		}
		addExternalInterfaceInfo(namedInterfaceInfo{
			iface:   iface,
			name:    tn.Name(),
			pkgPath: pkgPath,
		})
	}

	for _, synth := range buildSynthesizedStdlibInterfaces(pkgs) {
		addExternalInterfaceInfo(synth)
	}

	for _, pkg := range pkgs {
		if pkg == nil || pkg.Types == nil || pkg.Fset == nil {
			continue
		}
		collectPackageDeclaredTypes(pkg, resolver, seenConcrete, seenWSIface, &concretes, &wsIfaces)
		collectPackageExternalInterfaces(pkg, resolver, addExternalInterface)
	}

	return concretes, wsIfaces, extIfaces, errIface
}

func collectPackageDeclaredTypes(
	pkg *packages.Package,
	resolver *nodeResolver,
	seenConcrete, seenWSIface map[string]struct{},
	concretes *[]workspaceConcreteType,
	wsIfaces *[]namedInterfaceInfo,
) {
	scope := pkg.Types.Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		named, ok := tn.Type().(*types.Named)
		if !ok {
			continue
		}
		uid, relPath, line, inWS := resolver.resolveTypeName(pkg.Fset, tn)
		if !inWS {
			continue
		}
		if iface, isIface := named.Underlying().(*types.Interface); isIface {
			if iface.NumMethods() == 0 {
				continue
			}
			if _, dup := seenWSIface[uid]; dup {
				continue
			}
			seenWSIface[uid] = struct{}{}
			*wsIfaces = append(*wsIfaces, namedInterfaceInfo{
				iface:   iface,
				name:    tn.Name(),
				pkgPath: pkg.PkgPath,
				uid:     uid,
				path:    relPath,
			})
			continue
		}
		if _, dup := seenConcrete[uid]; dup {
			continue
		}
		seenConcrete[uid] = struct{}{}
		ptr := types.NewPointer(named)
		*concretes = append(*concretes, workspaceConcreteType{
			named:     named,
			uid:       uid,
			path:      relPath,
			line:      line,
			methodSet: collectMethodNames(named, ptr),
			fset:      pkg.Fset,
			pkg:       pkg.Types,
			ptrType:   ptr,
			isGeneric: named.TypeParams().Len() > 0,
		})
	}
}

func collectPackageExternalInterfaces(
	pkg *packages.Package,
	resolver *nodeResolver,
	add func(tn *types.TypeName, iface *types.Interface),
) {
	for _, impPkg := range pkg.Imports {
		if impPkg == nil || impPkg.Types == nil {
			continue
		}
		impScope := impPkg.Types.Scope()
		for _, name := range impScope.Names() {
			if !ast.IsExported(name) {
				continue
			}
			tn, ok := impScope.Lookup(name).(*types.TypeName)
			if !ok {
				continue
			}
			if _, _, _, inWS := resolver.resolveTypeName(impPkg.Fset, tn); inWS {
				continue
			}
			if iface, isIface := tn.Type().Underlying().(*types.Interface); isIface && iface.NumMethods() > 0 {
				add(tn, iface)
			}
		}
	}

	if pkg.TypesInfo != nil {
		for _, obj := range pkg.TypesInfo.Uses {
			tn, ok := obj.(*types.TypeName)
			if !ok {
				continue
			}
			if _, _, _, inWS := resolver.resolveTypeName(pkg.Fset, tn); inWS {
				continue
			}
			if iface, isIface := tn.Type().Underlying().(*types.Interface); isIface && iface.NumMethods() > 0 {
				add(tn, iface)
			}
		}
	}
}

func collectMethodNames(t, ptr types.Type) map[string]struct{} {
	mset := types.NewMethodSet(ptr)
	names := make(map[string]struct{}, mset.Len())
	for i := 0; i < mset.Len(); i++ {
		names[mset.At(i).Obj().Name()] = struct{}{}
	}
	valSet := types.NewMethodSet(t)
	for i := 0; i < valSet.Len(); i++ {
		names[valSet.At(i).Obj().Name()] = struct{}{}
	}
	return names
}

func hasAllMethodNames(methodSet map[string]struct{}, iface *types.Interface) bool {
	for i := 0; i < iface.NumMethods(); i++ {
		if _, ok := methodSet[iface.Method(i).Name()]; !ok {
			return false
		}
	}
	return true
}
