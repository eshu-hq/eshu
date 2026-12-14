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

// IsKnowledgeVaultAnchorLabel reports whether label is one of the knowledge or
// Vault graph anchors (Jira WorkItem, Confluence DocumentationDocument, or
// Vault structural nodes) supported by investigate_resource and
// trace_resource_to_code (#12264).
func IsKnowledgeVaultAnchorLabel(label string) bool {
	switch label {
	case "WorkItem", "DocumentationDocument",
		"SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return true
	default:
		return false
	}
}

// KnowledgeVaultSelectorPredicates returns the Cypher predicates for resolving
// a work-item, documentation, or Vault anchor label in investigate_resource.
// Exact predicates use bare schema-indexed properties only so Neo4j plans index
// seeks without NodeByLabelScan.
func KnowledgeVaultSelectorPredicates(label string, exact bool) []string {
	switch label {
	case "WorkItem":
		if exact {
			return []string{"n.uid = $selector", "n.work_item_key = $selector"}
		}
		return []string{"coalesce(n.work_item_key, '') CONTAINS $selector", "coalesce(n.summary, '') CONTAINS $selector"}
	case "DocumentationDocument":
		if exact {
			return []string{"n.uid = $selector", "n.source_url = $selector"}
		}
		return []string{"coalesce(n.title, '') CONTAINS $selector", "coalesce(n.source_url, '') CONTAINS $selector"}
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy":
		if exact {
			return []string{"n.uid = $selector"}
		}
		return []string{"coalesce(n.uid, '') CONTAINS $selector"}
	case "SecretsIAMSecretMetadataPath":
		if exact {
			return []string{"n.uid = $selector"}
		}
		return []string{"coalesce(n.uid, '') CONTAINS $selector", "coalesce(n.kv_path_fingerprint, '') CONTAINS $selector"}
	default:
		return nil
	}
}

// KnowledgeVaultSelectorAccessClause returns the pre-LIMIT Cypher grant clause
// for scoped callers resolving a work-item, documentation, or Vault anchor in
// investigate_resource.
func KnowledgeVaultSelectorAccessClause(label string, access querycontract.RepositoryAccessFilter) string {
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
			" OR n.scope_id IN coalesce($allowed_scope_ids, [])" +
			" OR (coalesce(n.document_id, '') <> '' AND EXISTS { MATCH (s:DocumentationSection)-[:DOCUMENTS_REPO]->(r:Repository) WHERE s.uid STARTS WITH ('docsection:' + n.document_id + '|') AND s.scope_id = n.scope_id AND " + repoCond + " })" +
			" OR EXISTS { MATCH (n)-[:REFERENCES_WORK_ITEM]->(:WorkItem)-[:LINKED_TO_REPO]->(r:Repository) WHERE " + repoCond + " })"
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return "\n  AND (" + direct + " OR n.scope_id IN coalesce($allowed_scope_ids, []))"
	default:
		return access.GraphPredicateOnProperty("n", "repo_id")
	}
}

// AdmittedKnowledgeVaultAnchorKeys returns the subset of work-item,
// documentation, or Vault anchor keys authorized for access.
func AdmittedKnowledgeVaultAnchorKeys(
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
		repoCond := access.GraphConditionOnProperty("r", "id")
		cypher = fmt.Sprintf(`UNWIND $keys AS k
MATCH (d:DocumentationDocument {uid: k})
WHERE d.scope_id IN coalesce($allowed_scope_ids, [])
   OR (coalesce(d.document_id, '') <> '' AND EXISTS {
     MATCH (s:DocumentationSection)-[:DOCUMENTS_REPO]->(r:Repository)
     WHERE s.uid STARTS WITH ('docsection:' + d.document_id + '|')
       AND s.scope_id = d.scope_id
       AND %s
   })
   OR EXISTS {
     MATCH (d)-[:REFERENCES_WORK_ITEM]->(:WorkItem)-[:LINKED_TO_REPO]->(r:Repository)
     WHERE %s
   }
RETURN DISTINCT d.uid AS key
LIMIT $row_limit`, repoCond, repoCond)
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
		return nil, fmt.Errorf("knowledge/vault ownership check %s: %w", label, err)
	}
	admitted := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if k := querycontract.StringVal(row, "key"); k != "" {
			admitted[k] = struct{}{}
		}
	}
	return admitted, nil
}

// KnowledgeVaultTraceProvenance holds the bounded repository paths, consuming
// workloads, and domain context map resolved for a work-item, documentation, or
// Vault anchor.
type KnowledgeVaultTraceProvenance struct {
	ContextKey string
	Context    map[string]any
	Paths      []map[string]any
	Workloads  []map[string]any
	Truncated  bool
}

// LoadKnowledgeVaultTraceProvenance resolves repository provenance, workloads,
// and domain context for a WorkItem, DocumentationDocument, or Vault graph
// anchor. Vault rows are strictly metadata-only (zero secret values).
func LoadKnowledgeVaultTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	label, key string,
	limit int,
) (KnowledgeVaultTraceProvenance, error) {
	if graph == nil || strings.TrimSpace(key) == "" {
		return KnowledgeVaultTraceProvenance{}, nil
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
		return KnowledgeVaultTraceProvenance{}, nil
	}
}

func loadWorkItemTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	uid string,
	limit int,
) (KnowledgeVaultTraceProvenance, error) {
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
		return KnowledgeVaultTraceProvenance{}, fmt.Errorf("load work item trace provenance: %w", err)
	}
	return buildKnowledgeVaultProvenance("work_item_context", "LINKED_TO_REPO", "work_item_repo_link", rows, limit, func(row map[string]any) map[string]any {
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
) (KnowledgeVaultTraceProvenance, error) {
	cypher := fmt.Sprintf(`
CALL {
  MATCH (d:DocumentationDocument {uid: $uid})
  WHERE coalesce(d.document_id, '') <> ''
  MATCH (s:DocumentationSection)-[:DOCUMENTS_REPO]->(r:Repository)
  WHERE s.uid STARTS WITH ('docsection:' + d.document_id + '|')
    AND s.scope_id = d.scope_id%s
  RETURN d, r
  UNION
  MATCH (d:DocumentationDocument {uid: $uid})-[:REFERENCES_WORK_ITEM]->(:WorkItem)-[:LINKED_TO_REPO]->(r:Repository)
  WHERE true%s
  RETURN d, r
}
OPTIONAL MATCH (r)-[:DEFINES]->(wl:Workload)
RETURN DISTINCT r.id AS repo_id, coalesce(r.name, r.id) AS repo_name,
       coalesce(wl.id, '') AS workload_id, coalesce(wl.name, '') AS workload_name,
       coalesce(d.document_id, '') AS document_id,
       coalesce(d.title, '') AS title,
       coalesce(d.source_system, '') AS source_system,
       coalesce(d.source_url, '') AS source_url,
       coalesce(d.space_key, '') AS space_key,
       coalesce(d.document_class, d.document_type, '') AS document_class
ORDER BY repo_name, repo_id, workload_id
LIMIT $limit`, access.GraphPredicate("r"), access.GraphPredicate("r"))
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{"uid": uid, "limit": limit + 1}))
	if err != nil {
		return KnowledgeVaultTraceProvenance{}, fmt.Errorf("load documentation document trace provenance: %w", err)
	}
	return buildKnowledgeVaultProvenance("documentation_context", "DOCUMENTS_REPO", "documentation_repo_link", rows, limit, func(row map[string]any) map[string]any {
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
) (KnowledgeVaultTraceProvenance, error) {
	if access.Scoped() && len(access.GrantedScopeIDs()) == 0 {
		return KnowledgeVaultTraceProvenance{}, nil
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
	repoPred := access.GraphPredicate("r")
	instPred := access.GraphPredicateOnProperty("inst", "repo_id")
	cypher := fmt.Sprintf(`
MATCH %s
WHERE true%s
WITH n, vr
CALL {
  WITH vr
  MATCH (vr)<-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-(c:CloudResource)<-[:USES]-(inst:WorkloadInstance)-[:INSTANCE_OF]->(wl:Workload)<-[:DEFINES]-(r:Repository)
  WHERE true%s%s
  RETURN r, wl
  UNION
  WITH vr
  MATCH (vr)<-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-(sa:SecretsIAMServiceAccount)<-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]-(k:KubernetesWorkload)-[:BINDS_LIVE_WORKLOAD]->(inst:WorkloadInstance)-[:INSTANCE_OF]->(wl:Workload)<-[:DEFINES]-(r:Repository)
  WHERE true%s%s
  RETURN r, wl
  UNION
  WITH vr
  MATCH (vr)<-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]-(c:CloudResource)<-[:SECRETS_IAM_ASSUMES_IAM_ROLE]-(sa:SecretsIAMServiceAccount)<-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]-(k:KubernetesWorkload)-[:BINDS_LIVE_WORKLOAD]->(inst:WorkloadInstance)-[:INSTANCE_OF]->(wl:Workload)<-[:DEFINES]-(r:Repository)
  WHERE true%s%s
  RETURN r, wl
}
RETURN DISTINCT r.id AS repo_id, coalesce(r.name, r.id) AS repo_name,
       coalesce(wl.id, '') AS workload_id, coalesce(wl.name, '') AS workload_name,
       coalesce(n.vault_mount_join_key, vr.vault_mount_join_key, '') AS vault_mount_join_key,
       coalesce(n.kv_path_fingerprint, '') AS kv_path_fingerprint,
       coalesce(n.scope_id, vr.scope_id, '') AS scope_id
ORDER BY repo_name, repo_id, workload_id
LIMIT $limit`,
		anchorPattern,
		scopeClause,
		repoPred, instPred,
		repoPred, instPred,
		repoPred, instPred,
	)
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{"uid": uid, "limit": limit + 1}))
	if err != nil {
		return KnowledgeVaultTraceProvenance{}, fmt.Errorf("load vault trace provenance: %w", err)
	}
	return buildKnowledgeVaultProvenance("vault_context", "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE", "vault_secret_access_chain", rows, limit, func(row map[string]any) map[string]any {
		return querycontract.CompactStringMap(map[string]any{
			"uid":                  uid,
			"label":                label,
			"vault_mount_join_key": querycontract.StringVal(row, "vault_mount_join_key"),
			"kv_path_fingerprint":  querycontract.StringVal(row, "kv_path_fingerprint"),
			"scope_id":             querycontract.StringVal(row, "scope_id"),
		})
	}), nil
}

func buildKnowledgeVaultProvenance(
	contextKey, edgeType, reason string,
	rows []map[string]any,
	limit int,
	buildCtx func(map[string]any) map[string]any,
) KnowledgeVaultTraceProvenance {
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	out := KnowledgeVaultTraceProvenance{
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
