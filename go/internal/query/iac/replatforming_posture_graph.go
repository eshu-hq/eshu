// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/iac/portability"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/trace"
)

// Graph reads for GET /api/v0/replatforming/posture and
// GET /api/v0/replatforming/rogue-resources.
//
// Both routes read CloudResource nodes and classify each as IaC-managed when
// any of three evidence paths holds:
//
//   - Terraform: a TerraformStateResource -[:APPLIED_AS]-> the resource.
//   - Kubernetes: a KubernetesNode, KubernetesPVC, KubernetesIngress,
//     KubernetesGatewayRoute, or KubernetesExternalSecret
//     -[:BACKED_BY|EXPOSED_VIA|READS_REMOTE_SECRET]-> the resource.
//   - Crossplane: the resource carries managed_by = 'crossplane'. The graph
//     has no Crossplane-to-CloudResource edge today (SATISFIED_BY joins a
//     claim to its XRD only), so this is the only resource-correlated signal;
//     the posture response names that limit.
//
// The posture read is a bounded aggregate grouped by (provider, account,
// resource type); the rogue read is a filtered, deterministically ordered
// SKIP/LIMIT page plus a matching count. Scoped callers bind CloudResource by
// r.scope_id and IaC footprint nodes by repo_id or scope_id.

const (
	// replatformingPostureGroupCap bounds the posture aggregate; the read
	// fetches one more group to detect truncation.
	replatformingPostureGroupCap = 5000

	replatformingProviderExpr = "CASE WHEN coalesce(r.source_system, '') = '' THEN 'unknown' ELSE r.source_system END"
	replatformingTFManaged    = "EXISTS { MATCH (:TerraformStateResource)-[:APPLIED_AS]->(r) }"
	// replatformingK8sManaged anchors each Kubernetes source label in its own
	// pattern rather than filtering `WHERE k:Label`, which NornicDB ignores
	// (#6786 X11) and which would read every inbound edge's source.
	replatformingK8sManaged = "(" + replatformingK8sEdge + "KubernetesNode" + replatformingK8sEdgeEnd +
		" OR " + replatformingK8sEdge + "KubernetesPVC" + replatformingK8sEdgeEnd +
		" OR " + replatformingK8sEdge + "KubernetesIngress" + replatformingK8sEdgeEnd +
		" OR " + replatformingK8sEdge + "KubernetesGatewayRoute" + replatformingK8sEdgeEnd +
		" OR " + replatformingK8sEdge + "KubernetesExternalSecret" + replatformingK8sEdgeEnd + ")"
	replatformingK8sEdge           = "EXISTS { MATCH (:"
	replatformingK8sEdgeEnd        = ")-[:BACKED_BY|EXPOSED_VIA|READS_REMOTE_SECRET]->(r) }"
	replatformingCrossplaneManaged = "coalesce(r.managed_by, '') = 'crossplane'"
)

// replatformingFootprintLabels lists the IaC footprint counts in response
// order: the JSON key and the graph label it counts.
var replatformingFootprintLabels = []struct {
	key   string
	label string
}{
	{key: "terraform_state_resources", label: "TerraformStateResource"},
	{key: "terraform_declared_resources", label: "TerraformResource"},
	{key: "terraform_modules", label: "TerraformModule"},
	{key: "terragrunt_configs", label: "TerragruntConfig"},
	{key: "atlantis_projects", label: "AtlantisProject"},
	{key: "crossplane_xrds", label: "CrossplaneXRD"},
	{key: "kubernetes_resources", label: "K8sResource"},
	{key: "argocd_applications", label: "ArgoCDApplication"},
	{key: "workloads", label: "Workload"},
}

// replatformingCloudFilter is the validated CloudResource filter both routes
// share.
type replatformingCloudFilter struct {
	provider         string
	accountID        string
	resourceType     string
	query            string
	excludeEphemeral bool
}

// replatformingCloudWhere renders the CloudResource WHERE predicates and binds
// their parameters (grant arrays included) into params.
func replatformingCloudWhere(
	access querycontract.RepositoryAccessFilter,
	filter replatformingCloudFilter,
	params map[string]any,
) []string {
	predicates := make([]string, 0, 6)
	if access.Scoped() {
		predicates = append(predicates, "r.scope_id IN $allowed_scope_ids")
	}
	if filter.provider != "" {
		predicates = append(predicates, "("+replatformingProviderExpr+") = $provider")
		params["provider"] = filter.provider
	}
	if filter.accountID != "" {
		predicates = append(predicates, "coalesce(r.account_id, '') = $account_id")
		params["account_id"] = filter.accountID
	}
	if filter.resourceType != "" {
		predicates = append(predicates, "r.resource_type = $resource_type")
		params["resource_type"] = filter.resourceType
	}
	if filter.query != "" {
		predicates = append(predicates, "(toLower(coalesce(r.name, '')) CONTAINS $q OR "+
			"toLower(coalesce(r.resource_id, '')) CONTAINS $q OR "+
			"toLower(coalesce(r.arn, '')) CONTAINS $q OR "+
			"toLower(coalesce(r.uid, '')) CONTAINS $q)")
		params["q"] = strings.ToLower(filter.query)
	}
	if filter.excludeEphemeral {
		predicates = append(predicates, "NOT coalesce(r.resource_type, '') IN $ephemeral_types")
		params["ephemeral_types"] = portability.EphemeralTypes()
	}
	return predicates
}

func whereClause(predicates []string) string {
	if len(predicates) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(predicates, "\n  AND ") + "\n"
}

// replatformingPostureCypher aggregates CloudResource nodes by provider,
// account, and resource type with per-path management counts.
func replatformingPostureCypher(predicates []string) string {
	return "MATCH (r:CloudResource)\n" +
		whereClause(predicates) +
		"WITH " + replatformingProviderExpr + " AS provider,\n" +
		"     coalesce(r.account_id, '') AS account_id,\n" +
		"     coalesce(r.resource_type, 'unknown') AS resource_type,\n" +
		"     " + replatformingTFManaged + " AS tf_managed,\n" +
		"     " + replatformingK8sManaged + " AS k8s_managed,\n" +
		"     " + replatformingCrossplaneManaged + " AS crossplane_managed\n" +
		"RETURN provider, account_id, resource_type,\n" +
		"       count(*) AS total,\n" +
		"       sum(CASE WHEN tf_managed THEN 1 ELSE 0 END) AS terraform_managed,\n" +
		"       sum(CASE WHEN k8s_managed THEN 1 ELSE 0 END) AS kubernetes_managed,\n" +
		"       sum(CASE WHEN crossplane_managed THEN 1 ELSE 0 END) AS crossplane_managed,\n" +
		"       sum(CASE WHEN tf_managed OR k8s_managed OR crossplane_managed THEN 1 ELSE 0 END) AS iac_managed\n" +
		"ORDER BY provider, account_id, resource_type\n" +
		"LIMIT $group_limit"
}

// replatformingFootprintCypher counts each IaC footprint label in one
// single-row read. Scoped callers count only nodes whose repo_id or scope_id
// is granted.
func replatformingFootprintCypher(access querycontract.RepositoryAccessFilter) string {
	scope := ""
	if access.Scoped() {
		scope = " WHERE n.repo_id IN $allowed_repository_ids OR n.scope_id IN $allowed_scope_ids"
	}
	columns := make([]string, 0, len(replatformingFootprintLabels))
	for _, entry := range replatformingFootprintLabels {
		columns = append(columns, "COUNT { MATCH (n:"+entry.label+")"+scope+" } AS "+entry.key)
	}
	return "RETURN " + strings.Join(columns, ",\n       ")
}

// replatformingRoguePredicates appends the unmanaged predicates to the shared
// filter predicates.
func replatformingRoguePredicates(predicates []string) []string {
	return append(predicates,
		"NOT "+replatformingTFManaged,
		"NOT "+replatformingK8sManaged,
		"NOT "+replatformingCrossplaneManaged,
	)
}

// replatformingRogueCountCypher counts every unmanaged resource the filter
// matches.
func replatformingRogueCountCypher(predicates []string) string {
	return "MATCH (r:CloudResource)\n" + whereClause(predicates) + "RETURN count(r) AS total_count"
}

// replatformingRoguePageCypher returns one deterministically ordered page of
// unmanaged resources; callers bind $limit as page size + 1.
func replatformingRoguePageCypher(predicates []string) string {
	return "MATCH (r:CloudResource)\n" +
		whereClause(predicates) +
		"WITH r, coalesce(r.account_id, '') AS account_key, coalesce(r.resource_type, '') AS type_key,\n" +
		"     coalesce(r.name, '') AS name_key, coalesce(r.uid, '') AS uid_key\n" +
		"ORDER BY account_key, type_key, name_key, uid_key\n" +
		"SKIP $offset\n" +
		"LIMIT $limit\n" +
		"RETURN r.uid AS uid, r.name AS name, r.resource_id AS resource_id,\n" +
		"       r.resource_type AS resource_type, " + replatformingProviderExpr + " AS provider,\n" +
		"       r.account_id AS account_id, r.region AS region, r.arn AS arn"
}

const replatformingAccountNameMaxKeys = 200

// replatformingAccountNamesCypher resolves human-readable AWS account display
// names from materialized aws_organizations_account (priority 0) or
// aws_account (IAM alias, priority 1) CloudResource nodes, strictly bounded
// to allowed_scope_ids when access is scoped.
func replatformingAccountNamesCypher(access querycontract.RepositoryAccessFilter) string {
	scopeClause := ""
	if access.Scoped() {
		scopeClause = "\n  AND a.scope_id IN $allowed_scope_ids"
	}
	return "UNWIND $account_ids AS acct_id\n" +
		"MATCH (a:CloudResource)\n" +
		"WHERE a.resource_type IN ['aws_organizations_account', 'aws_account']\n" +
		"  AND (a.resource_id = acct_id OR a.account_id = acct_id)\n" +
		"  AND trim(coalesce(a.name, '')) <> ''\n" +
		"  AND trim(coalesce(a.name, '')) <> acct_id" + scopeClause + "\n" +
		"RETURN acct_id AS account_id,\n" +
		"       coalesce(a.name, '') AS account_name,\n" +
		"       CASE WHEN a.resource_type = 'aws_organizations_account' THEN 0 ELSE 1 END AS priority\n" +
		"ORDER BY acct_id ASC, priority ASC, a.name ASC, a.uid ASC\n" +
		"LIMIT $name_limit"
}

// hydrateReplatformingAccountNames resolves account display names for a
// bounded batch of account IDs. On read failure it records the error on the
// active span and returns nil so callers degrade cleanly to ID-only display.
func (h *Handler) hydrateReplatformingAccountNames(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	accountIDs []string,
) map[string]string {
	if h == nil || h.Graph == nil || len(accountIDs) == 0 || access.Empty() {
		return nil
	}
	unique := dedupReplatformingAccountIDs(accountIDs, replatformingAccountNameMaxKeys)
	if len(unique) == 0 {
		return nil
	}
	params := access.GraphParams(map[string]any{
		"account_ids": unique,
		"name_limit":  replatformingAccountNameMaxKeys,
	})
	rows, err := h.Graph.Run(ctx, replatformingAccountNamesCypher(access), params)
	if err != nil {
		trace.SpanFromContext(ctx).RecordError(err)
		return nil
	}
	names := make(map[string]string, len(rows))
	for _, row := range rows {
		acctID := strings.TrimSpace(querycontract.StringVal(row, "account_id"))
		acctName := strings.TrimSpace(querycontract.StringVal(row, "account_name"))
		if acctID != "" && acctName != "" {
			if _, exists := names[acctID]; !exists {
				names[acctID] = acctName
			}
		}
	}
	return names
}

func dedupReplatformingAccountIDs(items []string, capSize int) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, min(len(items), capSize))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" || strings.EqualFold(v, "unknown") {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	slices.Sort(out)
	if len(out) > capSize {
		out = out[:capSize]
	}
	return out
}
