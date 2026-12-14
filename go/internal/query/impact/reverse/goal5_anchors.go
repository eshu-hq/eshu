// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// IsGoal5AnchorLabel reports whether label is one of the Goal 5 graph anchors
// (Jira WorkItem, Confluence DocumentationDocument, or Vault structural nodes)
// supported by investigate_resource and trace_resource_to_code (#12264).
func IsGoal5AnchorLabel(label string) bool {
	switch label {
	case "WorkItem", "DocumentationDocument",
		"SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return true
	default:
		return false
	}
}

// Goal5SelectorPredicates returns the Cypher predicates for resolving a Goal 5
// anchor label in investigate_resource.
func Goal5SelectorPredicates(label string, exact bool) []string {
	switch label {
	case "WorkItem":
		if exact {
			return []string{"n.uid = $selector", "n.work_item_key = $selector"}
		}
		return []string{"coalesce(n.work_item_key, '') CONTAINS $selector", "coalesce(n.summary, '') CONTAINS $selector"}
	case "DocumentationDocument":
		if exact {
			return []string{"n.uid = $selector", "coalesce(n.document_id, '') = $selector", "coalesce(n.source_url, '') = $selector", "coalesce(n.title, '') = $selector"}
		}
		return []string{"coalesce(n.title, '') CONTAINS $selector", "coalesce(n.source_url, '') CONTAINS $selector"}
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy":
		if exact {
			return []string{"n.uid = $selector", "coalesce(n.vault_mount_join_key, '') = $selector"}
		}
		return []string{"coalesce(n.uid, '') CONTAINS $selector"}
	case "SecretsIAMSecretMetadataPath":
		if exact {
			return []string{"n.uid = $selector", "coalesce(n.kv_path_fingerprint, '') = $selector", "coalesce(n.vault_mount_join_key, '') = $selector"}
		}
		return []string{"coalesce(n.uid, '') CONTAINS $selector", "coalesce(n.kv_path_fingerprint, '') CONTAINS $selector"}
	default:
		return nil
	}
}

// Goal5SelectorAccessClause returns the pre-LIMIT Cypher grant clause for
// scoped callers resolving a Goal 5 anchor in investigate_resource.
func Goal5SelectorAccessClause(label string, access querycontract.RepositoryAccessFilter) string {
	if !access.Scoped() {
		return ""
	}
	direct := access.GraphConditionOnProperty("n", "repo_id")
	repoCond := access.GraphConditionOnProperty("r", "id")
	switch label {
	case "WorkItem":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)-[:LINKED_TO_REPO]->(r:Repository) WHERE " + repoCond + " })"
	case "DocumentationDocument":
		return "\n  AND (" + direct +
			" OR EXISTS { MATCH (n)-[:DOCUMENTS_REPO]->(r:Repository) WHERE " + repoCond + " })"
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return "\n  AND (" + direct + " OR n.scope_id IN $allowed_scope_ids)"
	default:
		return access.GraphPredicateOnProperty("n", "repo_id")
	}
}

// AdmittedGoal5AnchorKeys returns the subset of Goal 5 anchor keys authorized
// for access.
func AdmittedGoal5AnchorKeys(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label string,
	keys []string,
) (map[string]struct{}, error) {
	if graph == nil || len(keys) == 0 || (access.Scoped() && access.Empty()) {
		return map[string]struct{}{}, nil
	}
	if !access.Scoped() {
		admitted := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			if k != "" {
				admitted[k] = struct{}{}
			}
		}
		return admitted, nil
	}
	dedup := dedupBoundedAnchorKeys(keys)
	if len(dedup) == 0 {
		return map[string]struct{}{}, nil
	}
	var cypher string
	switch label {
	case "WorkItem":
		cypher = fmt.Sprintf(`UNWIND $keys AS k
MATCH (n:WorkItem {uid: k})-[:LINKED_TO_REPO]->(r:Repository)
WHERE %s
RETURN DISTINCT n.uid AS key
LIMIT $row_limit`, access.GraphConditionOnProperty("r", "id"))
	case "DocumentationDocument":
		cypher = fmt.Sprintf(`UNWIND $keys AS k
MATCH (n:DocumentationDocument {uid: k})-[:DOCUMENTS_REPO]->(r:Repository)
WHERE %s
RETURN DISTINCT n.uid AS key
LIMIT $row_limit`, access.GraphConditionOnProperty("r", "id"))
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		if len(access.GrantedScopeIDs()) == 0 {
			return map[string]struct{}{}, nil
		}
		cypher = fmt.Sprintf(`UNWIND $keys AS k
MATCH (n:%s {uid: k})
WHERE n.scope_id IN $allowed_scope_ids
RETURN DISTINCT n.uid AS key
LIMIT $row_limit`, label)
	default:
		return map[string]struct{}{}, nil
	}
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{
		"keys":      dedup,
		"row_limit": ownership.RowLimit,
	}))
	if err != nil {
		return nil, fmt.Errorf("goal5 ownership check %s: %w", label, err)
	}
	admitted := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if k := querycontract.StringVal(row, "key"); k != "" {
			admitted[k] = struct{}{}
		}
	}
	return admitted, nil
}

// Goal5TraceProvenance holds the bounded repository paths, consuming workloads,
// and domain context map resolved for a Goal 5 anchor.
type Goal5TraceProvenance struct {
	ContextKey string
	Context    map[string]any
	Paths      []map[string]any
	Workloads  []map[string]any
	Truncated  bool
}

// LoadGoal5TraceProvenance resolves repository provenance, workloads, and
// domain context for a WorkItem, DocumentationDocument, or Vault graph anchor.
// Vault rows are strictly metadata-only (zero secret values).
func LoadGoal5TraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label, key string,
	limit int,
) (Goal5TraceProvenance, error) {
	if graph == nil || strings.TrimSpace(key) == "" {
		return Goal5TraceProvenance{}, nil
	}
	if limit <= 0 || limit > ProvenanceFetchCeiling {
		limit = 25
	}
	switch label {
	case "WorkItem":
		return loadWorkItemTraceProvenance(ctx, graph, access, key, limit)
	case "DocumentationDocument":
		return loadDocumentationDocumentTraceProvenance(ctx, graph, access, key, limit)
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return loadVaultAnchorTraceProvenance(ctx, graph, access, label, key, limit)
	default:
		return Goal5TraceProvenance{}, nil
	}
}

func loadWorkItemTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	uid string,
	limit int,
) (Goal5TraceProvenance, error) {
	cypher := fmt.Sprintf(`
MATCH (w:WorkItem {uid: $uid})-[:LINKED_TO_REPO]->(r:Repository)
WHERE true%s
OPTIONAL MATCH (r)-[:DEFINES]->(wl:Workload)
RETURN DISTINCT r.id AS repo_id, coalesce(r.name, r.id) AS repo_name,
       coalesce(wl.id, '') AS workload_id, coalesce(wl.name, '') AS workload_name,
       coalesce(w.work_item_key, '') AS work_item_key,
       coalesce(w.project_key, '') AS project_key,
       coalesce(w.issue_type, '') AS issue_type,
       coalesce(w.status, '') AS status,
       coalesce(w.epic_key, '') AS epic_key,
       coalesce(w.summary, '') AS summary,
       coalesce(w.source_url, '') AS source_url
ORDER BY repo_name, repo_id, workload_id
LIMIT $limit`, access.GraphPredicate("r"))
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{"uid": uid, "limit": limit + 1}))
	if err != nil {
		return Goal5TraceProvenance{}, fmt.Errorf("load work item trace provenance: %w", err)
	}
	return buildGoal5Provenance("work_item_context", "LINKED_TO_REPO", "work_item_repo_link", rows, limit, func(row map[string]any) map[string]any {
		return querycontract.CompactStringMap(map[string]any{
			"uid":           uid,
			"work_item_key": querycontract.StringVal(row, "work_item_key"),
			"project_key":   querycontract.StringVal(row, "project_key"),
			"issue_type":    querycontract.StringVal(row, "issue_type"),
			"status":        querycontract.StringVal(row, "status"),
			"epic_key":      querycontract.StringVal(row, "epic_key"),
			"summary":       querycontract.StringVal(row, "summary"),
			"source_url":    querycontract.StringVal(row, "source_url"),
		})
	}), nil
}

func loadDocumentationDocumentTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	uid string,
	limit int,
) (Goal5TraceProvenance, error) {
	cypher := fmt.Sprintf(`
MATCH (d:DocumentationDocument {uid: $uid})-[:DOCUMENTS_REPO]->(r:Repository)
WHERE true%s
OPTIONAL MATCH (r)-[:DEFINES]->(wl:Workload)
RETURN DISTINCT r.id AS repo_id, coalesce(r.name, r.id) AS repo_name,
       coalesce(wl.id, '') AS workload_id, coalesce(wl.name, '') AS workload_name,
       coalesce(d.document_id, '') AS document_id,
       coalesce(d.title, '') AS title,
       coalesce(d.source_system, '') AS source_system,
       coalesce(d.source_url, '') AS source_url,
       coalesce(d.space_key, '') AS space_key,
       coalesce(d.document_class, '') AS document_class
ORDER BY repo_name, repo_id, workload_id
LIMIT $limit`, access.GraphPredicate("r"))
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{"uid": uid, "limit": limit + 1}))
	if err != nil {
		return Goal5TraceProvenance{}, fmt.Errorf("load documentation document trace provenance: %w", err)
	}
	return buildGoal5Provenance("documentation_context", "DOCUMENTS_REPO", "documentation_repo_link", rows, limit, func(row map[string]any) map[string]any {
		return querycontract.CompactStringMap(map[string]any{
			"uid":            uid,
			"document_id":    querycontract.StringVal(row, "document_id"),
			"title":          querycontract.StringVal(row, "title"),
			"source_system":  querycontract.StringVal(row, "source_system"),
			"source_url":     querycontract.StringVal(row, "source_url"),
			"space_key":      querycontract.StringVal(row, "space_key"),
			"document_class": querycontract.StringVal(row, "document_class"),
		})
	}), nil
}

func loadVaultAnchorTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label, uid string,
	limit int,
) (Goal5TraceProvenance, error) {
	if access.Scoped() && len(access.GrantedScopeIDs()) == 0 {
		return Goal5TraceProvenance{}, nil
	}
	var anchorPattern string
	switch label {
	case "SecretsIAMSecretMetadataPath":
		anchorPattern = "(n:SecretsIAMSecretMetadataPath {uid: $uid})<-[:SECRETS_IAM_GRANTS_SECRET_READ]-(:SecretsIAMVaultPolicy)<-[:SECRETS_IAM_USES_VAULT_POLICY]-(vr:SecretsIAMVaultAuthRole)"
	case "SecretsIAMVaultPolicy":
		anchorPattern = "(n:SecretsIAMVaultPolicy {uid: $uid})<-[:SECRETS_IAM_USES_VAULT_POLICY]-(vr:SecretsIAMVaultAuthRole)"
	default:
		anchorPattern = "(vr:SecretsIAMVaultAuthRole {uid: $uid}) WITH vr AS n, vr"
	}
	scopeClause := ""
	if access.Scoped() {
		scopeClause = " AND n.scope_id IN $allowed_scope_ids"
	}
	cypher := fmt.Sprintf(`
MATCH %s
WHERE true%s
MATCH (vr)<-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-(c:CloudResource)<-[:USES]-(inst:WorkloadInstance)-[:INSTANCE_OF]->(wl:Workload)<-[:DEFINES]-(r:Repository)
WHERE true%s%s
RETURN DISTINCT r.id AS repo_id, coalesce(r.name, r.id) AS repo_name,
       coalesce(wl.id, '') AS workload_id, coalesce(wl.name, '') AS workload_name,
       coalesce(n.vault_mount_join_key, vr.vault_mount_join_key, '') AS vault_mount_join_key,
       coalesce(n.kv_path_fingerprint, '') AS kv_path_fingerprint,
       coalesce(n.scope_id, vr.scope_id, '') AS scope_id
ORDER BY repo_name, repo_id, workload_id
LIMIT $limit`,
		anchorPattern,
		scopeClause,
		access.GraphPredicate("r"),
		access.GraphPredicateOnProperty("inst", "repo_id"),
	)
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{"uid": uid, "limit": limit + 1}))
	if err != nil {
		return Goal5TraceProvenance{}, fmt.Errorf("load vault trace provenance: %w", err)
	}
	return buildGoal5Provenance("vault_context", "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", "vault_secret_access_chain", rows, limit, func(row map[string]any) map[string]any {
		return querycontract.CompactStringMap(map[string]any{
			"uid":                  uid,
			"label":                label,
			"vault_mount_join_key": querycontract.StringVal(row, "vault_mount_join_key"),
			"kv_path_fingerprint":  querycontract.StringVal(row, "kv_path_fingerprint"),
			"scope_id":             querycontract.StringVal(row, "scope_id"),
		})
	}), nil
}

func buildGoal5Provenance(
	contextKey, edgeType, reason string,
	rows []map[string]any,
	limit int,
	buildCtx func(map[string]any) map[string]any,
) Goal5TraceProvenance {
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	out := Goal5TraceProvenance{
		ContextKey: contextKey,
		Truncated:  truncated,
	}
	seenRepo := map[string]struct{}{}
	seenWL := map[string]struct{}{}
	for _, row := range rows {
		if len(out.Context) == 0 {
			out.Context = buildCtx(row)
		}
		if repoID := querycontract.StringVal(row, "repo_id"); repoID != "" {
			if _, ok := seenRepo[repoID]; !ok {
				seenRepo[repoID] = struct{}{}
				out.Paths = append(out.Paths, map[string]any{
					"repo_id":   repoID,
					"repo_name": querycontract.StringVal(row, "repo_name"),
					"depth":     1,
					"hops":      []map[string]any{{"type": edgeType, "reason": reason}},
				})
			}
		}
		if wlID := querycontract.StringVal(row, "workload_id"); wlID != "" {
			if _, ok := seenWL[wlID]; !ok {
				seenWL[wlID] = struct{}{}
				out.Workloads = append(out.Workloads, querycontract.CompactStringMap(map[string]any{
					"id":        wlID,
					"name":      querycontract.StringVal(row, "workload_name"),
					"repo_id":   querycontract.StringVal(row, "repo_id"),
					"repo_name": querycontract.StringVal(row, "repo_name"),
				}))
			}
		}
	}
	return out
}

func dedupBoundedAnchorKeys(keys []string) []string {
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
		if len(out) >= deployment.ImpactAnchorCandidateLimit {
			break
		}
	}
	return out
}
