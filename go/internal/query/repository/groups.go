// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	repositoryGroupSourceDependencyCluster = "dependency_cluster"
	repositoryGroupSourceDependencyFlag    = "repository_dependency_flag"
	repositoryGroupSourceSlugNamespace     = "repo_slug_namespace"
	repositoryGroupSourceRemoteOwner       = "remote_url_owner"
	repositoryGroupSourceMissing           = "missing_evidence"
	repositoryGroupTruthDerived            = "derived"
	repositoryGroupTruthMissing            = "missing_evidence"
	repositoryGroupMissingReason           = "repository_group_evidence_missing"
)

type repositoryGroupEvidence struct {
	Key    string
	Source string
	Truth  string
	Kind   string
	Reason string
}

func decorateRepositoryGroupEvidence(repo map[string]any) map[string]any {
	evidence := deriveRepositoryGroupEvidence(repo)
	repo["group_key"] = evidence.Key
	repo["group_source"] = evidence.Source
	repo["group_truth"] = evidence.Truth
	repo["group_kind"] = evidence.Kind
	repo["group_reason"] = evidence.Reason
	return repo
}

func deriveRepositoryGroupEvidence(repo map[string]any) repositoryGroupEvidence {
	if querycontract.BoolVal(repo, "is_dependency") {
		return repositoryGroupEvidence{
			Key:    "Dependencies",
			Source: repositoryGroupSourceDependencyFlag,
			Truth:  repositoryGroupTruthDerived,
			Kind:   "dependency",
			Reason: "repository is marked as a dependency in the repository catalog",
		}
	}
	if namespace := repositorySlugNamespace(querycontract.StringVal(repo, "repo_slug")); namespace != "" {
		return repositoryGroupEvidence{
			Key:    titleRepositoryGroup(namespace),
			Source: repositoryGroupSourceSlugNamespace,
			Truth:  repositoryGroupTruthDerived,
			Kind:   "source",
			Reason: "derived from the first source-backed repository slug namespace",
		}
	}
	if owner := repositoryRemoteOwner(querycontract.StringVal(repo, "remote_url")); owner != "" {
		return repositoryGroupEvidence{
			Key:    titleRepositoryGroup(owner),
			Source: repositoryGroupSourceRemoteOwner,
			Truth:  repositoryGroupTruthDerived,
			Kind:   "source",
			Reason: "derived from the org/owner segment of the git remote URL",
		}
	}
	return repositoryGroupEvidence{
		Source: repositoryGroupSourceMissing,
		Truth:  repositoryGroupTruthMissing,
		Kind:   "unknown",
		Reason: "no source-backed repository group evidence is available",
	}
}

func repositorySlugNamespace(slug string) string {
	for _, part := range strings.Split(slug, "/") {
		part = strings.TrimSpace(part)
		if part != "" {
			return part
		}
	}
	return ""
}

// repositoryRemoteOwner returns the org/owner namespace derived from a git remote
// URL. It normalizes SSH and HTTPS remotes through the canonical repository
// identity parser, then takes the first path segment (the org or owner). A remote
// with no owner segment (single-component path, or unparsable) returns "" so the
// caller falls through to the honest missing-evidence bucket.
func repositoryRemoteOwner(remoteURL string) string {
	slug := repositoryidentity.RepoSlugFromRemoteURL(remoteURL)
	parts := strings.Split(slug, "/")
	if len(parts) < 2 {
		return ""
	}
	return repositorySlugNamespace(slug)
}

func titleRepositoryGroup(value string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	for i, part := range parts {
		if part == "" {
			continue
		}
		runes := []rune(part)
		parts[i] = strings.ToUpper(string(runes[:1])) + strings.ToLower(string(runes[1:]))
	}
	return strings.Join(parts, " ")
}

func repositoryGroupEvidenceMissing(repos []map[string]any) bool {
	for _, repo := range repos {
		if querycontract.StringVal(repo, "group_source") == repositoryGroupSourceMissing {
			return true
		}
	}
	return false
}

// decorateRepositoryListPage applies the full-projection decoration to one
// repository list page in place: group evidence (dependency clusters keyed by
// hub display name, #12678) and the role summary. It returns the page's extra
// partial reasons: the dependency-edge disclosure plus the role-summary one.
// graph may be nil (the content-only path); then no cluster or hub read runs.
func decorateRepositoryListPage(
	ctx context.Context,
	logger *slog.Logger,
	graph querycontract.GraphQuery,
	content querycontract.ContentStore,
	access querycontract.RepositoryAccessFilter,
	repos []map[string]any,
	evidence repositoryDependencyEvidence,
) []string {
	if graph != nil {
		hubNames := resolveRepositoryClusterHubNames(ctx, logger, graph, access, repos, evidence.Clusters)
		for _, repo := range repos {
			decorateRepositoryGroupEvidenceWithClusters(repo, evidence.Clusters, hubNames)
		}
	}
	reasons := append([]string(nil), evidence.ExtraPartialReasons...)
	summary := loadRepositoryRoleSummary(ctx, logger, graph, content, access, repos)
	for _, repo := range repos {
		applyRepositoryRoleSummary(repo, summary)
	}
	if summary.incomplete {
		reasons = append(reasons, repositoryRoleSummaryIncompleteReason)
	}
	return reasons
}

// repositoryClusterDisplayName names a dependency cluster for group_key: the
// hub's repository name when known, else the hub id without its
// "repository:" prefix, so the key is never an opaque internal id.
func repositoryClusterDisplayName(hubID string, names map[string]string) string {
	if name := strings.TrimSpace(names[hubID]); name != "" {
		return name
	}
	return strings.TrimPrefix(hubID, "repository:")
}

// repositoryClusterHubNameCypher looks up the names of hub repositories that
// are not on the current page. It is anchored on Repository.id per UNWIND
// element and, for a scoped caller, carries the grant predicate (the hub of a
// scoped component is already inside the grant, because the scoped edge read
// admits only in-grant edges; the predicate keeps that true by construction).
func repositoryClusterHubNameCypher(access querycontract.RepositoryAccessFilter) string {
	where := ""
	if access.Scoped() {
		where = "\n\t\tWHERE " + access.GraphCondition("r")
	}
	return fmt.Sprintf(`
		UNWIND $ids AS hub_id
		MATCH (r:Repository {id: hub_id})%s
		RETURN r.id AS id, r.name AS name
	`, where)
}

// resolveRepositoryClusterHubNames returns display names for the hubs of the
// qualifying (within repositoryDependencyClusterMaxSize) clusters that have a
// member on this page. Names come from the page rows first; the remaining
// hubs, at most one per page row, are read in one batched lookup. A failed
// lookup is logged on the dependency_cluster_hubs stage and leaves those hubs
// to the prefix-stripped id fallback: group membership is unaffected.
func resolveRepositoryClusterHubNames(
	ctx context.Context,
	logger *slog.Logger,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	repos []map[string]any,
	clusters map[string]repositoryDependencyCluster,
) map[string]string {
	names := make(map[string]string)
	if len(clusters) == 0 {
		return names
	}
	pageNames := make(map[string]string, len(repos))
	for _, repo := range repos {
		pageNames[querycontract.StringVal(repo, "id")] = querycontract.StringVal(repo, "name")
	}
	missing := make([]string, 0)
	wanted := make(map[string]struct{})
	for _, repo := range repos {
		cluster, ok := clusters[querycontract.StringVal(repo, "id")]
		if !ok || cluster.Size > repositoryDependencyClusterMaxSize {
			continue
		}
		if _, done := wanted[cluster.HubID]; done {
			continue
		}
		wanted[cluster.HubID] = struct{}{}
		if name := strings.TrimSpace(pageNames[cluster.HubID]); name != "" {
			names[cluster.HubID] = name
			continue
		}
		missing = append(missing, cluster.HubID)
	}
	if len(missing) == 0 || graph == nil {
		return names
	}
	sort.Strings(missing)
	timer := startRepositoryQueryStage(ctx, logger, "repository_list", "", "dependency_cluster_hubs")
	rows, err := graph.Run(ctx, repositoryClusterHubNameCypher(access), access.GraphParams(map[string]any{"ids": missing}))
	timer.Done(ctx, slog.Int("hub_lookup_count", len(missing)), slog.Int("row_count", len(rows)), slog.Bool("error", err != nil))
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "repository list hub-name lookup failed; cluster keys use hub ids",
				telemetry.EventAttr("repository_query.dependency_cluster_hubs_degraded"),
				slog.Int("hub_lookup_count", len(missing)))
		}
		return names
	}
	for _, row := range rows {
		id := querycontract.StringVal(row, "id")
		if _, ok := wanted[id]; !ok {
			continue
		}
		if name := strings.TrimSpace(querycontract.StringVal(row, "name")); name != "" {
			names[id] = name
		}
	}
	return names
}
