// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"go/token"
	"go/types"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/callgraph/rta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// extractCallGraphEdges runs hybrid SSA + RTA (for main binaries when all
// discovered roots seed cleanly) + CHA (for library packages and any unreached
// or unseeded dynamic dispatch) and returns workspace CALLS edges.
func extractCallGraphEdges(
	pkgs []*packages.Package,
	resolver *nodeResolver,
	rootHints []RootHint,
) []Edge {
	if len(pkgs) == 0 {
		return nil
	}

	prog, ssaPkgs := ssautil.Packages(pkgs, ssa.InstantiateGenerics)
	prog.Build()

	ssaByUID := indexSSAFunctionsByUID(prog, resolver)
	rootUIDSet := make(map[string]struct{}, len(rootHints))
	for _, r := range rootHints {
		if r.UID != "" {
			rootUIDSet[r.UID] = struct{}{}
		}
	}

	var mainPkgs []*ssa.Package
	for _, sp := range ssaPkgs {
		if sp != nil && sp.Pkg != nil && sp.Pkg.Name() == "main" && sp.Func("main") != nil {
			mainPkgs = append(mainPkgs, sp)
		}
	}

	var edges []Edge
	rtaCoveredFuncs := make(map[*ssa.Function]struct{})

	for _, mainPkg := range mainPkgs {
		rtaRoots, allSeeded := collectRTARoots(mainPkg, ssaByUID, rootUIDSet)
		if len(rtaRoots) == 0 || !allSeeded {
			continue
		}
		res := rta.Analyze(rtaRoots, true)
		if res == nil || res.CallGraph == nil {
			continue
		}
		realRuntimeTypes := collectRealRuntimeTypes(res)
		for fn := range res.Reachable {
			rtaCoveredFuncs[fn] = struct{}{}
		}
		edges = append(edges, collectEdgesFromCallGraph(prog, res.CallGraph, resolver, nil, realRuntimeTypes)...)
	}

	// Run CHA for library packages, unseeded main binaries, and any functions
	// outside RTA's reachable main graph (skipping functions already precisely
	// analyzed by RTA).
	chaGraph := cha.CallGraph(prog)
	if chaGraph != nil {
		edges = append(edges, collectEdgesFromCallGraph(prog, chaGraph, resolver, rtaCoveredFuncs, nil)...)
	}

	return edges
}

func indexSSAFunctionsByUID(prog *ssa.Program, resolver *nodeResolver) map[string][]*ssa.Function {
	byUID := make(map[string][]*ssa.Function)
	for fn := range ssautil.AllFunctions(prog) {
		if fn == nil || fn.Synthetic != "" || fn.Parent() != nil {
			continue
		}
		uid, _, ok := resolveSSAFunction(prog.Fset, fn, resolver)
		if !ok {
			continue
		}
		byUID[uid] = append(byUID[uid], fn)
	}
	return byUID
}

func collectRTARoots(
	mainPkg *ssa.Package,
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

	add(mainPkg.Func("main"))
	add(mainPkg.Func("init"))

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

func collectEdgesFromCallGraph(
	prog *ssa.Program,
	cg *callgraph.Graph,
	resolver *nodeResolver,
	skipCallers map[*ssa.Function]struct{},
	realRuntimeTypes map[string]struct{},
) []Edge {
	var edges []Edge
	for callerFn, node := range cg.Nodes {
		if callerFn == nil || node == nil {
			continue
		}
		if _, skip := skipCallers[callerFn]; skip {
			continue
		}
		if callerFn.Synthetic != "" && callerFn.Synthetic != "package initializer" {
			continue
		}
		for _, outEdge := range node.Out {
			if outEdge == nil || outEdge.Callee == nil || outEdge.Callee.Func == nil {
				continue
			}
			site := outEdge.Site
			targets := unwrapCalleeTargets(outEdge.Callee, 0)
			for _, calleeFn := range targets {
				edge, ok := buildCallGraphEdge(prog.Fset, callerFn, site, calleeFn, resolver, realRuntimeTypes)
				if ok {
					edges = append(edges, edge)
				}
			}
		}
	}
	return edges
}

func unwrapCalleeTargets(node *callgraph.Node, depth int) []*ssa.Function {
	if node == nil || node.Func == nil || depth > 2 {
		return nil
	}
	fn := node.Func
	if fn.Synthetic == "" {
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

func buildCallGraphEdge(
	fset *token.FileSet,
	callerFn *ssa.Function,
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

	targetUID, targetPath, ok := resolveSSAFunction(fset, calleeFn, resolver)
	if !ok {
		return Edge{}, false
	}

	siteLine := 0
	siteRelPath := ""
	if site != nil && site.Pos().IsValid() {
		p := fset.Position(site.Pos())
		siteLine = p.Line
		if rel, inWS := resolver.toRelPath(p.Filename); inWS {
			siteRelPath = rel
		}
	}

	var sourceUID, sourcePath string
	if callerFn.Synthetic == "package initializer" {
		if siteRelPath == "" {
			return Edge{}, false
		}
		sourceUID = fileAnchorUID(siteRelPath)
		sourcePath = siteRelPath
	} else {
		var resolved bool
		sourceUID, sourcePath, resolved = resolveSSAFunction(fset, callerFn, resolver)
		if !resolved {
			return Edge{}, false
		}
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
