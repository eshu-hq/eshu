// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// RepoMetadata carries optional repository identity metadata used to resolve
// cross-repository references (such as ArgoCD repoURL values) to repository IDs
// in the analyzed corpus.
type RepoMetadata struct {
	Name      string
	RepoSlug  string
	RemoteURL string
}

var argoPlaceholderPattern = regexp.MustCompile(`\{\{[^}]+\}\}|\$\{[^}]+\}`)

func kustomizeArtifactKey(repoID, cleanDir string) string {
	return "kustomize:" + repoID + "\x00" + cleanDir
}

type kustomizeGraphEdge struct {
	dstKey   string
	evidence string
}

// resolveKustomizeReachability is the single pure Kustomize reachability
// resolver shared by AnalyzeContext and StreamAnalyzer.Finalize.
func resolveKustomizeReachability(
	ctx context.Context,
	artifacts []artifact,
	collector *kustomizeCollector,
	repos map[string]RepoMetadata,
	index referenceIndex,
) error {
	if collector == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("resolve Kustomize reachability: %w", err)
	}

	byRepo := map[string]map[string]artifact{}
	allRepoIDsSet := map[string]struct{}{}
	for _, a := range artifacts {
		if a.family != "kustomize" {
			continue
		}
		if byRepo[a.repoID] == nil {
			byRepo[a.repoID] = map[string]artifact{}
		}
		byRepo[a.repoID][a.path] = a
		allRepoIDsSet[a.repoID] = struct{}{}
	}
	if len(byRepo) == 0 {
		return nil
	}
	for repoID := range collector.repoDirs {
		allRepoIDsSet[repoID] = struct{}{}
	}
	for repoID := range repos {
		allRepoIDsSet[repoID] = struct{}{}
	}
	allRepoIDs := sortedMapKeys(allRepoIDsSet)
	kustomizeRepoIDs := sortedRepoKeys(byRepo)

	addUsed := func(repoID, cleanDir, evidence string) {
		if _, ok := byRepo[repoID][cleanDir]; !ok {
			return
		}
		appendUniqueEvidence(index.used, kustomizeArtifactKey(repoID, cleanDir), evidence)
	}
	addAmbiguous := func(repoID, cleanDir, evidence string) {
		if _, ok := byRepo[repoID][cleanDir]; !ok {
			return
		}
		appendUniqueEvidence(index.ambiguous, kustomizeArtifactKey(repoID, cleanDir), evidence)
	}

	for _, app := range collector.argoApps {
		for _, src := range app.sources {
			if src.path == "" {
				continue
			}
			targetRepos := resolveArgoTargetRepos(src.repoURL, app.sourceRepoID, kustomizeRepoIDs, repos)
			if len(targetRepos) == 0 {
				continue
			}
			evidence := app.sourceFile + ": kustomize path reference " + src.path
			if !hasTemplateExpr(src.path) {
				cleanDir := cleanKustomizeDir(src.path)
				for _, repoID := range targetRepos {
					addUsed(repoID, cleanDir, evidence)
				}
				continue
			}
			markDynamicPathMatches(targetRepos, byRepo, src.path, app.matchedTokens, true, evidence, addAmbiguous)
		}
	}

	for _, appSet := range collector.argoAppSets {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("resolve Kustomize reachability: %w", err)
		}
		expanded, hasDynamicGen := expandAppSetGenerators(appSet, allRepoIDs, collector, repos)
		for _, src := range appSet.templateSources {
			if src.path == "" {
				continue
			}
			if len(expanded) == 0 {
				// A dynamic generator (for example clusters) renders
				// applications at runtime: a literal template path is
				// definitely deployed, a templated one stays ambiguous. A
				// static generator that expanded to zero elements (for
				// example every git directory excluded) deploys nothing.
				if hasDynamicGen {
					if !hasTemplateExpr(src.path) && !hasTemplateExpr(src.repoURL) {
						targetRepos := resolveArgoTargetRepos(src.repoURL, appSet.sourceRepoID, kustomizeRepoIDs, repos)
						cleanDir := cleanKustomizeDir(src.path)
						for _, repoID := range targetRepos {
							addUsed(repoID, cleanDir, appSet.sourceFile+": kustomize path reference "+cleanDir)
						}
					} else {
						targetRepos := resolveArgoTargetReposForDynamic(src.repoURL, appSet.sourceRepoID, kustomizeRepoIDs, repos)
						markDynamicPathMatches(targetRepos, byRepo, src.path, nil, false, appSet.sourceFile+": kustomize path reference "+src.path, addAmbiguous)
					}
				}
				continue
			}
			for _, params := range expanded {
				renderedRepo := renderArgoTemplate(src.repoURL, params)
				renderedPath := renderArgoTemplate(src.path, params)
				if !hasTemplateExpr(renderedPath) && !hasTemplateExpr(renderedRepo) {
					targetRepos := resolveArgoTargetRepos(renderedRepo, appSet.sourceRepoID, kustomizeRepoIDs, repos)
					cleanDir := cleanKustomizeDir(renderedPath)
					for _, repoID := range targetRepos {
						addUsed(repoID, cleanDir, appSet.sourceFile+": kustomize path reference "+cleanDir)
					}
					continue
				}
				targetRepos := resolveArgoTargetReposForDynamic(renderedRepo, appSet.sourceRepoID, kustomizeRepoIDs, repos)
				markDynamicPathMatches(targetRepos, byRepo, renderedPath, nil, false, appSet.sourceFile+": kustomize path reference "+src.path, addAmbiguous)
			}
		}
	}

	for _, flux := range collector.fluxKustomizations {
		cleanDir := cleanKustomizeDir(flux.path)
		if cleanDir == "" {
			continue
		}
		addUsed(flux.sourceRepoID, cleanDir, flux.sourceFile+": kustomize path reference "+flux.path)
	}

	for _, ref := range collector.legacyRefs {
		evidence := ref.sourceFile + ": kustomize path reference " + ref.rawPath
		if !ref.dynamic {
			cleanDir := cleanKustomizeDir(ref.rawPath)
			if cleanDir == "" {
				continue
			}
			for _, repoID := range kustomizeRepoIDs {
				addUsed(repoID, cleanDir, evidence)
			}
			continue
		}
		markDynamicPathMatches(kustomizeRepoIDs, byRepo, ref.rawPath, ref.matchedTokens, true, evidence, addAmbiguous)
	}

	adj := buildKustomizeAdjacency(collector.edges, byRepo, kustomizeRepoIDs, repos)
	propagateKustomizeBFS(index.used, nil, adj)
	propagateKustomizeBFS(index.ambiguous, index.used, adj)

	return nil
}

func buildKustomizeAdjacency(
	edges []kustomizeEdgeRecord,
	byRepo map[string]map[string]artifact,
	kustomizeRepoIDs []string,
	repos map[string]RepoMetadata,
) map[string][]kustomizeGraphEdge {
	adj := map[string][]kustomizeGraphEdge{}
	for _, edge := range edges {
		if _, ok := byRepo[edge.sourceRepoID][edge.sourceDir]; !ok {
			continue
		}
		srcKey := kustomizeArtifactKey(edge.sourceRepoID, edge.sourceDir)
		evidence := edge.sourceFile + ": kustomize path reference " + edge.rawRef
		if edge.targetRepoURL == "" {
			if _, ok := byRepo[edge.sourceRepoID][edge.targetDir]; ok {
				adj[srcKey] = append(adj[srcKey], kustomizeGraphEdge{
					dstKey:   kustomizeArtifactKey(edge.sourceRepoID, edge.targetDir),
					evidence: evidence,
				})
			}
			continue
		}
		targetRepos := resolveArgoTargetRepos(edge.targetRepoURL, edge.sourceRepoID, kustomizeRepoIDs, repos)
		for _, targetRepoID := range targetRepos {
			if _, ok := byRepo[targetRepoID][edge.targetDir]; ok {
				adj[srcKey] = append(adj[srcKey], kustomizeGraphEdge{
					dstKey:   kustomizeArtifactKey(targetRepoID, edge.targetDir),
					evidence: evidence,
				})
			}
		}
	}
	return adj
}

func propagateKustomizeBFS(dst, skip map[string][]string, adj map[string][]kustomizeGraphEdge) {
	queue := make([]string, 0, len(dst))
	visited := map[string]struct{}{}
	for k := range dst {
		if !strings.HasPrefix(k, "kustomize:") {
			continue
		}
		if skip != nil && len(skip[k]) > 0 {
			continue
		}
		queue = append(queue, k)
	}
	sort.Strings(queue)
	for _, k := range queue {
		visited[k] = struct{}{}
	}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, e := range adj[u] {
			if skip != nil && len(skip[e.dstKey]) > 0 {
				continue
			}
			appendUniqueEvidence(dst, e.dstKey, e.evidence)
			if _, seen := visited[e.dstKey]; !seen {
				visited[e.dstKey] = struct{}{}
				queue = append(queue, e.dstKey)
			}
		}
	}
}

func markDynamicPathMatches(
	targetRepos []string,
	byRepo map[string]map[string]artifact,
	rawPattern string,
	fileTokens []string,
	narrowByTokens bool,
	evidence string,
	addAmbiguous func(repoID, cleanDir, evidence string),
) {
	patternSegs := templateToWildcardSegments(rawPattern)
	if len(patternSegs) == 0 {
		return
	}
	tokenSet := map[string]struct{}{}
	for _, tok := range fileTokens {
		tokenSet[strings.ToLower(tok)] = struct{}{}
	}

	type matchCandidate struct {
		repoID       string
		dir          string
		tokenMatched bool
	}
	var matches []matchCandidate
	anyTokenMatched := false
	for _, repoID := range targetRepos {
		dirs := sortedArtifactPaths(byRepo[repoID])
		for _, dir := range dirs {
			captured, ok := matchSegmentsWithCapture(patternSegs, strings.Split(dir, "/"))
			if !ok {
				continue
			}
			matched := false
			if narrowByTokens && len(tokenSet) > 0 {
				for _, seg := range captured {
					if _, hit := tokenSet[strings.ToLower(seg)]; hit {
						matched = true
						break
					}
				}
			}
			if matched {
				anyTokenMatched = true
			}
			matches = append(matches, matchCandidate{repoID: repoID, dir: dir, tokenMatched: matched})
		}
	}
	for _, m := range matches {
		if narrowByTokens && anyTokenMatched && !m.tokenMatched {
			continue
		}
		addAmbiguous(m.repoID, m.dir, evidence)
	}
}

func templateToWildcardSegments(raw string) []string {
	trimmed := strings.TrimPrefix(strings.Trim(strings.TrimSpace(raw), `"'`), "/")
	trimmed = strings.TrimPrefix(trimmed, "./")
	if trimmed == "" {
		return nil
	}
	rawSegs := strings.Split(trimmed, "/")
	out := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." {
			continue
		}
		trimmedSeg := strings.TrimSpace(seg)
		if isFullPathPlaceholder(trimmedSeg) {
			out = append(out, "**")
			continue
		}
		out = append(out, argoPlaceholderPattern.ReplaceAllString(trimmedSeg, "*"))
	}
	return out
}

func isFullPathPlaceholder(seg string) bool {
	if !strings.HasPrefix(seg, "{{") || !strings.HasSuffix(seg, "}}") {
		return false
	}
	inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(seg, "{{"), "}}"))
	return strings.TrimPrefix(inner, ".") == "path"
}

func matchSegmentsWithCapture(pattern, target []string) ([]string, bool) {
	var captured []string
	var walk func(pi, ti int) bool
	walk = func(pi, ti int) bool {
		if pi == len(pattern) {
			return ti == len(target)
		}
		if pattern[pi] == "**" {
			if walk(pi+1, ti) {
				return true
			}
			if ti < len(target) {
				before := len(captured)
				captured = append(captured, target[ti])
				if walk(pi, ti+1) {
					return true
				}
				captured = captured[:before]
			}
			return false
		}
		if ti >= len(target) || !matchSegmentGlob(pattern[pi], target[ti]) {
			return false
		}
		before := len(captured)
		if strings.Contains(pattern[pi], "*") {
			captured = append(captured, target[ti])
		}
		if walk(pi+1, ti+1) {
			return true
		}
		captured = captured[:before]
		return false
	}
	if !walk(0, 0) {
		return nil, false
	}
	return captured, true
}

func matchSegmentGlob(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == value
	}
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

func matchPathGlob(pattern, target string) bool {
	patSegs := splitCleanPath(pattern)
	tgtSegs := splitCleanPath(target)
	if len(patSegs) == 0 || len(tgtSegs) == 0 {
		return false
	}
	_, ok := matchSegmentsWithCapture(patSegs, tgtSegs)
	return ok
}

func splitCleanPath(raw string) []string {
	cleaned := strings.TrimPrefix(strings.TrimSpace(raw), "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" {
		return nil
	}
	parts := strings.Split(cleaned, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

func appendUniqueEvidence(dst map[string][]string, key, evidence string) {
	for _, existing := range dst[key] {
		if existing == evidence {
			return
		}
	}
	dst[key] = append(dst[key], evidence)
}

func sortedMapKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedRepoKeys(m map[string]map[string]artifact) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedArtifactPaths(m map[string]artifact) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
