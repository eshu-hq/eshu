// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"path"
	"sort"
	"strings"
)

const (
	// ResolutionMethodExternalModuleResource marks MATCHES_STATE edges linking a
	// module-prefixed TerraformStateResource to a uniquely resolved
	// TerraformResource inside an indexed external module repository.
	ResolutionMethodExternalModuleResource = "external_module_resource"
	// ResolutionMethodExternalModuleDeclaration marks MATCHES_STATE edges
	// linking a module-prefixed TerraformStateResource to the owning stack's
	// uniquely resolved external TerraformModule declaration (opaque registry
	// module or non-indexed git/archive module).
	ResolutionMethodExternalModuleDeclaration = "external_module_declaration"

	// ConfigMatchTargetResource anchors MATCHES_STATE on :TerraformResource.
	ConfigMatchTargetResource = "TerraformResource"
	// ConfigMatchTargetModule anchors MATCHES_STATE on :TerraformModule.
	ConfigMatchTargetModule = "TerraformModule"
)

// TerraformStateMatchesResourceByUIDEdgeCypher writes MATCHES_STATE from a
// uniquely resolved indexed cross-repo module TerraformResource (anchored by
// its unique uid constraint) to TerraformStateResource (anchored by uid).
const TerraformStateMatchesResourceByUIDEdgeCypher = `UNWIND $rows AS row
MATCH (c:TerraformResource {uid: row.target_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (c)-[e:MATCHES_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.resolution_method = row.resolution_method,
    e.generation_id = row.generation_id`

// TerraformStateMatchesModuleEdgeCypher writes MATCHES_STATE from the owning
// stack's uniquely resolved external TerraformModule declaration (anchored by
// its unique uid constraint) to TerraformStateResource (anchored by uid).
const TerraformStateMatchesModuleEdgeCypher = `UNWIND $rows AS row
MATCH (c:TerraformModule {uid: row.target_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (c)-[e:MATCHES_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.resolution_method = row.resolution_method,
    e.generation_id = row.generation_id`

// TerraformStateExternalModuleDeclarationCandidatesCypher locates candidate
// config-declared TerraformModule nodes in OwningRepoID matching a deduplicated
// (owning_repo_id, module_name) lookup pair. Anchors on the tf_module_repo_name
// composite index on (repo_id, name), restricts to projector/canonical nodes so
// state-projected TerraformModule nodes are never matched, and prefers
// m.relative_path over repo-qualified m.path so cross_repo_local detection
// sees repo-relative paths.
const TerraformStateExternalModuleDeclarationCandidatesCypher = `UNWIND $rows AS row
OPTIONAL MATCH (b:TerraformBackend {uid: row.backend_uid})
MATCH (m:TerraformModule {repo_id: row.owning_repo_id, name: row.module_name})
WHERE m.evidence_source = 'projector/canonical'
RETURN row.owning_repo_id AS owning_repo_id,
       row.backend_uid AS backend_uid,
       row.module_name AS module_name,
       m.uid AS target_uid,
       m.source AS module_source,
       COALESCE(m.relative_path, m.path) AS module_path,
       COALESCE(b.relative_path, b.path, '') AS backend_path`

// TerraformStateExternalModuleResourceCandidatesCypher locates candidate
// TerraformResource nodes inside repositories linked from the owning stack via
// (:Repository)-[:USES_MODULE]->(:Repository) for deduplicated
// (owning_repo_id, address) lookup pairs. Anchors on Repository.id (unique) and
// TerraformResource.name (tf_resource_name index) with no intervening WITH, and
// returns target repository identity and resource relative_path so callers only
// match candidates whose repository and //subdir match the resolved owning
// TerraformModule declaration.
const TerraformStateExternalModuleResourceCandidatesCypher = `UNWIND $rows AS row
MATCH (owner:Repository {id: row.owning_repo_id})-[:USES_MODULE]->(mod_repo:Repository)
MATCH (c:TerraformResource {name: row.address, repo_id: mod_repo.id})
RETURN row.owning_repo_id AS owning_repo_id,
       row.address AS address,
       c.uid AS target_uid,
       c.repo_id AS target_repo_id,
       COALESCE(c.relative_path, c.path) AS target_relative_path,
       COALESCE(mod_repo.normalized_remote_url, '') AS target_repo_normalized_remote_url,
       COALESCE(mod_repo.remote_url, '') AS target_repo_remote_url,
       COALESCE(mod_repo.repo_slug, '') AS target_repo_slug,
       COALESCE(mod_repo.name, '') AS target_repo_name`

// TerraformStateExternalModuleMatchQuery identifies one external-module
// MATCHES_STATE fallback lookup when zero same-repo TerraformResource nodes
// matched a module-prefixed state resource.
type TerraformStateExternalModuleMatchQuery struct {
	UID          string
	OwningRepoID string
	// BackendUID identifies the owning TerraformBackend node when uniquely
	// resolved; it scopes outermost module declarations to that backend's
	// stack directory. Empty keeps repo-wide resolution.
	BackendUID    string
	ModuleAddress string
	// ModuleNames lists candidate HCL module block labels ordered innermost to
	// outermost (index 0 is deepest).
	ModuleNames  []string
	ResourceName string
}

// TerraformStateExternalModuleMatchResult describes the resolved target for one
// external-module state resource.
type TerraformStateExternalModuleMatchResult struct {
	TargetKind       string
	TargetUID        string
	TargetRepoID     string
	TargetAddress    string
	ResolutionMethod string
	Ambiguous        bool
}

// TerraformStateExternalModuleMatchResolver optionally extends
// TerraformStateConfigMatchResolver to resolve external-module state resources
// to either a unique indexed external-module TerraformResource or the owning
// stack's unique external TerraformModule declaration.
type TerraformStateExternalModuleMatchResolver interface {
	TerraformStateConfigMatchResolver
	ResolveExternalModuleConfigMatches(
		ctx context.Context,
		queries []TerraformStateExternalModuleMatchQuery,
	) (map[string]TerraformStateExternalModuleMatchResult, error)
}

// ExternalModuleSourceMatcher supplies pure Terraform module source
// classification and git URL normalization hooks without importing
// storage/postgres into canonical/terraform. A nil IsExternalSource fails
// closed (classifies no declaration as external).
type ExternalModuleSourceMatcher struct {
	IsExternalSource func(filePath, source string) bool
	ParseGitSource   func(source string) (repoKey, subdir string, ok bool)
	NormalizeGitURL  func(raw string) string
}

// ExternalModuleDeclarationCandidate is one raw row returned by
// TerraformStateExternalModuleDeclarationCandidatesCypher.
type ExternalModuleDeclarationCandidate struct {
	OwningRepoID string
	BackendUID   string
	BackendPath  string
	ModuleName   string
	TargetUID    string
	ModuleSource string
	ModulePath   string
}

// ExternalModuleResourceCandidate is one raw row returned by
// TerraformStateExternalModuleResourceCandidatesCypher.
type ExternalModuleResourceCandidate struct {
	OwningRepoID               string
	Address                    string
	TargetUID                  string
	TargetRepoID               string
	TargetRelativePath         string
	TargetRepoNormalizedRemote string
	TargetRepoRemoteURL        string
	TargetRepoSlug             string
	TargetRepoName             string
}

type resolvedExternalModuleDecl struct {
	decl   ExternalModuleDeclarationCandidate
	target crossRepoTarget
}

// ExternalModuleDeclarationPlan holds the owning-repo :TerraformModule
// resolution outcome for a batch of queries plus the deduplicated cross-repo
// resource lookup rows needed only for uniquely resolved external git or
// cross-repo-local declarations.
type ExternalModuleDeclarationPlan struct {
	resolvedByUID  map[string]resolvedExternalModuleDecl
	ambiguousByUID map[string]bool
	resourceRows   []map[string]any
}

// ResourceLookupRows returns deduplicated (owning_repo_id, address) Bolt rows
// for queries whose uniquely resolved owning TerraformModule declaration points
// at an external git or cross-repo-local repository.
func (p ExternalModuleDeclarationPlan) ResourceLookupRows() []map[string]any {
	return p.resourceRows
}

// BuildExternalModuleDeclarationLookupRows deduplicates (owning_repo_id,
// backend_uid, module_name) triples across queries in deterministic sorted
// order before issuing TerraformStateExternalModuleDeclarationCandidatesCypher.
func BuildExternalModuleDeclarationLookupRows(
	queries []TerraformStateExternalModuleMatchQuery,
) []map[string]any {
	type key struct{ repoID, backendUID, modName string }
	seen := make(map[key]struct{}, len(queries))
	keys := make([]key, 0, len(queries))
	for _, q := range queries {
		if q.OwningRepoID == "" {
			continue
		}
		for _, name := range q.ModuleNames {
			if name == "" {
				continue
			}
			k := key{repoID: q.OwningRepoID, backendUID: q.BackendUID, modName: name}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].repoID != keys[j].repoID {
			return keys[i].repoID < keys[j].repoID
		}
		if keys[i].backendUID != keys[j].backendUID {
			return keys[i].backendUID < keys[j].backendUID
		}
		return keys[i].modName < keys[j].modName
	})
	rows := make([]map[string]any, len(keys))
	for i, k := range keys {
		rows[i] = map[string]any{
			"owning_repo_id": k.repoID,
			"backend_uid":    k.backendUID,
			"module_name":    k.modName,
		}
	}
	return rows
}

// cleanModuleDir returns the cleaned directory of a repo-relative config
// file path, or "" for a repo-root file.
func cleanModuleDir(filePath string) string {
	cleaned := path.Clean(strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/")))
	switch cleaned {
	case "", ".":
		return ""
	}
	dir := path.Dir(cleaned)
	switch dir {
	case "", ".":
		return ""
	default:
		return dir
	}
}

// filterCandidatesToStackDir keeps only declarations whose declaring file
// lives directly in stackDir.
func filterCandidatesToStackDir(
	cands map[string]ExternalModuleDeclarationCandidate,
	stackDir string,
) map[string]ExternalModuleDeclarationCandidate {
	out := make(map[string]ExternalModuleDeclarationCandidate, len(cands))
	for uid, c := range cands {
		if cleanModuleDir(c.ModulePath) == stackDir {
			out[uid] = c
		}
	}
	return out
}

// PlanExternalModuleMatchResolution resolves each query's owning-repo
// :TerraformModule declaration first (tracking ALL declarations — local and
// external — so mixed local+external declarations fail closed as ambiguous) and
// builds deduplicated cross-repo resource lookup rows only for queries whose
// single resolved declaration is an external git or cross-repo-local source.
func PlanExternalModuleMatchResolution(
	queries []TerraformStateExternalModuleMatchQuery,
	moduleCandidates []ExternalModuleDeclarationCandidate,
	matcher ExternalModuleSourceMatcher,
) ExternalModuleDeclarationPlan {
	type repoModKey struct{ repoID, backendUID, modName string }
	type repoBackendKey struct{ repoID, backendUID string }
	byRepoMod := make(map[repoModKey]map[string]ExternalModuleDeclarationCandidate, len(moduleCandidates))
	backendPathByKey := make(map[repoBackendKey]string, len(moduleCandidates))
	for _, c := range moduleCandidates {
		if c.OwningRepoID == "" || c.ModuleName == "" || c.TargetUID == "" {
			continue
		}
		k := repoModKey{repoID: c.OwningRepoID, backendUID: c.BackendUID, modName: c.ModuleName}
		if byRepoMod[k] == nil {
			byRepoMod[k] = map[string]ExternalModuleDeclarationCandidate{}
		}
		byRepoMod[k][c.TargetUID] = c
		bk := repoBackendKey{repoID: c.OwningRepoID, backendUID: c.BackendUID}
		if _, exists := backendPathByKey[bk]; !exists {
			if trimmed := strings.TrimSpace(c.BackendPath); trimmed != "" {
				backendPathByKey[bk] = trimmed
			}
		}
	}

	type repoAddrKey struct{ repoID, addr string }
	needResSeen := map[repoAddrKey]struct{}{}
	needResKeys := make([]repoAddrKey, 0)

	plan := ExternalModuleDeclarationPlan{
		resolvedByUID:  make(map[string]resolvedExternalModuleDecl, len(queries)),
		ambiguousByUID: map[string]bool{},
	}

	for _, q := range queries {
		if q.UID == "" || q.OwningRepoID == "" {
			continue
		}
		backendPath := backendPathByKey[repoBackendKey{repoID: q.OwningRepoID, backendUID: q.BackendUID}]
		for i, modName := range q.ModuleNames {
			allCands := byRepoMod[repoModKey{repoID: q.OwningRepoID, backendUID: q.BackendUID, modName: modName}]
			if q.BackendUID != "" && backendPath != "" && i == len(q.ModuleNames)-1 && len(allCands) > 0 {
				// Outermost call: scope strictly to the owning backend's
				// stack directory for non-Terragrunt backends (.tf and
				// .tf.json) so sibling stacks never collide or lend
				// declarations. Only Terragrunt (.hcl) backends fall back
				// repo-wide when the stack directory declares nothing.
				filtered := filterCandidatesToStackDir(allCands, cleanModuleDir(backendPath))
				isTerragrunt := strings.HasSuffix(strings.ToLower(strings.TrimSpace(backendPath)), ".hcl")
				switch {
				case !isTerragrunt:
					allCands = filtered
				case len(filtered) > 0:
					allCands = filtered
				}
			}
			if len(allCands) == 0 {
				continue
			}
			extCount := 0
			var only ExternalModuleDeclarationCandidate
			for _, c := range allCands {
				only = c
				if matcher.IsExternalSource != nil && matcher.IsExternalSource(c.ModulePath, c.ModuleSource) {
					extCount++
				}
			}
			if extCount == 0 {
				// All matching declarations at the innermost call name are
				// repo-local: never fall back to USES_MODULE.
				break
			}
			if len(allCands) > 1 {
				// Multiple declarations (2+ external or mixed local + external):
				// fail closed as ambiguous; never fall back to USES_MODULE.
				plan.ambiguousByUID[q.UID] = true
				break
			}
			target := parseCrossRepoTarget(only.ModulePath, only.ModuleSource, matcher)
			plan.resolvedByUID[q.UID] = resolvedExternalModuleDecl{decl: only, target: target}
			if target.kind != crossRepoTargetNone && q.ResourceName != "" {
				rk := repoAddrKey{repoID: q.OwningRepoID, addr: q.ResourceName}
				if _, exists := needResSeen[rk]; !exists {
					needResSeen[rk] = struct{}{}
					needResKeys = append(needResKeys, rk)
				}
			}
			break
		}
	}

	sort.Slice(needResKeys, func(i, j int) bool {
		if needResKeys[i].repoID != needResKeys[j].repoID {
			return needResKeys[i].repoID < needResKeys[j].repoID
		}
		return needResKeys[i].addr < needResKeys[j].addr
	})
	if len(needResKeys) > 0 {
		plan.resourceRows = make([]map[string]any, len(needResKeys))
		for i, k := range needResKeys {
			plan.resourceRows[i] = map[string]any{
				"owning_repo_id": k.repoID,
				"address":        k.addr,
			}
		}
	}
	return plan
}

// CompleteExternalModuleMatchResolution fans owning-repo declaration plans and
// filtered cross-repo resource candidates back to each query UID.
func CompleteExternalModuleMatchResolution(
	queries []TerraformStateExternalModuleMatchQuery,
	plan ExternalModuleDeclarationPlan,
	resourceCandidates []ExternalModuleResourceCandidate,
	matcher ExternalModuleSourceMatcher,
) map[string]TerraformStateExternalModuleMatchResult {
	type repoAddrKey struct{ repoID, addr string }
	resByKey := make(map[repoAddrKey]map[string]ExternalModuleResourceCandidate, len(resourceCandidates))
	for _, c := range resourceCandidates {
		if c.OwningRepoID == "" || c.Address == "" || c.TargetUID == "" {
			continue
		}
		k := repoAddrKey{repoID: c.OwningRepoID, addr: c.Address}
		if resByKey[k] == nil {
			resByKey[k] = map[string]ExternalModuleResourceCandidate{}
		}
		resByKey[k][c.TargetUID] = c
	}

	out := make(map[string]TerraformStateExternalModuleMatchResult, len(queries))
	for _, q := range queries {
		if plan.ambiguousByUID[q.UID] {
			out[q.UID] = TerraformStateExternalModuleMatchResult{Ambiguous: true}
			continue
		}
		resolved, ok := plan.resolvedByUID[q.UID]
		if !ok {
			continue
		}
		if resolved.target.kind != crossRepoTargetNone && q.ResourceName != "" {
			cands := resByKey[repoAddrKey{repoID: q.OwningRepoID, addr: q.ResourceName}]
			matched := make(map[string]ExternalModuleResourceCandidate)
			for _, c := range cands {
				if candidateMatchesCrossRepoTarget(c, resolved.target, matcher) {
					matched[c.TargetUID] = c
				}
			}
			if len(matched) > 1 {
				out[q.UID] = TerraformStateExternalModuleMatchResult{Ambiguous: true}
				continue
			}
			if len(matched) == 1 {
				for _, only := range matched {
					out[q.UID] = TerraformStateExternalModuleMatchResult{
						TargetKind:       ConfigMatchTargetResource,
						TargetUID:        only.TargetUID,
						TargetRepoID:     only.TargetRepoID,
						TargetAddress:    q.ResourceName,
						ResolutionMethod: ResolutionMethodExternalModuleResource,
					}
				}
				continue
			}
		}
		out[q.UID] = TerraformStateExternalModuleMatchResult{
			TargetKind:       ConfigMatchTargetModule,
			TargetUID:        resolved.decl.TargetUID,
			TargetRepoID:     q.OwningRepoID,
			TargetAddress:    resolved.decl.ModuleName,
			ResolutionMethod: ResolutionMethodExternalModuleDeclaration,
		}
	}
	return out
}
