// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/doctruth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// This file hosts the pure supply-chain image-reference helpers behind the
// service story (Issue #6060, lane B B4). They moved here from the query
// root (service_story_supply_chain.go), whose *Handler evidence
// method must stay in package entity: Go requires methods to live with their
// receiver type. The staying enricher and the service-story seam keep
// working through the exported homes. Bodies are unchanged modulo package
// qualifiers and the export renames below.

// StorySupplyChainImagePackage returns the image package the supply
// chain enricher attached to the workload context, if any. Pinned by the
// staying service-story seam (service_story_seam.go) and the code-to-runtime
// trace path in this package.
func StorySupplyChainImagePackage(workloadContext map[string]any) map[string]any {
	return querycontract.MapValue(querycontract.MapValue(workloadContext, "supply_chain_evidence"), "image_package")
}

// StoryMatchedImageRef extracts a container image reference from a
// deployment-evidence row when the row's kind marks it as image-shaped.
// Pinned by the staying deployment-image collector
// (service_story_supply_chain.go) and the code-to-runtime trace path in
// this package.
func StoryMatchedImageRef(row map[string]any) string {
	value := strings.TrimSpace(querycontract.StringVal(row, "matched_value"))
	if value == "" {
		return ""
	}
	kind := strings.ToLower(strings.Join([]string{
		querycontract.StringVal(row, "evidence_kind"),
		querycontract.StringVal(row, "artifact_family"),
		querycontract.StringVal(row, "extractor"),
	}, " "))
	if strings.Contains(kind, "image") || strings.Contains(kind, "oci") {
		return value
	}
	if ref := serviceStoryExplicitImageRef(value); ref != "" {
		return ref
	}
	if strings.Contains(kind, "helm") {
		return serviceStoryRegistryImageRepository(value)
	}
	return ""
}

func serviceStoryExplicitImageRef(raw string) string {
	ref := doctruth.NormalizeContainerImageRefClaim(raw)
	if ref == "" {
		return ""
	}
	repository := ref
	if digestIndex := strings.Index(repository, "@sha256:"); digestIndex >= 0 {
		repository = repository[:digestIndex]
	} else if tagIndex := strings.LastIndex(repository, ":"); tagIndex >= 0 {
		repository = repository[:tagIndex]
	}
	if !strings.Contains(repository, "/") && !strings.Contains(repository, ".") {
		return ""
	}
	return ref
}

func serviceStoryRegistryImageRepository(raw string) string {
	repository := strings.Trim(strings.TrimSpace(raw), `"'`)
	if repository == "" ||
		strings.ContainsAny(repository, " \t\n\r${}") ||
		strings.Contains(repository, "://") ||
		strings.Contains(repository, "@") {
		return ""
	}
	if tagIndex := strings.LastIndex(repository, ":"); tagIndex >= 0 {
		if tagIndex > strings.LastIndex(repository, "/") {
			return ""
		}
	}
	parts := strings.Split(repository, "/")
	if len(parts) < 2 {
		return ""
	}
	registry := parts[0]
	if !strings.Contains(registry, ".") && !strings.Contains(registry, ":") && !strings.EqualFold(registry, "localhost") {
		return ""
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".yaml") || strings.HasSuffix(part, ".yml") {
			return ""
		}
	}
	return repository
}

func storySupplyChainPostureSummary(posture map[string]any) string {
	failed := map[string]bool{}
	for _, name := range querycontract.StringSliceVal(posture, "read_errors") {
		failed[name] = true
	}
	parts := make([]string, 0, 5)
	if dep := querycontract.MapValue(posture, "dependabot_alerts"); len(dep) > 0 && !failed["dependabot_alerts"] {
		parts = append(parts, fmt.Sprintf("%d dependabot alert(s) (%d open)", querycontract.IntVal(dep, "total"), querycontract.IntVal(dep, "open")))
	} else if failed["dependabot_alerts"] {
		parts = append(parts, "dependabot alerts unavailable")
	}
	if code := querycontract.MapValue(posture, "code_scanning_alerts"); len(code) > 0 && !failed["code_scanning_alerts"] {
		parts = append(parts, fmt.Sprintf("%d code scanning alert(s) (%d open)", querycontract.IntVal(code, "total"), querycontract.IntVal(code, "open")))
	} else if failed["code_scanning_alerts"] {
		parts = append(parts, "code scanning alerts unavailable")
	}
	if secret := querycontract.MapValue(posture, "secret_scanning_alerts"); len(secret) > 0 && !failed["secret_scanning_alerts"] {
		parts = append(parts, fmt.Sprintf("%d secret scanning alert(s) (%d open, metadata-only)", querycontract.IntVal(secret, "total"), querycontract.IntVal(secret, "open")))
	} else if failed["secret_scanning_alerts"] {
		parts = append(parts, "secret scanning alerts unavailable")
	}
	if cve := querycontract.MapValue(posture, "cve_impact"); len(cve) > 0 && !failed["cve_impact"] {
		parts = append(parts, fmt.Sprintf("%d CVE finding(s) (%d KEV, %d reachable)", querycontract.IntVal(cve, "total_findings"), querycontract.IntVal(cve, "kev_findings"), querycontract.IntVal(cve, "reachable_findings")))
	} else if failed["cve_impact"] {
		parts = append(parts, "CVE impact unavailable")
	}
	if pkgs := querycontract.MapValue(posture, "package_dependencies"); len(pkgs) > 0 && !failed["package_dependencies"] {
		parts = append(parts, fmt.Sprintf("%d SBOM component(s)", querycontract.IntVal(pkgs, "total_components")))
	} else if failed["package_dependencies"] {
		parts = append(parts, "SBOM components unavailable")
	}
	if len(parts) == 0 {
		if querycontract.StringVal(posture, "status") == "read_failed" {
			return "supply-chain posture unavailable"
		}
		return "no supply-chain posture signals available"
	}
	return strings.Join(parts, ", ")
}

const (
	// LimitationUncorrelatedCloudResourcesWithheldForScopedToken is emitted on
	// service-story responses when uncorrelated cloud candidates are withheld
	// for a scoped caller (Fork 2b).
	// #nosec G101 -- static limitation identifier whose name contains "Token", not a credential literal
	LimitationUncorrelatedCloudResourcesWithheldForScopedToken = "uncorrelated_cloud_resources_withheld_for_scoped_token"
	// LimitationVaultAccessPathsRequireUnscopedOrScopeGrant is emitted on
	// service-story responses when Vault secret access paths are withheld for
	// a scoped caller without a granted scope_id (Fork 2b).
	LimitationVaultAccessPathsRequireUnscopedOrScopeGrant = "vault_access_paths_require_unscoped_or_scope_grant"
)

func enrichServiceStoryKnowledgeVaultContext(
	ctx context.Context,
	graph querycontract.GraphQuery,
	workloadContext map[string]any,
	opts QueryEnrichmentOptions,
	operation, serviceName, repoID string,
) {
	if graph == nil || repoID == "" {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	workloadID := querycontract.SafeStr(workloadContext, "id")

	// 1. Vault secret access paths (Fork 2b: withhold when scoped without scope_id grant; ZERO secret values!).
	vaultTimer := StartServiceQueryStage(ctx, opts.Logger, operation, serviceName, repoID, "vault_access_paths")
	if access.Scoped() && len(access.GrantedScopeIDs()) == 0 {
		appendWorkloadLimitationOnce(workloadContext, LimitationVaultAccessPathsRequireUnscopedOrScopeGrant)
		opts.Instruments.RecordServiceStorySectionWithheld(ctx, "vault_access_paths", LimitationVaultAccessPathsRequireUnscopedOrScopeGrant)
		vaultTimer.Done(ctx, slog.Bool("withheld", true), slog.Int("row_count", 0))
	} else {
		vaultPaths, vaultErr := loadServiceVaultAccessPaths(ctx, graph, access, repoID, workloadID, serviceStoryItemLimit)
		if vaultErr != nil {
			trace.SpanFromContext(ctx).RecordError(vaultErr)
			if opts.Logger != nil {
				opts.Logger.WarnContext(ctx, "service story vault access paths read failed",
					telemetry.FailureClassAttr("vault_access_paths_read_failed"),
					"repo_id", repoID,
				)
			}
		} else if len(vaultPaths) > 0 {
			workloadContext["vault_access_paths"] = vaultPaths
		}
		vaultTimer.Done(ctx, slog.Int("row_count", len(vaultPaths)), slog.Bool("error", vaultErr != nil))
	}

	// 2. Jira work items (epics/issues) linked to the service's repository.
	wiTimer := StartServiceQueryStage(ctx, opts.Logger, operation, serviceName, repoID, "work_items")
	workItems, wiErr := loadServiceWorkItems(ctx, graph, access, repoID, serviceStoryItemLimit)
	if wiErr != nil {
		trace.SpanFromContext(ctx).RecordError(wiErr)
		if opts.Logger != nil {
			opts.Logger.WarnContext(ctx, "service story work items read failed",
				telemetry.FailureClassAttr("work_items_read_failed"),
				"repo_id", repoID,
			)
		}
	} else if len(workItems) > 0 {
		workloadContext["work_items"] = workItems
	}
	wiTimer.Done(ctx, slog.Int("row_count", len(workItems)), slog.Bool("error", wiErr != nil))

	// 3. Confluence runbooks and documentation documents linked to the repository.
	docTimer := StartServiceQueryStage(ctx, opts.Logger, operation, serviceName, repoID, "documentation_documents")
	docs, docErr := loadServiceDocumentationDocuments(ctx, graph, access, repoID, serviceStoryItemLimit)
	if docErr != nil {
		trace.SpanFromContext(ctx).RecordError(docErr)
		if opts.Logger != nil {
			opts.Logger.WarnContext(ctx, "service story documentation documents read failed",
				telemetry.FailureClassAttr("documentation_documents_read_failed"),
				"repo_id", repoID,
			)
		}
	} else if len(docs) > 0 {
		workloadContext["documentation_documents"] = docs
	}
	docTimer.Done(ctx, slog.Int("row_count", len(docs)), slog.Bool("error", docErr != nil))
}

func loadServiceVaultAccessPaths(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	repoID, workloadID string,
	limit int,
) ([]map[string]any, error) {
	if workloadID == "" {
		return nil, nil
	}
	scopeClause := ""
	if access.Scoped() {
		scopeClause = " AND vr.scope_id IN $allowed_scope_ids AND sp.scope_id IN $allowed_scope_ids"
	}
	cypher := fmt.Sprintf(`
CALL {
  MATCH (repo:Repository {id: $repo_id})-[:DEFINES]->(w:Workload {id: $workload_id})<-[:INSTANCE_OF]-(inst:WorkloadInstance)-[:USES]->(c:CloudResource)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(vr:SecretsIAMVaultAuthRole)-[:SECRETS_IAM_USES_VAULT_POLICY]->(vp:SecretsIAMVaultPolicy)-[:SECRETS_IAM_GRANTS_SECRET_READ]->(sp:SecretsIAMSecretMetadataPath)
  WHERE true%s%s%s
  RETURN vr.uid AS vault_auth_role_uid,
         coalesce(vr.vault_mount_join_key, '') AS vault_auth_mount_join_key,
         vp.uid AS vault_policy_uid,
         sp.uid AS secret_path_uid,
         coalesce(sp.vault_mount_join_key, '') AS vault_mount_join_key,
         coalesce(sp.kv_path_fingerprint, '') AS kv_path_fingerprint,
         coalesce(sp.scope_id, vr.scope_id, '') AS scope_id,
         coalesce(sp.evidence_source, '') AS evidence_source,
         'cloud_principal' AS bridge_basis
  UNION
  MATCH (repo:Repository {id: $repo_id})-[:DEFINES]->(w:Workload {id: $workload_id})<-[:INSTANCE_OF]-(inst:WorkloadInstance)<-[:BINDS_LIVE_WORKLOAD]-(k:KubernetesWorkload)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(sa:SecretsIAMServiceAccount)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(vr:SecretsIAMVaultAuthRole)-[:SECRETS_IAM_USES_VAULT_POLICY]->(vp:SecretsIAMVaultPolicy)-[:SECRETS_IAM_GRANTS_SECRET_READ]->(sp:SecretsIAMSecretMetadataPath)
  WHERE true%s%s%s
  RETURN vr.uid AS vault_auth_role_uid,
         coalesce(vr.vault_mount_join_key, '') AS vault_auth_mount_join_key,
         vp.uid AS vault_policy_uid,
         sp.uid AS secret_path_uid,
         coalesce(sp.vault_mount_join_key, '') AS vault_mount_join_key,
         coalesce(sp.kv_path_fingerprint, '') AS kv_path_fingerprint,
         coalesce(sp.scope_id, vr.scope_id, '') AS scope_id,
         coalesce(sp.evidence_source, '') AS evidence_source,
         'kubernetes_service_account' AS bridge_basis
  UNION
  MATCH (repo:Repository {id: $repo_id})-[:DEFINES]->(w:Workload {id: $workload_id})<-[:INSTANCE_OF]-(inst:WorkloadInstance)<-[:BINDS_LIVE_WORKLOAD]-(k:KubernetesWorkload)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(sa:SecretsIAMServiceAccount)-[:SECRETS_IAM_ASSUMES_IAM_ROLE]->(c:CloudResource)-[:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(vr:SecretsIAMVaultAuthRole)-[:SECRETS_IAM_USES_VAULT_POLICY]->(vp:SecretsIAMVaultPolicy)-[:SECRETS_IAM_GRANTS_SECRET_READ]->(sp:SecretsIAMSecretMetadataPath)
  WHERE true%s%s%s
  RETURN vr.uid AS vault_auth_role_uid,
         coalesce(vr.vault_mount_join_key, '') AS vault_auth_mount_join_key,
         vp.uid AS vault_policy_uid,
         sp.uid AS secret_path_uid,
         coalesce(sp.vault_mount_join_key, '') AS vault_mount_join_key,
         coalesce(sp.kv_path_fingerprint, '') AS kv_path_fingerprint,
         coalesce(sp.scope_id, vr.scope_id, '') AS scope_id,
         coalesce(sp.evidence_source, '') AS evidence_source,
         'kubernetes_cloud_identity' AS bridge_basis
}
RETURN DISTINCT vault_auth_role_uid, vault_auth_mount_join_key, vault_policy_uid,
       secret_path_uid, vault_mount_join_key, kv_path_fingerprint, scope_id,
       evidence_source, bridge_basis
ORDER BY secret_path_uid, vault_policy_uid, vault_auth_role_uid
LIMIT $limit`,
		access.GraphPredicate("repo"), access.GraphPredicateOnProperty("inst", "repo_id"), scopeClause,
		access.GraphPredicate("repo"), access.GraphPredicateOnProperty("inst", "repo_id"), scopeClause,
		access.GraphPredicate("repo"), access.GraphPredicateOnProperty("inst", "repo_id"), scopeClause,
	)
	params := access.GraphParams(map[string]any{
		"repo_id":     repoID,
		"workload_id": workloadID,
		"limit":       limit,
	})
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := querycontract.CompactStringMap(map[string]any{
			"vault_auth_role_uid":       querycontract.StringVal(row, "vault_auth_role_uid"),
			"vault_auth_mount_join_key": querycontract.StringVal(row, "vault_auth_mount_join_key"),
			"vault_policy_uid":          querycontract.StringVal(row, "vault_policy_uid"),
			"secret_path_uid":           querycontract.StringVal(row, "secret_path_uid"),
			"vault_mount_join_key":      querycontract.StringVal(row, "vault_mount_join_key"),
			"kv_path_fingerprint":       querycontract.StringVal(row, "kv_path_fingerprint"),
			"scope_id":                  querycontract.StringVal(row, "scope_id"),
			"evidence_source":           querycontract.StringVal(row, "evidence_source"),
			"bridge_basis":              querycontract.StringVal(row, "bridge_basis"),
		})
		if len(item) > 0 {
			out = append(out, item)
		}
	}
	return out, nil
}

func loadServiceWorkItems(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	repoID string,
	limit int,
) ([]map[string]any, error) {
	cypher := fmt.Sprintf(`
MATCH (r:Repository {id: $repo_id})<-[:LINKED_TO_REPO]-(wi:WorkItem)
WHERE true%s
OPTIONAL MATCH (wi)-[:CHILD_OF]->(parent:WorkItem)
RETURN DISTINCT wi.uid AS uid,
       coalesce(wi.work_item_key, '') AS work_item_key,
       coalesce(wi.project_key, '') AS project_key,
       coalesce(wi.issue_type, '') AS issue_type,
       coalesce(wi.status, '') AS status,
       coalesce(wi.priority, '') AS priority,
       coalesce(wi.summary, '') AS summary,
       coalesce(wi.epic_key, parent.work_item_key, '') AS epic_key,
       coalesce(wi.parent_key, parent.work_item_key, '') AS parent_key,
       coalesce(wi.source_url, '') AS source_url,
       coalesce(wi.provider, '') AS provider,
       coalesce(wi.scope_id, '') AS scope_id
ORDER BY work_item_key, uid
LIMIT $limit`, access.GraphPredicate("r"))
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{
		"repo_id": repoID,
		"limit":   limit,
	}))
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := querycontract.CompactStringMap(map[string]any{
			"uid":           querycontract.StringVal(row, "uid"),
			"work_item_key": querycontract.StringVal(row, "work_item_key"),
			"project_key":   querycontract.StringVal(row, "project_key"),
			"issue_type":    querycontract.StringVal(row, "issue_type"),
			"status":        querycontract.StringVal(row, "status"),
			"priority":      querycontract.StringVal(row, "priority"),
			"summary":       querycontract.StringVal(row, "summary"),
			"epic_key":      querycontract.StringVal(row, "epic_key"),
			"parent_key":    querycontract.StringVal(row, "parent_key"),
			"source_url":    querycontract.StringVal(row, "source_url"),
			"provider":      querycontract.StringVal(row, "provider"),
			"scope_id":      querycontract.StringVal(row, "scope_id"),
		})
		if len(item) > 0 {
			out = append(out, item)
		}
	}
	return out, nil
}

func loadServiceDocumentationDocuments(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	repoID string,
	limit int,
) ([]map[string]any, error) {
	cypher := fmt.Sprintf(`
CALL {
  MATCH (r:Repository {id: $repo_id})<-[:DOCUMENTS_REPO]-(s:DocumentationSection)
  WHERE true%s
    AND coalesce(s.document_id, '') <> ''
  MATCH (doc:DocumentationDocument {uid: 'docdocument:' + s.document_id})
  WHERE doc.scope_id = s.scope_id
  RETURN doc
  UNION
  MATCH (r:Repository {id: $repo_id})<-[:LINKED_TO_REPO]-(:WorkItem)<-[:REFERENCES_WORK_ITEM]-(doc:DocumentationDocument)
  WHERE true%s
  RETURN doc
}
RETURN DISTINCT doc.uid AS uid,
       coalesce(doc.document_id, '') AS document_id,
       coalesce(doc.title, '') AS title,
       coalesce(doc.source_system, '') AS source_system,
       coalesce(doc.source_url, '') AS source_url,
       coalesce(doc.space_key, '') AS space_key,
       coalesce(doc.document_class, doc.document_type, '') AS document_class,
       coalesce(doc.scope_id, '') AS scope_id
ORDER BY document_class, title, uid
LIMIT $limit`, access.GraphPredicate("r"), access.GraphPredicate("r"))
	rows, err := graph.Run(ctx, cypher, access.GraphParams(map[string]any{
		"repo_id": repoID,
		"limit":   limit,
	}))
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item := querycontract.CompactStringMap(map[string]any{
			"uid":            querycontract.StringVal(row, "uid"),
			"document_id":    querycontract.StringVal(row, "document_id"),
			"title":          querycontract.StringVal(row, "title"),
			"source_system":  querycontract.StringVal(row, "source_system"),
			"source_url":     querycontract.StringVal(row, "source_url"),
			"space_key":      querycontract.StringVal(row, "space_key"),
			"document_class": querycontract.StringVal(row, "document_class"),
			"scope_id":       querycontract.StringVal(row, "scope_id"),
		})
		if len(item) > 0 {
			out = append(out, item)
		}
	}
	return out, nil
}

func appendKnowledgeVaultStorySections(sections []map[string]any, workloadContext map[string]any) []map[string]any {
	if vaultPaths := querycontract.MapSliceValue(workloadContext, "vault_access_paths"); len(vaultPaths) > 0 {
		sections = append(sections, map[string]any{
			"title":   "vault_access_paths",
			"summary": fmt.Sprintf("%d Vault secret metadata access path(s) (metadata-only, zero secret values)", len(vaultPaths)),
		})
	}
	if workItems := querycontract.MapSliceValue(workloadContext, "work_items"); len(workItems) > 0 {
		sections = append(sections, map[string]any{
			"title":   "work_items",
			"summary": fmt.Sprintf("%d linked work item(s) / epic(s)", len(workItems)),
		})
	}
	if docs := querycontract.MapSliceValue(workloadContext, "documentation_documents"); len(docs) > 0 {
		sections = append(sections, map[string]any{
			"title":   "documentation_documents",
			"summary": fmt.Sprintf("%d linked documentation document(s) / runbook(s)", len(docs)),
		})
	}
	return sections
}
