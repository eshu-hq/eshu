// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ecosystemDependencyGraphVerbs is the fixed set of verified
// Repository-to-Repository relationship types the dependency graph reads.
// Each verb is a Tier-2 cross-repo edge stamped with source_tool by the
// resolver (see relationships_catalog_cypher.go): DEPENDS_ON carries the
// generic repository dependency, the rest carry Terraform module, GitOps,
// config-discovery, provisioning, and config-read evidence. The set is a
// literal so the statements below stay statically reviewable.
const ecosystemDependencyGraphVerbs = "DEPENDS_ON|USES_MODULE|DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR|READS_CONFIG_FROM"

// ecosystemDependencyGraphPlatformLabels lists the platform-definition
// entity labels that mark a repository as platform, GitOps, IaC, or
// Crossplane content when the repository contains one through the
// REPO_CONTAINS/File/CONTAINS chain. App-level overlay labels a consumer
// repository carries merely by being deployed (K8sResource,
// KustomizeOverlay, HelmValues) are deliberately absent: holding an overlay
// is consumption evidence, not platform provision. The list is fixed code,
// not caller input, so interpolating one label per EXISTS branch cannot
// widen the read.
var ecosystemDependencyGraphPlatformLabels = []string{
	"CrossplaneXRD",
	"CrossplaneComposition",
	"TerraformResource",
	"TerraformModule",
	"TerraformDataSource",
	"TerragruntConfig",
	"HelmChart",
	"ArgoCDApplication",
	"ArgoCDApplicationSet",
}

// ecosystemDependencyGraphPlatformProviderTools is the fixed source-tool set
// whose incoming DEPLOYS_FROM edge marks the target as a shared workflow
// or IaC source. ArgoCD and kustomize are excluded on purpose: their
// hub repositories hold DEPLOYS_FROM edges toward every consumer application
// repository they deploy, so counting those directions would classify every
// deployed application as platform. Helm is excluded for the same reason: a
// values-holder repository holds a helm DEPLOYS_FROM edge toward the
// application repository whose image its values reference, so the target is
// the consumer application, not a chart source. Repositories that provide
// Helm charts qualify through the HelmChart entity label instead.
const ecosystemDependencyGraphPlatformProviderTools = "'github_actions', 'terraform', 'terragrunt', 'crossplane'"

// ecosystemRepoRow is one repository identity row from the graph read.
type ecosystemRepoRow struct {
	ID       string
	Name     string
	RepoSlug string
}

// ecosystemEdgeRow is one verified cross-repo edge row from the graph read,
// carrying both endpoint identities so the connected scope can admit a
// SATISFIED_BY endpoint the direct-edge repository scan cannot see.
type ecosystemEdgeRow struct {
	SourceID   string
	SourceName string
	SourceSlug string
	TargetID   string
	TargetName string
	TargetSlug string
	Verb       string
	SourceTool string
}

// ecosystemGrantCondition renders the caller grant predicate for alias, or a
// neutral true for an unscoped caller. For a scoped caller the rendered text
// always binds $allowed_repository_ids (with $allowed_scope_ids) so the
// predicate is evaluated inside the graph read, before its LIMIT, on every
// repository the statement touches.
func ecosystemGrantCondition(access querycontract.RepositoryAccessFilter, alias string) string {
	if !access.Scoped() {
		return "true"
	}
	return access.GraphCondition(alias)
}

// ecosystemRepositoriesCypher selects one keyset page of the repository set
// for scope. Every variant anchors on the indexed Repository label, binds
// the caller grant on r before any EXISTS subquery and before
// ORDER BY/LIMIT, and streams at most one row per repository: membership
// signals live inside EXISTS subqueries, so a repository holding thousands
// of entities still costs one row instead of one row per entity fed into
// DISTINCT. When hasCursor is true the statement also binds the keyset
// predicate on (name, id), so a page past any fixed ceiling is reachable by
// following cursors instead of widening a single LIMIT.
func ecosystemRepositoriesCypher(
	scope string, access querycontract.RepositoryAccessFilter, filter ecosystemRepoFilter, hasCursor bool,
) string {
	return fmt.Sprintf(
		"MATCH (r:Repository)\n"+
			"WHERE %s\n"+
			"RETURN r.id AS id, coalesce(r.name, '') AS name, coalesce(r.repo_slug, '') AS repo_slug\n"+
			"ORDER BY name, id\n"+
			"LIMIT $limit",
		ecosystemRepositoriesWhere(scope, access, filter, hasCursor),
	)
}

// ecosystemRepositoriesCountCypher counts the whole scope and grant set
// behind total_count. It shares the page statement's WHERE without the
// cursor predicate, so the count covers every page while never counting a
// repository outside the caller's grant.
func ecosystemRepositoriesCountCypher(
	scope string, access querycontract.RepositoryAccessFilter, filter ecosystemRepoFilter,
) string {
	return fmt.Sprintf(
		"MATCH (r:Repository)\n"+
			"WHERE %s\n"+
			"RETURN count(r) AS total_count",
		ecosystemRepositoriesWhere(scope, access, filter, false),
	)
}

// ecosystemRepositoriesWhere builds the shared repository-set predicate: the
// caller grant on r first, then the stub and org filters, then the scope
// membership disjunction, then the optional keyset cursor predicate in ORDER
// BY name, id order. The page, count, and match-scan statements all render
// it, so the filters apply to pages and to total_count identically.
func ecosystemRepositoriesWhere(
	scope string, access querycontract.RepositoryAccessFilter, filter ecosystemRepoFilter, hasCursor bool,
) string {
	conditions := []string{ecosystemGrantCondition(access, "r")}
	conditions = append(conditions, filter.conditions()...)
	switch scope {
	case ecosystemScopeConnected:
		conditions = append(conditions, "("+strings.Join([]string{
			ecosystemConnectedDirectExists(access),
			ecosystemSatisfiedBySourceExists(access),
			ecosystemSatisfiedByTargetExists(access),
		}, " OR ")+")")
	case ecosystemScopePlatform:
		conditions = append(conditions, "("+ecosystemPlatformSignals(access)+")")
	}
	if hasCursor {
		conditions = append(conditions,
			"(coalesce(r.name, '') > $cursor_name OR (coalesce(r.name, '') = $cursor_name AND r.id > $cursor_id))")
	}
	return strings.Join(conditions, " AND ")
}

// ecosystemConnectedDirectExists is the direct-edge connected signal: r
// sits on either end of a verified cross-repo edge to a distinct granted
// repository.
func ecosystemConnectedDirectExists(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(
		"EXISTS { MATCH (r)-[:%s]-(other:Repository) WHERE other.id <> r.id AND %s }",
		ecosystemDependencyGraphVerbs,
		ecosystemGrantCondition(access, "other"),
	)
}

// ecosystemSatisfiedBySourceExists is the claim-side SATISFIED_BY connected
// signal: a claim contained in r is satisfied by an XRD contained in a
// distinct granted repository.
func ecosystemSatisfiedBySourceExists(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(
		"EXISTS { MATCH (r)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(:K8sResource)-[:SATISFIED_BY]->(:CrossplaneXRD)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(other:Repository) WHERE other.id <> r.id AND %s }",
		ecosystemGrantCondition(access, "other"),
	)
}

// ecosystemSatisfiedByTargetExists is the XRD-side SATISFIED_BY connected
// signal: an XRD contained in r satisfies a claim contained in a distinct
// granted repository.
func ecosystemSatisfiedByTargetExists(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(
		"EXISTS { MATCH (other:Repository)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(:K8sResource)-[:SATISFIED_BY]->(:CrossplaneXRD)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(r) WHERE other.id <> r.id AND %s }",
		ecosystemGrantCondition(access, "other"),
	)
}

// ecosystemPlatformSignals builds the data-driven platform membership
// disjunction anchored on r. Every repository-edge signal is directional,
// provider-sided, and — where one verb is written from both sides — split
// by source_tool: r provisions a dependency for another repository or
// discovers GitOps configuration in it as a control plane (argocd, flux),
// another repository discovers shared workflow configuration in r
// (github_actions), consumes r as a shared module or config source, or
// deploys from r through a shared-source tool. An outgoing github_actions
// DISCOVERS_CONFIG_IN edge is consumer evidence (an application calling a
// shared automation repository), never provider evidence, so it only
// qualifies the target. A consumer application repository — deployed by an
// ArgoCD hub and calling shared workflows outbound — matches none of these
// directions. Each contained platform-definition label adds one EXISTS
// branch, so the read stays at one row per repository.
func ecosystemPlatformSignals(access querycontract.RepositoryAccessFilter) string {
	grant := ecosystemGrantCondition(access, "other")
	signals := make([]string, 0, len(ecosystemDependencyGraphPlatformLabels)+5)
	signals = append(signals,
		fmt.Sprintf(
			"EXISTS { MATCH (r)-[rel:DISCOVERS_CONFIG_IN]->(other:Repository) WHERE other.id <> r.id AND %s AND rel.source_tool IN ['argocd', 'flux'] }",
			grant,
		),
		fmt.Sprintf(
			"EXISTS { MATCH (other:Repository)-[rel:DISCOVERS_CONFIG_IN]->(r) WHERE other.id <> r.id AND %s AND rel.source_tool = 'github_actions' }",
			grant,
		),
		fmt.Sprintf(
			"EXISTS { MATCH (r)-[:PROVISIONS_DEPENDENCY_FOR]->(other:Repository) WHERE other.id <> r.id AND %s }",
			grant,
		),
		fmt.Sprintf(
			"EXISTS { MATCH (other:Repository)-[:USES_MODULE|READS_CONFIG_FROM]->(r) WHERE other.id <> r.id AND %s }",
			grant,
		),
		fmt.Sprintf(
			"EXISTS { MATCH (other:Repository)-[rel:DEPLOYS_FROM]->(r) WHERE other.id <> r.id AND %s AND rel.source_tool IN [%s] }",
			grant,
			ecosystemDependencyGraphPlatformProviderTools,
		),
	)
	for _, label := range ecosystemDependencyGraphPlatformLabels {
		signals = append(signals, fmt.Sprintf(
			"EXISTS { (r)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(:%s) }",
			label,
		))
	}
	return strings.Join(signals, " OR ")
}

// ecosystemEdgesCypher reads outgoing direct cross-repo edges. The read
// anchors on the selected repository set (src.id IN $repo_ids) and the
// grant binds BOTH endpoint repositories before LIMIT, so an edge to a
// repository outside the caller's grant never enters the bounded page and
// a narrow match never races the global edge cap.
func ecosystemEdgesCypher(access querycontract.RepositoryAccessFilter, filter ecosystemEdgeFilter) string {
	return fmt.Sprintf(
		"MATCH (src:Repository)-[rel:%s]->(tgt:Repository)\n"+
			"WHERE src.id IN $repo_ids AND src.id <> tgt.id AND %s AND %s%s\n"+
			"RETURN src.id AS source_id, coalesce(src.name, '') AS source_name, coalesce(src.repo_slug, '') AS source_slug, "+
			"tgt.id AS target_id, coalesce(tgt.name, '') AS target_name, coalesce(tgt.repo_slug, '') AS target_slug, "+
			"type(rel) AS verb, coalesce(rel.source_tool, '') AS source_tool\n"+
			"ORDER BY source_name, source_id, target_name, target_id, verb, source_tool\n"+
			"LIMIT $limit",
		ecosystemDependencyGraphVerbs,
		ecosystemGrantCondition(access, "src"),
		ecosystemGrantCondition(access, "tgt"),
		filter.directConditions(),
	)
}

// ecosystemSatisfiedByEdgesCypher reads Crossplane SATISFIED_BY edges as
// cross-repo edges: a claim (a K8sResource, per the edge-only claim model)
// in one repository satisfied by a CrossplaneXRD contained in another. The
// read anchors on the selected repository set (src.id IN $repo_ids), both
// repositories bind the grant before LIMIT, and an unstamped edge reports
// the crossplane source tool.
func ecosystemSatisfiedByEdgesCypher(access querycontract.RepositoryAccessFilter, filter ecosystemEdgeFilter) string {
	return fmt.Sprintf(
		"MATCH (src:Repository)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(claim:K8sResource)-[rel:SATISFIED_BY]->(xrd:CrossplaneXRD)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(tgt:Repository)\n"+
			"WHERE src.id IN $repo_ids AND src.id <> tgt.id AND %s AND %s%s\n"+
			"RETURN DISTINCT src.id AS source_id, coalesce(src.name, '') AS source_name, coalesce(src.repo_slug, '') AS source_slug, "+
			"tgt.id AS target_id, coalesce(tgt.name, '') AS target_name, coalesce(tgt.repo_slug, '') AS target_slug, "+
			"'SATISFIED_BY' AS verb, coalesce(rel.source_tool, 'crossplane') AS source_tool\n"+
			"ORDER BY source_name, source_id, target_name, target_id, verb, source_tool\n"+
			"LIMIT $limit",
		ecosystemGrantCondition(access, "src"),
		ecosystemGrantCondition(access, "tgt"),
		filter.satisfiedByConditions(),
	)
}

// fetchEcosystemRepositories runs the scope's repository statement. The
// caller over-fetches by one row (limit+1) so it can derive has_more
// honestly, and passes the decoded keyset cursor when the request carries
// one.
func (h *InfraHandler) fetchEcosystemRepositories(
	ctx context.Context, scope string, access querycontract.RepositoryAccessFilter, filter ecosystemRepoFilter,
	limit int, cursor ecosystemDependencyGraphCursor, hasCursor bool,
) ([]ecosystemRepoRow, error) {
	graphParams := filter.bind(map[string]any{"limit": limit})
	if hasCursor {
		graphParams["cursor_name"] = cursor.Name
		graphParams["cursor_id"] = cursor.ID
	}
	params := access.GraphParams(graphParams)
	rows, err := h.Neo4j.Run(ctx, ecosystemRepositoriesCypher(scope, access, filter, hasCursor), params)
	if err != nil {
		return nil, fmt.Errorf("ecosystem dependency graph repositories: %w", err)
	}
	repos := make([]ecosystemRepoRow, 0, len(rows))
	for _, row := range rows {
		id := StringVal(row, "id")
		if id == "" {
			continue
		}
		repos = append(repos, ecosystemRepoRow{
			ID:       id,
			Name:     StringVal(row, "name"),
			RepoSlug: StringVal(row, "repo_slug"),
		})
	}
	return repos, nil
}

// fetchEcosystemRepositoryCount runs the grant-bound count(r) statement
// behind total_count for the no-match read path. The aggregate returns a
// single row, so the read stays bounded without a LIMIT.
func (h *InfraHandler) fetchEcosystemRepositoryCount(
	ctx context.Context, scope string, access querycontract.RepositoryAccessFilter, filter ecosystemRepoFilter,
) (int, error) {
	params := access.GraphParams(filter.bind(map[string]any{}))
	rows, err := h.Neo4j.Run(ctx, ecosystemRepositoriesCountCypher(scope, access, filter), params)
	if err != nil {
		return 0, fmt.Errorf("ecosystem dependency graph repository count: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return IntVal(rows[0], "total_count"), nil
}

// fetchEcosystemEdges runs one bounded edge statement and projects its rows.
// The caller supplies the statement's parameters (limit, the anchoring
// repo_ids, and any edge filter bindings); the grant parameters are added
// here.
func (h *InfraHandler) fetchEcosystemEdges(
	ctx context.Context, cypher string, access querycontract.RepositoryAccessFilter, edgeParams map[string]any,
) ([]ecosystemEdgeRow, error) {
	params := access.GraphParams(edgeParams)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("ecosystem dependency graph edges: %w", err)
	}
	edges := make([]ecosystemEdgeRow, 0, len(rows))
	for _, row := range rows {
		edge := ecosystemEdgeRow{
			SourceID:   StringVal(row, "source_id"),
			SourceName: StringVal(row, "source_name"),
			SourceSlug: StringVal(row, "source_slug"),
			TargetID:   StringVal(row, "target_id"),
			TargetName: StringVal(row, "target_name"),
			TargetSlug: StringVal(row, "target_slug"),
			Verb:       StringVal(row, "verb"),
			SourceTool: StringVal(row, "source_tool"),
		}
		if edge.SourceID == "" || edge.TargetID == "" || edge.SourceID == edge.TargetID || edge.Verb == "" {
			continue
		}
		edges = append(edges, edge)
	}
	return edges, nil
}
