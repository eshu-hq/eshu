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

type genericInstantiation struct {
	origin *types.Named
	inst   *types.Named
	ptr    types.Type
}

type resolvedConcreteTarget struct {
	uid  string
	path string
}

// extractWorkspaceInterfaceDispatch replaces whole-program cha.CallGraph with a
// workspace-only go/types dynamic interface dispatch pass (Arbiter Fork C.3).
//
// It walks cleanPkgs syntax, skipping functions already precisely analyzed by
// RTA (rtaCoveredUIDs), and for every MethodVal or MethodExpr whose receiver is
// an interface (named or anonymous, from any package including stdlib) or a
// constrained type parameter, emits CALLS (in call position) or REFERENCES
// (method value / method expression) edges to every matching workspace concrete
// type's declaring method (including promoted embedded methods and generic
// concrete types).
func extractWorkspaceInterfaceDispatch(
	ctx context.Context,
	pkgs []*packages.Package,
	concretes []workspaceConcreteType,
	rtaCoveredUIDs map[string]struct{},
	resolver *nodeResolver,
) ([]Edge, error) {
	if len(pkgs) == 0 || len(concretes) == 0 {
		return nil, nil
	}

	genericInsts := collectGenericInstantiations(pkgs)
	// Index concrete types by method name for fast lookup at each call site.
	byMethod := make(map[string][]workspaceConcreteType)
	for _, c := range concretes {
		for mName := range c.methodSet {
			byMethod[mName] = append(byMethod[mName], c)
		}
	}

	type dispatchCacheKey struct {
		iface      *types.Interface
		methodName string
	}
	targetCache := make(map[dispatchCacheKey][]resolvedConcreteTarget)

	lookupTargets := func(iface *types.Interface, methodName string) []resolvedConcreteTarget {
		key := dispatchCacheKey{iface: iface, methodName: methodName}
		if cached, ok := targetCache[key]; ok {
			return cached
		}
		candidates := byMethod[methodName]
		var targets []resolvedConcreteTarget
		seenUID := make(map[string]struct{})
		for _, c := range candidates {
			if !concreteSatisfiesInterface(c, iface, genericInsts[c.named]) {
				continue
			}
			implFn := lookupConcreteMethod(c, methodName)
			if implFn == nil {
				continue
			}
			uid, relPath, resolved := resolver.resolveFunc(c.fset, implFn)
			if !resolved {
				continue
			}
			if _, dup := seenUID[uid]; dup {
				continue
			}
			seenUID[uid] = struct{}{}
			targets = append(targets, resolvedConcreteTarget{uid: uid, path: relPath})
		}
		targetCache[key] = targets
		return targets
	}

	var edges []Edge
	for _, pkg := range pkgs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("workspace interface dispatch canceled: %w", err)
		}
		if pkg == nil || pkg.TypesInfo == nil || pkg.Fset == nil {
			continue
		}
		for _, file := range pkg.Syntax {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("workspace interface dispatch file canceled: %w", err)
			}
			if file == nil {
				continue
			}
			pos := pkg.Fset.Position(file.Pos())
			relPath, ok := resolver.toRelPath(pos.Filename)
			if !ok {
				continue
			}
			edges = append(edges, extractFileInterfaceDispatch(
				pkg.TypesInfo, pkg.Fset, resolver, file, relPath, rtaCoveredUIDs, lookupTargets,
			)...)
		}
	}
	return edges, nil
}

func extractFileInterfaceDispatch(
	info *types.Info,
	fset *token.FileSet,
	resolver *nodeResolver,
	file *ast.File,
	relPath string,
	rtaCoveredUIDs map[string]struct{},
	lookupTargets func(iface *types.Interface, methodName string) []resolvedConcreteTarget,
) []Edge {
	var edges []Edge
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			span, ok := resolver.resolveFuncDecl(fset, relPath, d)
			if !ok {
				continue
			}
			if _, covered := rtaCoveredUIDs[span.UID]; covered {
				continue
			}
			if d.Body != nil {
				edges = append(edges, extractNodeInterfaceDispatch(info, fset, span.UID, relPath, d.Body, lookupTargets)...)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR && d.Tok != token.CONST {
				continue
			}
			srcUID := fileAnchorUID(relPath)
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || isBlankInterfaceCheck(info, vs) {
					continue
				}
				for _, val := range vs.Values {
					if val != nil {
						edges = append(edges, extractNodeInterfaceDispatch(info, fset, srcUID, relPath, val, lookupTargets)...)
					}
				}
			}
		}
	}
	return edges
}

func extractNodeInterfaceDispatch(
	info *types.Info,
	fset *token.FileSet,
	sourceUID, sourcePath string,
	root ast.Node,
	lookupTargets func(iface *types.Interface, methodName string) []resolvedConcreteTarget,
) []Edge {
	var edges []Edge
	// Record every *ast.SelectorExpr that sits in direct call position so we
	// emit EdgeKindCalls once and EdgeKindReferences for non-call method values
	// and method expressions.
	callSelPos := make(map[*ast.SelectorExpr]int)
	ast.Inspect(root, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, isSel := unwrapCallFun(call.Fun).(*ast.SelectorExpr); isSel {
				callSelPos[sel] = fset.Position(call.Pos()).Line
			}
		}
		return true
	})

	ast.Inspect(root, func(n ast.Node) bool {
		selExpr, ok := n.(*ast.SelectorExpr)
		if !ok || selExpr.Sel == nil {
			return true
		}
		sel, ok := info.Selections[selExpr]
		if !ok {
			return true
		}
		if sel.Kind() != types.MethodVal && sel.Kind() != types.MethodExpr {
			return true
		}
		iface := receiverDispatchInterface(sel.Recv())
		if iface == nil || iface.NumMethods() == 0 {
			return true
		}

		edgeKind := EdgeKindReferences
		line := fset.Position(selExpr.Pos()).Line
		if callLine, isCall := callSelPos[selExpr]; isCall {
			edgeKind = EdgeKindCalls
			line = callLine
		}

		for _, target := range lookupTargets(iface, selExpr.Sel.Name) {
			edges = append(edges, Edge{
				SourceUID:  sourceUID,
				TargetUID:  target.uid,
				EdgeKind:   edgeKind,
				SourcePath: sourcePath,
				TargetPath: target.path,
				Line:       line,
			})
		}
		return true
	})

	return edges
}

func receiverDispatchInterface(recv types.Type) *types.Interface {
	if recv == nil {
		return nil
	}
	if tp, ok := types.Unalias(recv).(*types.TypeParam); ok {
		if constraint := tp.Constraint(); constraint != nil {
			if iface, isIface := constraint.Underlying().(*types.Interface); isIface {
				return iface
			}
		}
		return nil
	}
	if iface, isIface := recv.Underlying().(*types.Interface); isIface {
		return iface
	}
	return nil
}

func collectGenericInstantiations(pkgs []*packages.Package) map[*types.Named][]genericInstantiation {
	out := make(map[*types.Named][]genericInstantiation)
	seen := make(map[string]struct{})
	addType := func(t types.Type) {
		for {
			if p, ok := t.(*types.Pointer); ok {
				t = p.Elem()
				continue
			}
			break
		}
		named, ok := types.Unalias(t).(*types.Named)
		if !ok || named.TypeArgs().Len() == 0 {
			return
		}
		origin := named.Origin()
		if origin == nil {
			return
		}
		key := origin.String() + "|" + named.String()
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out[origin] = append(out[origin], genericInstantiation{
			origin: origin,
			inst:   named,
			ptr:    types.NewPointer(named),
		})
	}

	for _, pkg := range pkgs {
		if pkg == nil || pkg.TypesInfo == nil {
			continue
		}
		for _, inst := range pkg.TypesInfo.Instances {
			if inst.Type != nil {
				addType(inst.Type)
			}
		}
		for _, tv := range pkg.TypesInfo.Types {
			if tv.Type != nil {
				addType(tv.Type)
			}
		}
	}
	return out
}

func concreteSatisfiesInterface(
	c workspaceConcreteType,
	iface *types.Interface,
	insts []genericInstantiation,
) bool {
	if !hasAllMethodNames(c.methodSet, iface) {
		return false
	}
	if !c.isGeneric {
		return types.Implements(c.named, iface) || types.Implements(c.ptrType, iface)
	}
	for _, gi := range insts {
		if types.Implements(gi.inst, iface) || types.Implements(gi.ptr, iface) {
			return true
		}
	}
	// Conservative origin-method match when a generic concrete type is not
	// instantiated in the same module (missing edges are forbidden; extra
	// edges are acceptable per Arbiter Fork C.3).
	return genericOriginMatchesInterface(c, iface)
}

func genericOriginMatchesInterface(c workspaceConcreteType, iface *types.Interface) bool {
	for i := 0; i < iface.NumMethods(); i++ {
		im := iface.Method(i)
		imSig, ok := im.Type().(*types.Signature)
		if !ok {
			return false
		}
		obj, _, _ := types.LookupFieldOrMethod(c.named, true, c.pkg, im.Name())
		fn, ok := obj.(*types.Func)
		if !ok {
			return false
		}
		fnSig, ok := fn.Type().(*types.Signature)
		if !ok {
			return false
		}
		if fnSig.Params().Len() != imSig.Params().Len() ||
			fnSig.Results().Len() != imSig.Results().Len() ||
			fnSig.Variadic() != imSig.Variadic() {
			return false
		}
	}
	return true
}

func lookupConcreteMethod(c workspaceConcreteType, methodName string) *types.Func {
	obj, _, _ := types.LookupFieldOrMethod(c.named, true, c.pkg, methodName)
	if fn, ok := obj.(*types.Func); ok {
		return fn
	}
	obj, _, _ = types.LookupFieldOrMethod(c.ptrType, true, c.pkg, methodName)
	if fn, ok := obj.(*types.Func); ok {
		return fn
	}
	return nil
}
