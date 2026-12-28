// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import "strings"

type candidateNode struct {
	UID        string
	Path       string
	Name       string
	Kind       string
	Language   string
	Exported   bool
	Signature  string
	Receiver   string
	ModulePath string
}

type fileResolveMeta struct {
	Path       string
	Language   string
	Extractor  string
	ModulePath string
}

type indexedFileEntry struct {
	Path       string
	ModulePath string
	Language   string
}

type lexImportCacheKey struct {
	Language string
	NormImp  string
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
	indexedModules   map[string]map[string]struct{} // modulePath -> language set
	indexedFiles     map[string]indexedFileEntry    // relPath -> {Path, ModulePath, Language}
	filesNoExt       map[string][]indexedFileEntry  // relPath without ext -> file entries
	modBySuffix      map[string][]string            // suffix -> unique matching indexed modules
	fileModBySuffix  map[string][]indexedFileEntry  // file no-ext suffix -> matching file entries
	goImportCache    map[string]string              // impPath -> matched module ("" = miss)
	lexImportCache   map[lexImportCacheKey]string   // (srcLang, normImp) -> matched module ("" = miss)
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

	cands := filterCandidatesForEdgeKind(
		filterCandidatesByLanguage(rctx.candidatesByName[ref.TargetName], meta.Language),
		ref.EdgeKind,
	)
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
	if isStdlibQualifier(meta.Language, qualifier) {
		return candidateNode{}, "", false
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
	if ref.EdgeKind == EdgeKindCalls && (meta.Extractor == ExtractorGoAST || isExplicitReceiverLanguage(meta.Language)) {
		filtered = filterOutMethods(filtered)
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
	if ref.EdgeKind == EdgeKindCalls && isImplicitThisLanguage(meta.Language) {
		filtered = filterOutMethods(filtered)
		if len(filtered) == 0 {
			return candidateNode{}, "", false
		}
	}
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
		if meta.Extractor == ExtractorGoAST {
			if c.ModulePath != meta.ModulePath && !c.Exported {
				continue
			}
		} else if c.Path != meta.Path && !c.Exported {
			continue
		}
		repoCands = append(repoCands, c)
	}
	if len(repoCands) == 1 {
		return repoCands[0], ResolutionRepoUniqueName, true
	}
	return candidateNode{}, "", false
}

func languagesCompatible(srcLang, dstLang string) bool {
	if srcLang == "" || dstLang == "" {
		return false
	}
	if srcLang == dstLang {
		return true
	}
	switch srcLang {
	case "javascript":
		return dstLang == "typescript"
	case "typescript":
		return dstLang == "javascript"
	case "java":
		return dstLang == "kotlin"
	case "kotlin":
		return dstLang == "java"
	case "c":
		return dstLang == "cpp"
	case "cpp":
		return dstLang == "c"
	default:
		return false
	}
}

func filterCandidatesByLanguage(cands []candidateNode, srcLang string) []candidateNode {
	if len(cands) == 0 {
		return nil
	}
	out := make([]candidateNode, 0, len(cands))
	for _, c := range cands {
		if languagesCompatible(srcLang, c.Language) {
			out = append(out, c)
		}
	}
	return out
}

func filterOutMethods(cands []candidateNode) []candidateNode {
	out := make([]candidateNode, 0, len(cands))
	for _, c := range cands {
		if c.Kind != "method" {
			out = append(out, c)
		}
	}
	return out
}

func isExplicitReceiverLanguage(lang string) bool {
	switch lang {
	case "go", "php", "python", "javascript", "typescript", "rust":
		return true
	default:
		return false
	}
}

func isImplicitThisLanguage(lang string) bool {
	switch lang {
	case "java", "kotlin", "csharp", "cpp", "swift", "ruby":
		return true
	default:
		return false
	}
}

func isStdlibQualifier(lang, qualifier string) bool {
	switch lang {
	case "cpp", "c":
		return qualifier == "std"
	case "java", "kotlin":
		switch qualifier {
		case "Assert", "Map", "List", "Set", "Math", "System",
			"Collections", "Arrays", "Objects", "Optional", "Stream",
			"String", "Integer", "Long", "Double", "Boolean",
			"Files", "Paths", "Collectors":
			return true
		}
	case "python":
		switch qualifier {
		case "dict", "list", "set", "str", "tuple",
			"int", "float", "bool", "bytes", "object", "builtins":
			return true
		}
	case "javascript", "typescript":
		switch qualifier {
		case "Object", "Array", "Math", "JSON", "Promise",
			"Number", "String", "Date", "Reflect", "console",
			"Map", "Set", "Symbol", "Error", "RegExp":
			return true
		}
	case "csharp":
		switch qualifier {
		case "Console", "Math", "Enumerable", "String", "Task",
			"File", "Path", "Directory", "Convert", "Guid", "DateTime", "Assert":
			return true
		}
	case "php":
		switch qualifier {
		case "PDO", "DateTime", "DateTimeImmutable", "Closure",
			"Exception", "RuntimeException", "InvalidArgumentException":
			return true
		}
	case "rust":
		switch qualifier {
		case "std", "core", "alloc", "Vec", "Option", "Result",
			"String", "HashMap", "HashSet", "BTreeMap", "BTreeSet",
			"Box", "Arc", "Rc":
			return true
		}
	}
	return false
}

func isPythonPropertyGetter(c candidateNode) bool {
	if c.Language != "python" || c.Signature == "" {
		return false
	}
	idx := strings.Index(c.Signature, "def ")
	if idx <= 0 {
		return false
	}
	for _, tok := range strings.Fields(c.Signature[:idx]) {
		if !strings.HasPrefix(tok, "@") {
			continue
		}
		dec := strings.TrimPrefix(tok, "@")
		if paren := strings.IndexByte(dec, '('); paren >= 0 {
			dec = dec[:paren]
		}
		switch dec {
		case "property", "builtins.property", "cached_property", "functools.cached_property":
			return true
		}
	}
	return false
}

func filterCandidatesForEdgeKind(cands []candidateNode, edgeKind string) []candidateNode {
	if len(cands) == 0 {
		return nil
	}
	switch edgeKind {
	case EdgeKindCalls:
		out := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind != "function" && c.Kind != "method" && c.Kind != "class" {
				continue
			}
			if isPythonPropertyGetter(c) {
				continue
			}
			out = append(out, c)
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
