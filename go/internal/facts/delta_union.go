// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"fmt"
	"maps"
	"path"
	"sort"
	"strings"
)

// File-attributable fact kinds carry one file's rows under a top-level path
// payload key. The delta union drops a base row of these kinds when its file
// is one of the delta's touched (changed or deleted) paths, so a deleted
// file is not resurrected and a changed file's stale rows do not survive
// beside the delta's complete fresh set. Every other kind overlays by stable
// key only: a delta row replaces the same-key base row (a tombstone removes
// it) and untouched base rows are kept.
const (
	// deltaUnionRelativePathKey is the top-level payload key naming a fact's
	// file for the file, content_entity, and parsed_file_data kinds, matching
	// the codegraph file and entity extractors.
	deltaUnionRelativePathKey = "relative_path"
	// deltaUnionContentPathKey is the top-level payload key naming a fact's
	// file for the content kind.
	deltaUnionContentPathKey = "content_path"
)

// deltaUnionObservabilityKinds are the observability kinds the git
// collector emits per file (collector/repo/git/observability). Their stable
// keys carry the generation id, so a delta's rows can never replace the
// base's by key; they name their file under relative_path, so the union
// attributes them to it like the other file kinds (#8780). Without this a
// changed file's base rows survived beside the delta's.
var deltaUnionObservabilityKinds = []string{
	ObservabilitySourceInstanceFactKind,
	ObservabilityDeclaredFolderFactKind,
	ObservabilityDeclaredDashboardFactKind,
	ObservabilityDeclaredDatasourceFactKind,
	ObservabilityDeclaredAlertRuleFactKind,
	ObservabilityDeclaredScrapeConfigFactKind,
	ObservabilityDeclaredMetricRuleFactKind,
	ObservabilityDeclaredMetricRouteFactKind,
	ObservabilityDeclaredLogRouteFactKind,
	ObservabilityDeclaredTraceRouteFactKind,
	ObservabilityAppliedResourceFactKind,
	ObservabilityAppliedSyncStateFactKind,
	ObservabilityCoverageWarningFactKind,
}

// deltaUnionFileKinds are the fact kinds attributed to one file by payload
// path for touched-path removal.
var deltaUnionFileKinds = func() map[string]string {
	kinds := map[string]string{
		"file":             deltaUnionRelativePathKey,
		"content_entity":   deltaUnionRelativePathKey,
		"parsed_file_data": deltaUnionRelativePathKey,
		"content":          deltaUnionContentPathKey,
	}
	for _, kind := range deltaUnionObservabilityKinds {
		kinds[kind] = deltaUnionRelativePathKey
	}
	return kinds
}()

// DeltaScope is one delta generation's file-scoped change set, parsed from
// its repository fact payload. Changed and Deleted hold repo-qualified paths;
// out-of-repo entries are dropped at parse time, never matched later.
type DeltaScope struct {
	// IsDelta reports whether the generation carries delta_generation facts.
	IsDelta bool
	// DeltaIncremental reports whether the delta generation carries
	// delta_incremental: true (diffed from the immediate prior generation
	// activeCommit..newRef rather than cumulative fullCommit..newRef).
	DeltaIncremental bool
	// RepoPath is the repository root the paths are qualified against,
	// from the delta repository fact's path (or local_path fallback).
	RepoPath string
	// Changed holds the qualified delta_relative_paths.
	Changed []string
	// Deleted holds the qualified delta_deleted_relative_paths.
	Deleted []string
}

// ParseDeltaScope reads the delta scope from delta envelopes' repository
// fact: delta_generation marks the generation, delta_relative_paths names
// changed files, delta_deleted_relative_paths names deleted files, both
// relative to the repository root. It mirrors
// projector/canonical's qualifyDeltaRelativePaths contract (clean, reject
// parent escapes and absolute paths, dedupe) so the union and the projector
// agree on which paths a delta touches.
func ParseDeltaScope(delta []Envelope) DeltaScope {
	var scope DeltaScope
	for i := range delta {
		if normalizeDeltaKind(delta[i].FactKind) != "repository" {
			continue
		}
		payload := delta[i].Payload
		if !deltaPayloadBool(payload, "delta_generation") {
			continue
		}
		scope.IsDelta = true
		scope.DeltaIncremental = deltaPayloadBool(payload, "delta_incremental")
		scope.RepoPath = deltaRepoPath(payload)
		scope.Changed = qualifyDeltaUnionPaths(scope.RepoPath, deltaPayloadStrings(payload, "delta_relative_paths"))
		scope.Deleted = qualifyDeltaUnionPaths(scope.RepoPath, deltaPayloadStrings(payload, "delta_deleted_relative_paths"))
		return scope
	}
	return scope
}

// Touched returns the changed and deleted paths as one deduped set.
func (s DeltaScope) Touched() map[string]struct{} {
	touched := make(map[string]struct{}, len(s.Changed)+len(s.Deleted))
	for _, p := range s.Changed {
		touched[p] = struct{}{}
	}
	for _, p := range s.Deleted {
		touched[p] = struct{}{}
	}
	return touched
}

// FilePath returns the repo-qualified file path OverlayDeltaBase matches env
// against the touched set, or "" when env's kind is not file-attributable or
// carries no usable path. Callers that size a delta's union (the #8750
// destructive-successor guard) use it so their path matching is the
// overlay's, byte for byte.
func (s DeltaScope) FilePath(env Envelope) string {
	return deltaUnionFilePath(env, s.RepoPath)
}

// LiveFileRelativePath returns env's relative path when env is a live
// (non-tombstone) file fact, the rows the #8750 guard counts as a delta's
// live files. Qualify the result with DeltaScope.FilePath.
func LiveFileRelativePath(env Envelope) (string, bool) {
	if env.IsTombstone {
		return "", false
	}
	return FileFactRelativePath(env)
}

// FileFactRelativePath returns env's relative path when env is a file fact,
// live or tombstone. The #8750 guard adds tombstone paths to a delta's
// touched set, since OverlayDeltaBase drops a base row by tombstone key.
func FileFactRelativePath(env Envelope) (string, bool) {
	if normalizeDeltaKind(env.FactKind) != "file" {
		return "", false
	}
	rel, ok := env.Payload[deltaUnionRelativePathKey].(string)
	if !ok || strings.TrimSpace(rel) == "" {
		return "", false
	}
	return rel, true
}

// OverlayDeltaBase merges one delta generation's facts over its base full
// generation's facts so a from-empty projection of the delta writes the full
// repository tree, not only the delta's files:
//
//   - every delta row is kept, including tombstones and the delta repository
//     fact (which keeps delta_generation, so downstream retracts stay
//     file-scoped while writes carry the full set);
//   - a base row whose non-empty stable key matches any delta row's key is
//     dropped: the delta wins, and a delta tombstone removes the base row;
//   - a base row of a file-attributable kind whose file is one of the
//     delta's touched paths is dropped: the delta carries the complete fresh
//     set for changed files, and deleted files carry no rows by definition;
//   - every other base row is kept.
//
// Base rows keep their own generation identity; callers must not rewrite it.
// The merged set is ordered by (observed_at, fact_id), matching the ListFacts
// contract. When scope is not a delta generation nothing is dropped: the
// output is the stable-ordered concatenation.
func OverlayDeltaBase(base, delta []Envelope, scope DeltaScope) []Envelope {
	if !scope.IsDelta {
		return stableOrderEnvelopes(base, delta)
	}
	deltaKeys := make(map[string]struct{}, len(delta))
	for i := range delta {
		if key := strings.TrimSpace(delta[i].StableFactKey); key != "" {
			deltaKeys[key] = struct{}{}
		}
	}
	touched := scope.Touched()
	merged := make([]Envelope, 0, len(base)+len(delta))
	for i := range base {
		if key := strings.TrimSpace(base[i].StableFactKey); key != "" {
			if _, replaced := deltaKeys[key]; replaced {
				continue
			}
		}
		if _, touched := touched[deltaUnionFilePath(base[i], scope.RepoPath)]; touched {
			continue
		}
		merged = append(merged, base[i])
	}
	merged = append(merged, delta...)
	return stableOrderEnvelopes(merged, nil)
}

// OverlayDeltaChain folds a chronological chain of delta generations
// [D1, ..., Dk] over a base full generation F via OverlayDeltaBase. Every
// delta layer must carry a delta_generation repository fact; otherwise
// OverlayDeltaChain fails closed with an error. For multi-link chains
// (len(deltas) > 1), the final delta repository fact's payload is shallow-cloned
// with synthesized effective net delta_relative_paths and
// delta_deleted_relative_paths (((del_1 \ chg_2) ∪ del_2) ...) so rebuild and
// refinalize retracts cover every file modified or deleted across the chain
// without mutating caller-owned input payloads.
func OverlayDeltaChain(base []Envelope, deltas [][]Envelope) ([]Envelope, error) {
	if len(deltas) == 0 {
		return stableOrderEnvelopes(base, nil), nil
	}
	merged := base
	netChanged := make(map[string]struct{})
	netDeleted := make(map[string]struct{})
	for i, delta := range deltas {
		scope := ParseDeltaScope(delta)
		if !scope.IsDelta {
			return nil, fmt.Errorf("delta chain link %d carries no delta_generation repository fact", i)
		}
		changedRel, deletedRel := parseDeltaRelativePathLists(delta)
		for _, p := range changedRel {
			delete(netDeleted, p)
			netChanged[p] = struct{}{}
		}
		for _, p := range deletedRel {
			delete(netChanged, p)
			netDeleted[p] = struct{}{}
		}
		merged = OverlayDeltaBase(merged, delta, scope)
	}
	if len(deltas) <= 1 {
		return merged, nil
	}
	for i := range merged {
		if normalizeDeltaKind(merged[i].FactKind) != "repository" || !deltaPayloadBool(merged[i].Payload, "delta_generation") {
			continue
		}
		clonedPayload := maps.Clone(merged[i].Payload)
		if clonedPayload == nil {
			clonedPayload = make(map[string]any, 2)
		}
		clonedPayload["delta_relative_paths"] = sortedPathSetAny(netChanged)
		clonedPayload["delta_deleted_relative_paths"] = sortedPathSetAny(netDeleted)
		merged[i].Payload = clonedPayload
		break
	}
	return merged, nil
}

func parseDeltaRelativePathLists(delta []Envelope) (changed, deleted []string) {
	for i := range delta {
		if normalizeDeltaKind(delta[i].FactKind) != "repository" {
			continue
		}
		if !deltaPayloadBool(delta[i].Payload, "delta_generation") {
			continue
		}
		changed = cleanDeltaRelativePaths(deltaPayloadStrings(delta[i].Payload, "delta_relative_paths"))
		deleted = cleanDeltaRelativePaths(deltaPayloadStrings(delta[i].Payload, "delta_deleted_relative_paths"))
		return changed, deleted
	}
	return nil, nil
}

func cleanDeltaRelativePaths(relativePaths []string) []string {
	out := make([]string, 0, len(relativePaths))
	seen := make(map[string]struct{}, len(relativePaths))
	for _, raw := range relativePaths {
		cleaned := qualifyDeltaUnionPath("", raw)
		if cleaned == "" {
			continue
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	return out
}

func sortedPathSetAny(set map[string]struct{}) []any {
	keys := make([]string, 0, len(set))
	for p := range set {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	out := make([]any, 0, len(keys))
	for _, p := range keys {
		out = append(out, p)
	}
	return out
}

// deltaUnionFilePath returns the repo-qualified file path of a
// file-attributable envelope, or "" when the kind is not attributable or the
// payload carries no usable path.
func deltaUnionFilePath(env Envelope, repoPath string) string {
	pathKey, ok := deltaUnionFileKinds[normalizeDeltaKind(env.FactKind)]
	if !ok {
		return ""
	}
	rel, ok := env.Payload[pathKey].(string)
	if !ok {
		return ""
	}
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	return qualifyDeltaUnionPath(repoPath, rel)
}

// stableOrderEnvelopes concatenates the inputs in stable (observed_at,
// fact_id) order, matching the ListFacts read contract.
func stableOrderEnvelopes(groups ...[]Envelope) []Envelope {
	var out []Envelope
	for _, group := range groups {
		out = append(out, group...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ObservedAt.Equal(out[j].ObservedAt) {
			return out[i].FactID < out[j].FactID
		}
		return out[i].ObservedAt.Before(out[j].ObservedAt)
	})
	return out
}

// normalizeDeltaKind strips the legacy "Fact" suffix, matching
// projector/decode's NormalizeFactKind without importing it.
func normalizeDeltaKind(kind string) string {
	return strings.TrimSuffix(kind, "Fact")
}

// deltaRepoPath reads the repository root from a repository fact payload:
// path first, local_path fallback, matching the canonical repository
// extractor's fallback.
func deltaRepoPath(payload map[string]any) string {
	if p, ok := payload["path"].(string); ok && strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	if p, ok := payload["local_path"].(string); ok {
		return strings.TrimSpace(p)
	}
	return ""
}

// qualifyDeltaUnionPaths qualifies relative paths against repoPath, dropping
// out-of-repo entries (parent escapes, absolute paths, empties) and
// duplicates. It mirrors projector/canonical's qualifyDeltaRelativePaths.
func qualifyDeltaUnionPaths(repoPath string, relativePaths []string) []string {
	qualified := make([]string, 0, len(relativePaths))
	seen := make(map[string]struct{}, len(relativePaths))
	for _, relativePath := range relativePaths {
		fullPath := qualifyDeltaUnionPath(repoPath, relativePath)
		if fullPath == "" {
			continue
		}
		if _, ok := seen[fullPath]; ok {
			continue
		}
		seen[fullPath] = struct{}{}
		qualified = append(qualified, fullPath)
	}
	return qualified
}

// qualifyDeltaUnionPath qualifies one relative path, returning "" for an
// out-of-repo entry.
func qualifyDeltaUnionPath(repoPath, relativePath string) string {
	cleaned := path.Clean(strings.TrimSpace(relativePath))
	if cleaned == "." || cleaned == "" || cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return ""
	}
	if repoPath == "" {
		return cleaned
	}
	return repoPath + "/" + cleaned
}

// deltaPayloadBool reads a top-level boolean payload flag.
func deltaPayloadBool(payload map[string]any, key string) bool {
	value, ok := payload[key].(bool)
	return ok && value
}

// deltaPayloadStrings reads a top-level string-slice payload value,
// accepting the []string and []any forms the collector emits.
func deltaPayloadStrings(payload map[string]any, key string) []string {
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []string:
		var out []string
		for _, item := range typed {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		var out []string
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// RequiresDeltaUnionForCrossFileCanonical reports whether a pending delta's
// changed/deleted paths or emitted entities touch cross-file canonical Helm or
// Flux rules that require full-repository union materialization rather than
// the O(changed) fast path.
func RequiresDeltaUnionForCrossFileCanonical(deltaFacts []Envelope) bool {
	for i := range deltaFacts {
		env := deltaFacts[i]
		kind := strings.TrimSuffix(env.FactKind, "Fact")
		switch kind {
		case "repository":
			for _, raw := range deltaPayloadRawStrings(env.Payload, "delta_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
			for _, raw := range deltaPayloadRawStrings(env.Payload, "delta_deleted_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
		case "content_entity":
			if entityType, ok := env.Payload["entity_type"].(string); ok && isCrossFileCanonicalEntityType(entityType) {
				return true
			}
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "file", "parsed_file_data":
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "content":
			if rel, ok := env.Payload["content_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		}
	}
	return false
}

func isCrossFileCanonicalEntityType(entityType string) bool {
	trimmed := strings.TrimSpace(entityType)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "flux") {
		return true
	}
	switch lower {
	case "helmtemplatevalueusage", "helm_template_value_usage",
		"helmvaluedefinition", "helm_value_definition",
		"helmvalues", "helm_values",
		"helmchart", "helm_chart":
		return true
	default:
		return false
	}
}

func isCrossFileCanonicalPath(raw string) bool {
	cleaned := strings.ToLower(path.Clean(strings.TrimSpace(raw)))
	switch cleaned {
	case ".", "":
		return false
	}
	switch path.Ext(cleaned) {
	case ".yaml", ".yml":
		return true
	case ".tpl":
		return strings.HasPrefix(cleaned, "templates/") || strings.Contains(cleaned, "/templates/")
	default:
		return false
	}
}

func deltaPayloadRawStrings(payload map[string]any, key string) []string {
	if payload == nil {
		return nil
	}
	raw, ok := payload[key]
	if !ok {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
