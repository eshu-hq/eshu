// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"sort"
	"strings"
)

// Evaluate runs two-pass reachability over snapshot for opts.ScopePrefix,
// separates production-live, test-only-consumed, and dead callables, applies
// deterministic ordering and response bounds, and runs CertifyScope last so
// any truncation downgrades Truth.Level from exact to derived.
func Evaluate(snapshot Snapshot, opts Options) Report {
	scopePrefix := normalizeRelPath(opts.ScopePrefix)

	fileByPath := make(map[string]FileRecord, len(snapshot.Files))
	for _, f := range snapshot.Files {
		f.Path = normalizeRelPath(f.Path)
		if f.Path != "" {
			fileByPath[f.Path] = f
		}
	}

	nodeByUID := make(map[string]NodeRecord, len(snapshot.Nodes))
	for _, n := range snapshot.Nodes {
		n.Path = normalizeRelPath(n.Path)
		if n.UID != "" {
			nodeByUID[n.UID] = n
		}
	}

	roots := ClassifyGoRoots(snapshot, opts)
	prodRootsByUID, testSeedPaths, generatedUIDs := partitionRoots(roots)

	adj, revAdj, prodSeeds := buildReachabilityGraph(
		snapshot.Edges,
		scopePrefix,
		fileByPath,
		nodeByUID,
		prodRootsByUID,
		testSeedPaths,
	)

	prodReachable := bfsReachable(prodSeeds, adj)
	testSeeds := make([]string, 0, len(testSeedPaths))
	for uid := range testSeedPaths {
		testSeeds = append(testSeeds, uid)
	}
	testReachable := bfsReachable(testSeeds, adj)

	candidates := collectScopedCandidates(snapshot.Nodes, scopePrefix, opts, fileByPath, generatedUIDs)
	truncated := false
	if opts.CandidateScanCap > 0 && len(candidates) > opts.CandidateScanCap {
		candidates = candidates[:opts.CandidateScanCap]
		truncated = true
	}

	dead, testOnly, suppressed := classifyCandidates(
		candidates,
		prodReachable,
		testReachable,
		prodRootsByUID,
		revAdj,
		testSeedPaths,
		nodeByUID,
		fileByPath,
	)

	totalDead := len(dead)
	totalTestOnly := len(testOnly)

	dead, testOnly, suppressed, pageTruncated, suppressedTruncated := applyBounds(dead, testOnly, suppressed, opts)
	if pageTruncated {
		truncated = true
	}

	rootCats, frameworks := summarizeRootsAndFrameworks(roots, suppressed, scopePrefix, opts, fileByPath, len(testOnly) > 0)

	cert := CertifyScope(snapshot, opts, truncated)
	report := Report{
		Store:               StoreSQLite,
		ScopePrefix:         scopePrefix,
		Truth:               cert.Truth,
		Dead:                dead,
		TestOnlyConsumers:   testOnly,
		Suppressed:          suppressed,
		Truncated:           truncated,
		SuppressedTruncated: suppressedTruncated,
		TotalDead:           totalDead,
		TotalTestOnly:       totalTestOnly,
		Analysis: Analysis{
			ExactnessCertified:    cert.Exact,
			RootCategoriesUsed:    rootCats,
			FrameworksRecognized:  frameworks,
			ModeledFrameworks:     ModeledGoFrameworks(),
			ObservedBlockers:      cert.ObservedBlockers,
			TestsExcluded:         !opts.IncludeTests,
			GeneratedCodeExcluded: !opts.IncludeGenerated,
			Coverage:              cert.Coverage,
		},
	}

	if opts.MaxBytes > 0 {
		report = enforceMaxBytesBudget(report, snapshot, opts)
	}
	return report
}

func partitionRoots(
	roots []SymbolRootRecord,
) (map[string][]SymbolRootRecord, map[string]string, map[string]bool) {
	prodRootsByUID := make(map[string][]SymbolRootRecord)
	testSeedPaths := make(map[string]string)
	generatedUIDs := make(map[string]bool)

	for _, r := range roots {
		switch r.Category {
		case RootCategoryTestRoots:
			testSeedPaths[r.UID] = r.Path
		case RootCategoryGeneratedAndToolOwned:
			generatedUIDs[r.UID] = true
		default:
			prodRootsByUID[r.UID] = append(prodRootsByUID[r.UID], r)
		}
	}
	return prodRootsByUID, testSeedPaths, generatedUIDs
}

func classifyCandidates(
	candidates []NodeRecord,
	prodReachable map[string]bool,
	testReachable map[string]bool,
	prodRootsByUID map[string][]SymbolRootRecord,
	revAdj map[string][]string,
	testSeedPaths map[string]string,
	nodeByUID map[string]NodeRecord,
	fileByPath map[string]FileRecord,
) ([]Candidate, []Candidate, []SuppressedSymbol) {
	dead := []Candidate{}
	testOnly := []Candidate{}
	suppressed := []SuppressedSymbol{}

	for _, n := range candidates {
		if prodReachable[n.UID] {
			if nodeRoots := prodRootsByUID[n.UID]; len(nodeRoots) > 0 {
				primary := pickPrimaryRoot(nodeRoots)
				suppressed = append(suppressed, SuppressedSymbol{
					UID:          n.UID,
					Path:         n.Path,
					Name:         n.Name,
					Kind:         n.Kind,
					RootCategory: primary.Category,
					RootKind:     primary.Kind,
					Framework:    primary.Framework,
					StartLine:    n.StartLine,
				})
			}
			continue
		}

		if testReachable[n.UID] {
			consumerPaths := collectTestConsumerPaths(n.UID, revAdj, testSeedPaths, nodeByUID, fileByPath)
			testOnly = append(testOnly, Candidate{
				UID:               n.UID,
				Path:              n.Path,
				Name:              n.Name,
				Qualified:         n.Qualified,
				Kind:              n.Kind,
				Language:          n.Language,
				Receiver:          n.Receiver,
				StartLine:         n.StartLine,
				EndLine:           n.EndLine,
				Exported:          n.Exported,
				Classification:    ClassificationTestOnly,
				TestOnlyConsumers: true,
				TestConsumerPaths: consumerPaths,
			})
			continue
		}

		dead = append(dead, Candidate{
			UID:            n.UID,
			Path:           n.Path,
			Name:           n.Name,
			Qualified:      n.Qualified,
			Kind:           n.Kind,
			Language:       n.Language,
			Receiver:       n.Receiver,
			StartLine:      n.StartLine,
			EndLine:        n.EndLine,
			Exported:       n.Exported,
			Classification: ClassificationUnused,
		})
	}
	return dead, testOnly, suppressed
}

func buildReachabilityGraph(
	edges []EdgeRecord,
	scopePrefix string,
	fileByPath map[string]FileRecord,
	nodeByUID map[string]NodeRecord,
	prodRootsByUID map[string][]SymbolRootRecord,
	testSeedPaths map[string]string,
) (map[string][]string, map[string][]string, []string) {
	adj := make(map[string][]string)
	revAdj := make(map[string][]string)

	prodSeedSet := make(map[string]struct{}, len(prodRootsByUID))
	for uid := range prodRootsByUID {
		prodSeedSet[uid] = struct{}{}
	}

	for _, e := range edges {
		if e.EdgeKind != EdgeKindCalls && e.EdgeKind != EdgeKindReferences {
			continue
		}
		if e.SourceUID == "" || e.TargetUID == "" {
			continue
		}

		adj[e.SourceUID] = append(adj[e.SourceUID], e.TargetUID)
		revAdj[e.TargetUID] = append(revAdj[e.TargetUID], e.SourceUID)

		if strings.HasPrefix(e.SourceUID, "file:") {
			initPath := normalizeRelPath(strings.TrimPrefix(e.SourceUID, "file:"))
			if initPath == "" {
				initPath = normalizeRelPath(e.SourcePath)
			}
			if isTestPath(initPath, fileByPath) {
				testSeedPaths[e.SourceUID] = initPath
			} else {
				prodSeedSet[e.SourceUID] = struct{}{}
			}
		}

		if scopePrefix != "" {
			srcPath := edgeSourcePath(e, nodeByUID)
			if srcPath != "" && !pathInScope(srcPath, scopePrefix) && !isTestPath(srcPath, fileByPath) {
				if targetNode, ok := nodeByUID[e.TargetUID]; ok && pathInScope(targetNode.Path, scopePrefix) {
					prodSeedSet[e.TargetUID] = struct{}{}
				}
			}
		}
	}

	prodSeeds := make([]string, 0, len(prodSeedSet))
	for uid := range prodSeedSet {
		prodSeeds = append(prodSeeds, uid)
	}
	return adj, revAdj, prodSeeds
}

func edgeSourcePath(e EdgeRecord, nodeByUID map[string]NodeRecord) string {
	if p := normalizeRelPath(e.SourcePath); p != "" {
		return p
	}
	if strings.HasPrefix(e.SourceUID, "file:") {
		return normalizeRelPath(strings.TrimPrefix(e.SourceUID, "file:"))
	}
	if n, ok := nodeByUID[e.SourceUID]; ok {
		return n.Path
	}
	return ""
}

func bfsReachable(seeds []string, adj map[string][]string) map[string]bool {
	visited := make(map[string]bool, len(seeds))
	queue := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if s == "" || visited[s] {
			continue
		}
		visited[s] = true
		queue = append(queue, s)
	}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, next := range adj[curr] {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return visited
}

func collectTestConsumerPaths(
	targetUID string,
	revAdj map[string][]string,
	testSeedPaths map[string]string,
	nodeByUID map[string]NodeRecord,
	fileByPath map[string]FileRecord,
) []string {
	visited := map[string]bool{targetUID: true}
	queue := []string{targetUID}
	pathSet := make(map[string]struct{})

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if p, ok := testSeedPaths[curr]; ok && p != "" {
			pathSet[p] = struct{}{}
		}
		for _, prev := range revAdj[curr] {
			if visited[prev] {
				continue
			}
			visited[prev] = true
			queue = append(queue, prev)
			if p, ok := testSeedPaths[prev]; ok && p != "" {
				pathSet[p] = struct{}{}
			} else if n, ok := nodeByUID[prev]; ok && isTestPath(n.Path, fileByPath) {
				pathSet[n.Path] = struct{}{}
			}
		}
	}

	out := make([]string, 0, len(pathSet))
	for p := range pathSet {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func collectScopedCandidates(
	nodes []NodeRecord,
	scopePrefix string,
	opts Options,
	fileByPath map[string]FileRecord,
	generatedUIDs map[string]bool,
) []NodeRecord {
	out := make([]NodeRecord, 0, len(nodes))
	for _, n := range nodes {
		n.Path = normalizeRelPath(n.Path)
		if !pathInScope(n.Path, scopePrefix) {
			continue
		}
		if !isCallableKind(n.Kind) {
			continue
		}
		f := fileByPath[n.Path]
		isTest := n.IsTest || isTestFileRecord(f) || IsGoTestFile(n.Path)
		if isTest && !opts.IncludeTests {
			continue
		}
		isGenerated := f.IsGenerated || generatedUIDs[n.UID]
		if isGenerated && !opts.IncludeGenerated {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		return out[i].UID < out[j].UID
	})
	return out
}
