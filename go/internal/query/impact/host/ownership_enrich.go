// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"context"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const ownershipRepoMetaCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (repo:Repository {id: target_repo_id})
RETURN repo.id AS repo_id,
       coalesce(repo.name, '') AS repo_slug,
       coalesce(repo.remote_url, '') AS remote_url
ORDER BY repo.id ASC`

const ownershipCodeownersCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (repo:Repository {id: target_repo_id})-[rel:DECLARES_CODEOWNER]->(team:CodeownerTeam)
RETURN repo.id AS repo_id,
       coalesce(team.ref, team.name, '') AS owner_ref,
       coalesce(rel.order_index, 0) AS order_index
ORDER BY repo.id ASC, order_index DESC, owner_ref ASC`

const ownershipDeploymentEvidenceCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (r:Repository {id: target_repo_id})-[:HAS_DEPLOYMENT_EVIDENCE]->(a:EvidenceArtifact)
RETURN target_repo_id AS repo_id,
       coalesce(a.artifact_family, a.evidence_kind, 'deployment_evidence') AS pipeline_kind,
       coalesce(a.name, '') AS name,
       coalesce(a.path, '') AS path,
       coalesce(r.name, '') AS source_repo
ORDER BY target_repo_id ASC, path ASC, name ASC
LIMIT $limit`

// #nosec G101 -- static Cypher query literal matching CI workflow file paths, not credentials
const ownershipWorkflowFilesCypher = `UNWIND $repo_ids AS target_repo_id
MATCH (f:File {repo_id: target_repo_id})
WHERE coalesce(f.relative_path, f.path, '') STARTS WITH '.github/workflows/'
   OR coalesce(f.relative_path, f.path, '') ENDS WITH '.gitlab-ci.yml'
   OR coalesce(f.relative_path, f.path, '') ENDS WITH 'atlantis.yaml'
RETURN target_repo_id AS repo_id,
       CASE
         WHEN coalesce(f.relative_path, f.path, '') STARTS WITH '.github/workflows/' THEN 'github_actions'
         WHEN coalesce(f.relative_path, f.path, '') ENDS WITH '.gitlab-ci.yml' THEN 'gitlab_ci'
         ELSE 'atlantis'
       END AS pipeline_kind,
       coalesce(f.name, '') AS name,
       coalesce(f.relative_path, f.path, '') AS path
ORDER BY target_repo_id ASC, path ASC
LIMIT $limit`

func collectTerraformHCLHandles(
	codeRows []map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]TerraformHCLHandle, bool) {
	handles := make([]TerraformHCLHandle, 0, len(codeRows))
	seen := make(map[string]struct{}, len(codeRows))
	for _, cr := range codeRows {
		rid := strVal(cr["repo_id"])
		if rid != "" && access.Scoped() && !access.AllowsRepositoryID(rid) {
			continue
		}
		filePath := strVal(cr["file_path"])
		addr := strVal(cr["tf_address"])
		if filePath == "" && addr == "" {
			continue
		}
		key := rid + "|" + filePath + "|" + addr
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		handles = append(handles, TerraformHCLHandle{
			RepoID:       rid,
			FilePath:     filePath,
			Address:      addr,
			ResourceType: strVal(cr["tf_resource_type"]),
			LineNumber:   optIntVal(cr["line_number"]),
		})
	}
	return trimToLimit(handles, limit)
}

func resolvePrimaryOwningRepo(
	primaryRepoID string,
	repoMetaByID map[string]OwningRepository,
	authRepos []RepositoryOwnership,
) *OwningRepository {
	if primaryRepoID == "" {
		return nil
	}
	if meta, ok := repoMetaByID[primaryRepoID]; ok {
		return &meta
	}
	var slug string
	for _, r := range authRepos {
		if r.RepoID == primaryRepoID && r.Name != "" {
			slug = r.Name
			break
		}
	}
	return &OwningRepository{RepoID: primaryRepoID, RepoSlug: slug}
}

func mergeDeploymentPipelines(
	evRows, wfRows []map[string]any,
	repoMetaByID map[string]OwningRepository,
	limit int,
) ([]DeploymentPipelineRef, bool) {
	out := []DeploymentPipelineRef{}
	seen := make(map[string]struct{})
	add := func(p DeploymentPipelineRef) {
		if p.Path == "" && p.Name == "" {
			return
		}
		key := strings.ToLower(p.RepoID + "|" + p.PipelineKind + "|" + p.Path + "|" + p.Name)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	for _, row := range evRows {
		add(DeploymentPipelineRef{
			RepoID:       strVal(row["repo_id"]),
			PipelineKind: strVal(row["pipeline_kind"]),
			Name:         strVal(row["name"]),
			Path:         strVal(row["path"]),
			SourceRepo:   strVal(row["source_repo"]),
		})
	}
	for _, row := range wfRows {
		rid := strVal(row["repo_id"])
		add(DeploymentPipelineRef{
			RepoID:       rid,
			PipelineKind: strVal(row["pipeline_kind"]),
			Name:         strVal(row["name"]),
			Path:         strVal(row["path"]),
			SourceRepo:   repoMetaByID[rid].RepoSlug,
		})
	}
	trimmed, tPipes := trimToLimit(out, limit)
	return trimmed, tPipes || len(evRows) > limit || len(wfRows) > limit
}

func enrichCodeAndIaCSection(
	ctx context.Context,
	deps Dependencies,
	cand *hostCandidate,
	sec *CodeAndIaCOwnershipSection,
	repoIDs []string,
	codeRows []map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) bool {
	if sec == nil {
		return false
	}
	var truncated bool
	sec.TerraformHCLHandles, truncated = collectTerraformHCLHandles(codeRows, limit, access)

	allRepoIDs := collectAllowedOwnerRepoIDs(cand, repoIDs, access)
	if len(allRepoIDs) == 0 {
		return truncated
	}
	primaryRepoID := selectPrimaryRepoID(cand, allRepoIDs, access)

	repoMetaByID := make(map[string]OwningRepository, len(allRepoIDs))
	if metaRows, err := deps.Neo4j.Run(ctx, ownershipRepoMetaCypher, map[string]any{"repo_ids": allRepoIDs}); err != nil {
		warnHostEnrichmentErr(ctx, deps, "owning_repo", err)
	} else {
		for _, row := range metaRows {
			rid := strVal(row["repo_id"])
			if rid == "" {
				continue
			}
			slug := strVal(row["repo_slug"])
			remoteURL := strVal(row["remote_url"])
			if slug == "" {
				slug = deriveSlugFromRemoteURL(remoteURL)
			}
			repoMetaByID[rid] = OwningRepository{RepoID: rid, RepoSlug: slug, RemoteURL: remoteURL}
		}
	}
	sec.OwningRepo = resolvePrimaryOwningRepo(primaryRepoID, repoMetaByID, sec.Authoritative.Repositories)

	if ownerRows, err := deps.Neo4j.Run(ctx, ownershipCodeownersCypher, map[string]any{"repo_ids": allRepoIDs}); err != nil {
		warnHostEnrichmentErr(ctx, deps, "effective_owner", err)
	} else {
		sec.EffectiveOwner = pickEffectiveOwner(ownerRows, primaryRepoID, allRepoIDs)
	}

	evRows, evErr := deps.Neo4j.Run(ctx, ownershipDeploymentEvidenceCypher, map[string]any{"repo_ids": allRepoIDs, "limit": limit + 1})
	if evErr != nil {
		warnHostEnrichmentErr(ctx, deps, "deployment_evidence", evErr)
	}
	wfRows, wfErr := deps.Neo4j.Run(ctx, ownershipWorkflowFilesCypher, map[string]any{"repo_ids": allRepoIDs, "limit": limit + 1})
	if wfErr != nil {
		warnHostEnrichmentErr(ctx, deps, "workflow_files", wfErr)
	}
	var tPipes bool
	sec.DeploymentPipelines, tPipes = mergeDeploymentPipelines(evRows, wfRows, repoMetaByID, limit)
	truncated = truncated || tPipes

	if sec.OwningRepo != nil || sec.EffectiveOwner != "" || len(sec.TerraformHCLHandles) > 0 || len(sec.DeploymentPipelines) > 0 {
		sec.Status = statusObserved
	}
	return truncated
}

func pickEffectiveOwner(ownerRows []map[string]any, primaryRepoID string, allRepoIDs []string) string {
	ownerByRepo := make(map[string]string, len(allRepoIDs))
	for _, row := range ownerRows {
		rid := strVal(row["repo_id"])
		ref := strVal(row["owner_ref"])
		if rid != "" && ref != "" {
			if _, exists := ownerByRepo[rid]; !exists {
				ownerByRepo[rid] = ref
			}
		}
	}
	if primaryRepoID != "" && ownerByRepo[primaryRepoID] != "" {
		return ownerByRepo[primaryRepoID]
	}
	for _, rid := range allRepoIDs {
		if owner := ownerByRepo[rid]; owner != "" {
			return owner
		}
	}
	return ""
}

func collectAllowedOwnerRepoIDs(cand *hostCandidate, repoIDs []string, access querycontract.RepositoryAccessFilter) []string {
	seen := make(map[string]struct{}, len(repoIDs)+2)
	add := func(rid string) {
		rid = strings.TrimSpace(rid)
		if rid == "" {
			return
		}
		if access.Scoped() && !access.AllowsRepositoryID(rid) {
			return
		}
		seen[rid] = struct{}{}
	}
	if cand != nil {
		add(cand.OwningRepoID)
		add(cand.RepoID)
	}
	for _, rid := range repoIDs {
		add(rid)
	}
	out := make([]string, 0, len(seen))
	for rid := range seen {
		out = append(out, rid)
	}
	sort.Strings(out)
	return out
}

func selectPrimaryRepoID(cand *hostCandidate, allowed []string, access querycontract.RepositoryAccessFilter) string {
	if cand != nil {
		if cand.OwningRepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(cand.OwningRepoID)) {
			return cand.OwningRepoID
		}
		if cand.RepoID != "" && (!access.Scoped() || access.AllowsRepositoryID(cand.RepoID)) {
			return cand.RepoID
		}
	}
	if len(allowed) > 0 {
		return allowed[0]
	}
	return ""
}

func deriveSlugFromRemoteURL(remoteURL string) string {
	s := strings.TrimSpace(remoteURL)
	s = strings.TrimSuffix(s, ".git")
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
		if slash := strings.Index(s, "/"); slash >= 0 {
			return strings.Trim(s[slash+1:], "/")
		}
		return ""
	}
	if colon := strings.Index(s, ":"); colon >= 0 && !strings.Contains(s[:colon], "/") {
		return strings.Trim(s[colon+1:], "/")
	}
	return strings.Trim(s, "/")
}

func warnHostEnrichmentErr(ctx context.Context, deps Dependencies, stage string, err error) {
	trace.SpanFromContext(ctx).RecordError(err)
	if deps.Logger != nil {
		deps.Logger.WarnContext(ctx, "host blast radius ownership enrichment query failed",
			"route", Route,
			"stage", stage,
			"error", truncateString(err.Error(), 256),
		)
	}
}

func deduplicateLogSinks(sinks []LogSink) []LogSink {
	if len(sinks) < 2 {
		return sinks
	}
	out := make([]LogSink, 0, len(sinks))
	idxByKey := make(map[string]int, len(sinks))
	for _, sink := range sinks {
		key := strings.ToLower(strings.Join([]string{
			strings.TrimSpace(sink.TargetUID),
			strings.TrimSpace(sink.TargetARN),
			strings.TrimSpace(sink.TargetServiceType),
			strings.TrimSpace(sink.LogSourceType),
		}, "|"))
		if existingIdx, dup := idxByKey[key]; dup {
			merged := dedupStrings(append(out[existingIdx].LogSourceTypes, sink.LogSourceTypes...))
			sort.Strings(merged)
			out[existingIdx].LogSourceTypes = merged
			if out[existingIdx].TargetName == "" && sink.TargetName != "" {
				out[existingIdx].TargetName = sink.TargetName
			}
			if out[existingIdx].ResolutionMode == "" && sink.ResolutionMode != "" {
				out[existingIdx].ResolutionMode = sink.ResolutionMode
			}
			continue
		}
		idxByKey[key] = len(out)
		out = append(out, sink)
	}
	return out
}
