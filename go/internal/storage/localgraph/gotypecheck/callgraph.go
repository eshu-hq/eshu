// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"fmt"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/rta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

type rtaAnalysisResult struct {
	edges           []Edge
	coveredUIDs     map[string]struct{}
	skippedUnseeded int
	abortedPhase    string
}

// extractRTACallGraphEdges runs a single combined SSA + RTA pass when the
// module contains at least one main package (Arbiter Fork C.4). Pure library
// modules skip SSA creation and build entirely.
func extractRTACallGraphEdges(
	ctx context.Context,
	pkgs []*packages.Package,
	resolver *nodeResolver,
	rootHints []RootHint,
) (rtaAnalysisResult, error) {
	result := rtaAnalysisResult{
		coveredUIDs: make(map[string]struct{}),
	}
	if len(pkgs) == 0 {
		return result, nil
	}
	if !hasMainPackage(pkgs) {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		result.abortedPhase = "ssa_create"
		return result, fmt.Errorf("rta ssa_create canceled: %w", err)
	}

	prog, ssaPkgs := ssautil.Packages(pkgs, ssa.InstantiateGenerics)
	for _, sp := range ssaPkgs {
		if err := ctx.Err(); err != nil {
			result.abortedPhase = "ssa_build"
			return result, fmt.Errorf("rta ssa_build canceled: %w", err)
		}
		if sp != nil {
			sp.Build()
		}
	}

	var mainPkgs []*ssa.Package
	for _, sp := range ssaPkgs {
		if sp != nil && sp.Pkg != nil && sp.Pkg.Name() == "main" && sp.Func("main") != nil {
			mainPkgs = append(mainPkgs, sp)
		}
	}
	if len(mainPkgs) == 0 {
		return result, nil
	}

	if err := ctx.Err(); err != nil {
		result.abortedPhase = "ssa_index"
		return result, fmt.Errorf("rta ssa_index canceled: %w", err)
	}
	ssaByUID, err := indexWorkspaceSSAFunctionsByUID(ctx, prog, ssaPkgs, resolver)
	if err != nil {
		result.abortedPhase = "ssa_index"
		return result, err
	}

	rootUIDSet := make(map[string]struct{}, len(rootHints))
	for _, r := range rootHints {
		if r.UID != "" {
			rootUIDSet[r.UID] = struct{}{}
		}
	}

	rtaRoots, allSeeded := collectCombinedRTARoots(mainPkgs, ssaByUID, rootUIDSet)
	if len(rtaRoots) == 0 || !allSeeded {
		if !allSeeded {
			result.skippedUnseeded = len(mainPkgs)
		}
		return result, nil
	}

	if err := ctx.Err(); err != nil {
		result.abortedPhase = "rta_analyze"
		return result, fmt.Errorf("rta analyze canceled: %w", err)
	}
	res := rta.Analyze(rtaRoots, true)
	if res == nil || res.CallGraph == nil {
		return result, nil
	}

	if err := ctx.Err(); err != nil {
		result.abortedPhase = "rta_edges"
		return result, fmt.Errorf("rta edges canceled: %w", err)
	}
	realRuntimeTypes := collectRealRuntimeTypes(res)
	for fn := range res.Reachable {
		if !isAnalyzableRTACaller(fn) {
			continue
		}
		if uid, _, ok := resolveSSAFunction(prog.Fset, fn, resolver); ok {
			result.coveredUIDs[uid] = struct{}{}
		}
	}

	edges, err := collectEdgesFromCallGraph(ctx, prog, res.CallGraph, resolver, realRuntimeTypes)
	if err != nil {
		result.abortedPhase = "rta_edges"
		return result, err
	}
	result.edges = edges
	return result, nil
}

func hasMainPackage(pkgs []*packages.Package) bool {
	for _, pkg := range pkgs {
		if pkg == nil || pkg.Types == nil || pkg.Name != "main" {
			continue
		}
		if obj := pkg.Types.Scope().Lookup("main"); obj != nil {
			if _, ok := obj.(*types.Func); ok {
				return true
			}
		}
	}
	return false
}

// indexWorkspaceSSAFunctionsByUID enumerates functions and methods declared in
// workspace ssaPkgs only, avoiding ssautil.AllFunctions(prog) traversal over
// hundreds of thousands of dependency functions (Arbiter Fork C.4).
func indexWorkspaceSSAFunctionsByUID(
	ctx context.Context,
	prog *ssa.Program,
	ssaPkgs []*ssa.Package,
	resolver *nodeResolver,
) (map[string][]*ssa.Function, error) {
	byUID := make(map[string][]*ssa.Function)
	seen := make(map[*ssa.Function]struct{})

	addFn := func(fn *ssa.Function) {
		if fn == nil || fn.Synthetic != "" || fn.Parent() != nil {
			return
		}
		if _, dup := seen[fn]; dup {
			return
		}
		seen[fn] = struct{}{}
		uid, _, ok := resolveSSAFunction(prog.Fset, fn, resolver)
		if !ok {
			return
		}
		byUID[uid] = append(byUID[uid], fn)
	}

	addTypeMethods := func(t types.Type) {
		if t == nil {
			return
		}
		if named, ok := t.(*types.Named); ok && named.TypeParams().Len() > 0 {
			return
		}
		for _, mset := range []*types.MethodSet{prog.MethodSets.MethodSet(t), prog.MethodSets.MethodSet(types.NewPointer(t))} {
			for i := 0; i < mset.Len(); i++ {
				if fn := prog.MethodValue(mset.At(i)); fn != nil {
					addFn(fn)
				}
			}
		}
	}

	for _, sp := range ssaPkgs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("index workspace ssa functions canceled: %w", err)
		}
		if sp == nil {
			continue
		}
		for _, member := range sp.Members {
			switch m := member.(type) {
			case *ssa.Function:
				addFn(m)
			case *ssa.Type:
				addTypeMethods(m.Type())
			}
		}
	}
	return byUID, nil
}

func collectCombinedRTARoots(
	mainPkgs []*ssa.Package,
	ssaByUID map[string][]*ssa.Function,
	rootUIDSet map[string]struct{},
) ([]*ssa.Function, bool) {
	seen := make(map[*ssa.Function]struct{})
	var roots []*ssa.Function
	add := func(fn *ssa.Function) {
		if fn == nil {
			return
		}
		if _, dup := seen[fn]; dup {
			return
		}
		seen[fn] = struct{}{}
		roots = append(roots, fn)
	}

	for _, mainPkg := range mainPkgs {
		add(mainPkg.Func("main"))
		add(mainPkg.Func("init"))
	}

	allSeeded := true
	for uid := range rootUIDSet {
		fns := ssaByUID[uid]
		if len(fns) == 0 {
			allSeeded = false
			continue
		}
		for _, fn := range fns {
			add(fn)
		}
	}
	return roots, allSeeded
}

// collectRealRuntimeTypes identifies concrete types converted to interfaces in
// reachable RTA code excluding pure blank-var nil assertions (`var _ I = (*T)(nil)`).
func collectRealRuntimeTypes(res *rta.Result) map[string]struct{} {
	realTypes := make(map[string]struct{})
	for fn := range res.Reachable {
		if fn == nil {
			continue
		}
		for _, block := range fn.Blocks {
			for _, instr := range block.Instrs {
				mi, ok := instr.(*ssa.MakeInterface)
				if !ok || isBlankNilMakeInterface(mi) {
					continue
				}
				recordRuntimeType(realTypes, mi.X.Type())
			}
		}
	}
	return realTypes
}

func isBlankNilMakeInterface(mi *ssa.MakeInterface) bool {
	if mi == nil {
		return false
	}
	refs := mi.Referrers()
	if refs != nil && len(*refs) > 0 {
		return false
	}
	c, ok := mi.X.(*ssa.Const)
	return ok && c.IsNil()
}

func recordRuntimeType(set map[string]struct{}, t types.Type) {
	if t == nil {
		return
	}
	set[t.String()] = struct{}{}
	if ptr, ok := t.(*types.Pointer); ok {
		set[ptr.Elem().String()] = struct{}{}
	} else {
		set[types.NewPointer(t).String()] = struct{}{}
	}
}

type resolvedSSAFunc struct {
	uid     string
	relPath string
	ok      bool
}

func resolveSSAFunctionCached(
	cache map[*ssa.Function]resolvedSSAFunc,
	fset *token.FileSet,
	fn *ssa.Function,
	resolver *nodeResolver,
) (uid, relPath string, ok bool) {
	if fn == nil {
		return "", "", false
	}
	if cached, hit := cache[fn]; hit {
		return cached.uid, cached.relPath, cached.ok
	}
	uid, relPath, ok = resolveSSAFunction(fset, fn, resolver)
	cache[fn] = resolvedSSAFunc{uid: uid, relPath: relPath, ok: ok}
	return uid, relPath, ok
}

func isAnalyzableRTACaller(fn *ssa.Function) bool {
	if fn == nil {
		return false
	}
	return fn.Synthetic == "" || fn.Synthetic == "package initializer" || fn.Origin() != nil
}

func collectEdgesFromCallGraph(
	ctx context.Context,
	prog *ssa.Program,
	cg *callgraph.Graph,
	resolver *nodeResolver,
	realRuntimeTypes map[string]struct{},
) ([]Edge, error) {
	fnCache := make(map[*ssa.Function]resolvedSSAFunc, len(cg.Nodes))
	seen := make(map[Edge]struct{})
	var edges []Edge
	for callerFn, node := range cg.Nodes {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("collect callgraph edges canceled: %w", err)
		}
		if callerFn == nil || node == nil || len(node.Out) == 0 {
			continue
		}
		if !isAnalyzableRTACaller(callerFn) {
			continue
		}
		// Resolve non-initializer caller ONCE before scanning node.Out: skips
		// 100% of stdlib and third-party dependency callers in O(1).
		isPkgInit := callerFn.Synthetic == "package initializer"
		var callerUID, callerPath string
		if !isPkgInit {
			var ok bool
			callerUID, callerPath, ok = resolveSSAFunctionCached(fnCache, prog.Fset, callerFn, resolver)
			if !ok {
				continue
			}
		}
		for idx, outEdge := range node.Out {
			if idx&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("collect callgraph out-edges canceled: %w", err)
				}
			}
			if outEdge == nil || outEdge.Callee == nil || outEdge.Callee.Func == nil {
				continue
			}
			site := outEdge.Site
			targets := unwrapCalleeTargets(outEdge.Callee, 0)
			for _, calleeFn := range targets {
				edge, ok := buildCallGraphEdgeCached(
					fnCache, prog.Fset, callerFn, isPkgInit, callerUID, callerPath, site, calleeFn, resolver, realRuntimeTypes,
				)
				if !ok {
					continue
				}
				if _, dup := seen[edge]; dup {
					continue
				}
				seen[edge] = struct{}{}
				edges = append(edges, edge)
			}
		}
	}
	return edges, nil
}

func unwrapCalleeTargets(node *callgraph.Node, depth int) []*ssa.Function {
	if node == nil || node.Func == nil || depth > 2 {
		return nil
	}
	fn := node.Func
	if fn.Synthetic == "" || fn.Origin() != nil {
		return []*ssa.Function{fn}
	}
	var out []*ssa.Function
	for _, e := range node.Out {
		if e != nil && e.Callee != nil {
			out = append(out, unwrapCalleeTargets(e.Callee, depth+1)...)
		}
	}
	return out
}

func buildCallGraphEdgeCached(
	fnCache map[*ssa.Function]resolvedSSAFunc,
	fset *token.FileSet,
	callerFn *ssa.Function,
	isPkgInit bool,
	callerUID, callerPath string,
	site ssa.CallInstruction,
	calleeFn *ssa.Function,
	resolver *nodeResolver,
	realRuntimeTypes map[string]struct{},
) (Edge, bool) {
	if calleeFn == nil {
		return Edge{}, false
	}
	isDynamicInvoke := site != nil && site.Common() != nil && site.Common().IsInvoke()
	if isDynamicInvoke && realRuntimeTypes != nil {
		if recvType := ssaMethodRecvType(calleeFn); recvType != nil {
			if _, alive := realRuntimeTypes[recvType.String()]; !alive {
				return Edge{}, false
			}
		}
	}

	targetUID, targetPath, ok := resolveSSAFunctionCached(fnCache, fset, calleeFn, resolver)
	if !ok {
		return Edge{}, false
	}

	siteLine := 0
	siteRelPath := ""
	if site != nil && site.Pos().IsValid() {
		p := fset.Position(site.Pos())
		siteLine = p.Line
		if isPkgInit {
			if rel, inWS := resolver.toRelPath(p.Filename); inWS {
				siteRelPath = rel
			}
		}
	}

	sourceUID, sourcePath := callerUID, callerPath
	if isPkgInit {
		if siteRelPath == "" {
			return Edge{}, false
		}
		sourceUID = fileAnchorUID(siteRelPath)
		sourcePath = siteRelPath
	}

	// Skip synthetic self-loops created when a function calls its own local anonymous closure.
	if calleeFn.Parent() != nil && sourceUID == targetUID {
		return Edge{}, false
	}
	if siteLine == 0 && callerFn.Pos().IsValid() {
		siteLine = fset.Position(callerFn.Pos()).Line
	}

	return Edge{
		SourceUID:  sourceUID,
		TargetUID:  targetUID,
		EdgeKind:   EdgeKindCalls,
		SourcePath: sourcePath,
		TargetPath: targetPath,
		Line:       siteLine,
	}, true
}

func resolveSSAFunction(fset *token.FileSet, fn *ssa.Function, resolver *nodeResolver) (uid, relPath string, ok bool) {
	if fn == nil {
		return "", "", false
	}
	for fn.Parent() != nil {
		fn = fn.Parent()
	}
	if fn.Origin() != nil {
		fn = fn.Origin()
	}
	if obj, isFn := fn.Object().(*types.Func); isFn {
		return resolver.resolveFunc(fset, obj)
	}
	return "", "", false
}

func ssaMethodRecvType(fn *ssa.Function) types.Type {
	if fn == nil {
		return nil
	}
	if fn.Signature != nil && fn.Signature.Recv() != nil {
		return fn.Signature.Recv().Type()
	}
	return nil
}
