// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

type candidateNode struct {
	UID        string
	Path       string
	Name       string
	Kind       string
	Exported   bool
	Receiver   string
	ModulePath string
}

type fileResolveMeta struct {
	Path       string
	Extractor  string
	ModulePath string
}

type resolvedEdge struct {
	SourceUID        string
	TargetUID        string
	EdgeKind         string
	SourcePath       string
	Line             int
	ResolutionMethod string
}

type resolveContext struct {
	candidatesByName map[string][]candidateNode
	indexedModules   map[string]struct{}
	indexedFiles     map[string]string   // relPath -> modulePath
	filesNoExt       map[string]string   // relPath without ext -> modulePath
	modBySuffix      map[string][]string // suffix -> matching indexed modules (capped at 2)
	fileModBySuffix  map[string][]string // file no-ext suffix -> matching module paths (capped at 2)
	goImportCache    map[string]string   // impPath -> matched module ("" = miss)
	lexImportCache   map[string]string   // normImp -> matched module ("" = miss)
}

func resolveFileRawRefs(
	meta fileResolveMeta,
	refs []extractedRawRef,
	rctx resolveContext,
) []resolvedEdge {
	fileImports := make(map[string][]string)
	for _, ref := range refs {
		if ref.EdgeKind == EdgeKindImports && ref.Qualifier != "" && ref.Qualifier != "_" {
			fileImports[ref.Qualifier] = appendUniqueString(fileImports[ref.Qualifier], ref.TargetName)
		}
	}

	type edgeKey struct {
		sourceUID string
		targetUID string
		edgeKind  string
		line      int
	}
	seen := make(map[edgeKey]struct{}, len(refs))
	edges := make([]resolvedEdge, 0, len(refs))

	for _, ref := range refs {
		edge, ok := resolveSingleRef(meta, ref, fileImports, rctx)
		if !ok {
			continue
		}
		k := edgeKey{
			sourceUID: edge.SourceUID,
			targetUID: edge.TargetUID,
			edgeKind:  edge.EdgeKind,
			line:      edge.Line,
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		edges = append(edges, edge)
	}
	return edges
}

func resolveSingleRef(
	meta fileResolveMeta,
	ref extractedRawRef,
	fileImports map[string][]string,
	rctx resolveContext,
) (resolvedEdge, bool) {
	if ref.EdgeKind == EdgeKindImports {
		targetMod, ok := matchImportToModule(meta, ref.TargetName, rctx)
		if !ok {
			return resolvedEdge{}, false
		}
		return resolvedEdge{
			SourceUID:        ref.SourceUID,
			TargetUID:        moduleNodeUID(targetMod),
			EdgeKind:         EdgeKindImports,
			SourcePath:       ref.SourcePath,
			Line:             ref.Line,
			ResolutionMethod: ResolutionImportBinding,
		}, true
	}

	cands := filterCandidatesForEdgeKind(rctx.candidatesByName[ref.TargetName], ref.EdgeKind)
	if len(cands) == 0 {
		return resolvedEdge{}, false
	}

	var target candidateNode
	var method string
	var ok bool

	switch {
	case ref.Qualifier == "*":
		target, method, ok = resolveMethodOnUnknownReceiver(meta, cands)
	case ref.Qualifier != "":
		if impPaths, isImp := fileImports[ref.Qualifier]; isImp {
			target, method, ok = resolveByImportBinding(meta, cands, impPaths, true, rctx)
		} else {
			target, method, ok = resolveQualifiedMember(meta, ref.Qualifier, cands)
		}
	default:
		target, method, ok = resolveUnqualified(meta, ref, cands, fileImports, rctx)
	}
	if !ok {
		return resolvedEdge{}, false
	}

	return resolvedEdge{
		SourceUID:        ref.SourceUID,
		TargetUID:        target.UID,
		EdgeKind:         ref.EdgeKind,
		SourcePath:       ref.SourcePath,
		Line:             ref.Line,
		ResolutionMethod: method,
	}, true
}

func resolveByImportBinding(
	meta fileResolveMeta,
	cands []candidateNode,
	impPaths []string,
	packageQualified bool,
	rctx resolveContext,
) (candidateNode, string, bool) {
	var matched []candidateNode
	for _, c := range cands {
		if packageQualified && meta.Extractor == ExtractorGoAST {
			if !c.Exported || c.Kind == "method" {
				continue
			}
		}
		if candidateMatchesAnyImport(meta, c, impPaths, rctx) {
			matched = append(matched, c)
		}
	}
	if len(matched) == 1 {
		return matched[0], ResolutionImportBinding, true
	}
	return candidateNode{}, "", false
}

func resolveQualifiedMember(
	meta fileResolveMeta,
	qualifier string,
	cands []candidateNode,
) (candidateNode, string, bool) {
	var recvMatches []candidateNode
	for _, c := range cands {
		if c.Receiver == qualifier {
			recvMatches = append(recvMatches, c)
		}
	}
	if len(recvMatches) > 0 {
		return resolveTiered(meta, recvMatches, false)
	}
	return resolveMethodOnUnknownReceiver(meta, cands)
}

func resolveMethodOnUnknownReceiver(
	meta fileResolveMeta,
	cands []candidateNode,
) (candidateNode, string, bool) {
	var methods []candidateNode
	for _, c := range cands {
		if c.Kind == "method" {
			methods = append(methods, c)
		}
	}
	if len(methods) == 0 {
		if meta.Extractor == ExtractorGoAST {
			return candidateNode{}, "", false
		}
		return resolveTiered(meta, cands, false)
	}
	return resolveTiered(meta, methods, false)
}

func resolveUnqualified(
	meta fileResolveMeta,
	ref extractedRawRef,
	cands []candidateNode,
	fileImports map[string][]string,
	rctx resolveContext,
) (candidateNode, string, bool) {
	filtered := cands
	if meta.Extractor == ExtractorGoAST && ref.EdgeKind == EdgeKindCalls {
		nonMethods := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind != "method" {
				nonMethods = append(nonMethods, c)
			}
		}
		filtered = nonMethods
	}
	if len(filtered) == 0 {
		return candidateNode{}, "", false
	}

	// Tier 1: same_file.
	sameFile := filterByPath(filtered, meta.Path)
	if len(sameFile) == 1 {
		return sameFile[0], ResolutionSameFile, true
	}
	if len(sameFile) > 1 {
		return candidateNode{}, "", false
	}

	// Tier 2: explicit named import (JS/TS/Python) or Go dot import.
	if impPaths := fileImports[ref.TargetName]; len(impPaths) > 0 {
		if target, method, ok := resolveByImportBinding(meta, filtered, impPaths, false, rctx); ok {
			return target, method, true
		}
		return candidateNode{}, "", false
	}
	if dotImports := fileImports["."]; len(dotImports) > 0 {
		if target, method, ok := resolveByImportBinding(meta, filtered, dotImports, true, rctx); ok {
			return target, method, true
		}
	}

	// Tier 3 (Go AST only) and Tier 4 (repo_unique_name).
	return resolveScopeAndRepo(meta, filtered)
}

func resolveTiered(
	meta fileResolveMeta,
	cands []candidateNode,
	_ bool,
) (candidateNode, string, bool) {
	sameFile := filterByPath(cands, meta.Path)
	if len(sameFile) == 1 {
		return sameFile[0], ResolutionSameFile, true
	}
	if len(sameFile) > 1 {
		return candidateNode{}, "", false
	}
	return resolveScopeAndRepo(meta, cands)
}

func resolveScopeAndRepo(
	meta fileResolveMeta,
	cands []candidateNode,
) (candidateNode, string, bool) {
	if meta.Extractor == ExtractorGoAST {
		sameScope := filterByModule(cands, meta.ModulePath)
		if len(sameScope) == 1 {
			return sameScope[0], ResolutionScopeUniqueName, true
		}
		if len(sameScope) > 1 {
			return candidateNode{}, "", false
		}
	}

	var repoCands []candidateNode
	for _, c := range cands {
		if meta.Extractor == ExtractorGoAST && c.ModulePath != meta.ModulePath && !c.Exported {
			continue
		}
		repoCands = append(repoCands, c)
	}
	if len(repoCands) == 1 {
		return repoCands[0], ResolutionRepoUniqueName, true
	}
	return candidateNode{}, "", false
}

func filterCandidatesForEdgeKind(cands []candidateNode, edgeKind string) []candidateNode {
	if len(cands) == 0 {
		return nil
	}
	switch edgeKind {
	case EdgeKindCalls:
		out := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind == "function" || c.Kind == "method" || c.Kind == "class" {
				out = append(out, c)
			}
		}
		return out
	case EdgeKindInherits:
		out := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind == "struct" || c.Kind == "interface" || c.Kind == "class" || c.Kind == "type" {
				out = append(out, c)
			}
		}
		return out
	default:
		return cands
	}
}

func filterByPath(cands []candidateNode, relPath string) []candidateNode {
	var out []candidateNode
	for _, c := range cands {
		if c.Path == relPath {
			out = append(out, c)
		}
	}
	return out
}

func filterByModule(cands []candidateNode, modulePath string) []candidateNode {
	var out []candidateNode
	for _, c := range cands {
		if c.ModulePath == modulePath {
			out = append(out, c)
		}
	}
	return out
}

func appendUniqueString(slice []string, value string) []string {
	for _, existing := range slice {
		if existing == value {
			return slice
		}
	}
	return append(slice, value)
}
