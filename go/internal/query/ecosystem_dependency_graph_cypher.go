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

// ecosystemDependencyGraphPlatformVerbs is the platform/GitOps/IaC subset of
// the verbs above: holding either end of one of these edges is platform
// evidence for the platform scope. It never names a repository.
const ecosystemDependencyGraphPlatformVerbs = "DEPLOYS_FROM|DISCOVERS_CONFIG_IN|PROVISIONS_DEPENDENCY_FOR|USES_MODULE"

// ecosystemDependencyGraphPlatformLabels lists the graph entity labels that
// mark a repository as platform, GitOps, IaC, or Crossplane content when the
// repository contains one through the REPO_CONTAINS/File/CONTAINS chain. The
// list is fixed code, not caller input, so interpolating one label per UNION
// branch cannot widen the read.
var ecosystemDependencyGraphPlatformLabels = []string{
	"CrossplaneXRD",
	"CrossplaneComposition",
	"K8sResource",
	"KustomizeOverlay",
	"TerraformResource",
	"TerraformModule",
	"TerraformDataSource",
	"TerragruntConfig",
	"HelmChart",
	"HelmValues",
	"ArgoCDApplication",
	"ArgoCDApplicationSet",
}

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

// ecosystemRepositoriesCypher selects the bounded repository set for scope.
// Every variant starts from the indexed Repository label scan, binds the
// grant on each repository alias before LIMIT, and orders deterministically.
func ecosystemRepositoriesCypher(scope string, access querycontract.RepositoryAccessFilter) string {
	projection := "r.id AS id, coalesce(r.name, '') AS name, coalesce(r.repo_slug, '') AS repo_slug"
	switch scope {
	case ecosystemScopeConnected:
		return fmt.Sprintf(
			"MATCH (r:Repository)-[:%s]-(other:Repository)\n"+
				"WHERE r.id <> other.id AND %s AND %s\n"+
				"RETURN DISTINCT %s\n"+
				"ORDER BY name, id\n"+
				"LIMIT $limit",
			ecosystemDependencyGraphVerbs,
			ecosystemGrantCondition(access, "r"),
			ecosystemGrantCondition(access, "other"),
			projection,
		)
	case ecosystemScopePlatform:
		return ecosystemPlatformRepositoriesCypher(access, projection)
	default:
		return fmt.Sprintf(
			"MATCH (r:Repository)\n"+
				"WHERE %s\n"+
				"RETURN %s\n"+
				"ORDER BY name, id\n"+
				"LIMIT $limit",
			ecosystemGrantCondition(access, "r"),
			projection,
		)
	}
}

// ecosystemPlatformRepositoriesCypher builds the data-driven platform set:
// repositories on either end of a platform verb, plus one UNION branch per
// platform entity label reached through the containment chain (the same
// per-label UNION shape the infra search uses, because a label disjunction
// inside one MATCH is not portable). The union is wrapped in CALL so the
// outer ORDER BY and LIMIT apply to the combined, deduplicated set.
func ecosystemPlatformRepositoriesCypher(access querycontract.RepositoryAccessFilter, projection string) string {
	branches := make([]string, 0, len(ecosystemDependencyGraphPlatformLabels)+1)
	branches = append(branches, fmt.Sprintf(
		"MATCH (r:Repository)-[:%s]-(other:Repository) "+
			"WHERE r.id <> other.id AND %s AND %s RETURN %s",
		ecosystemDependencyGraphPlatformVerbs,
		ecosystemGrantCondition(access, "r"),
		ecosystemGrantCondition(access, "other"),
		projection,
	))
	for _, label := range ecosystemDependencyGraphPlatformLabels {
		branches = append(branches, fmt.Sprintf(
			"MATCH (r:Repository)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(n:%s) "+
				"WHERE %s RETURN %s",
			label,
			ecosystemGrantCondition(access, "r"),
			projection,
		))
	}
	return "CALL {\n" + strings.Join(branches, "\nUNION\n") + "\n}\n" +
		"RETURN DISTINCT id, name, repo_slug\n" +
		"ORDER BY name, id\n" +
		"LIMIT $limit"
}

// ecosystemEdgesCypher reads outgoing direct cross-repo edges. The grant
// binds BOTH endpoint repositories before LIMIT, so an edge to a repository
// outside the caller's grant never enters the bounded page.
func ecosystemEdgesCypher(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(
		"MATCH (src:Repository)-[rel:%s]->(tgt:Repository)\n"+
			"WHERE src.id <> tgt.id AND %s AND %s\n"+
			"RETURN src.id AS source_id, coalesce(src.name, '') AS source_name, coalesce(src.repo_slug, '') AS source_slug, "+
			"tgt.id AS target_id, coalesce(tgt.name, '') AS target_name, coalesce(tgt.repo_slug, '') AS target_slug, "+
			"type(rel) AS verb, coalesce(rel.source_tool, '') AS source_tool\n"+
			"ORDER BY source_name, source_id, target_name, target_id, verb, source_tool\n"+
			"LIMIT $limit",
		ecosystemDependencyGraphVerbs,
		ecosystemGrantCondition(access, "src"),
		ecosystemGrantCondition(access, "tgt"),
	)
}

// ecosystemSatisfiedByEdgesCypher reads Crossplane SATISFIED_BY edges as
// cross-repo edges: a claim (a K8sResource, per the edge-only claim model)
// in one repository satisfied by a CrossplaneXRD contained in another. Both
// repositories bind the grant before LIMIT, and an unstamped edge reports
// the crossplane source tool.
func ecosystemSatisfiedByEdgesCypher(access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(
		"MATCH (src:Repository)-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(claim:K8sResource)-[rel:SATISFIED_BY]->(xrd:CrossplaneXRD)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(tgt:Repository)\n"+
			"WHERE src.id <> tgt.id AND %s AND %s\n"+
			"RETURN DISTINCT src.id AS source_id, coalesce(src.name, '') AS source_name, coalesce(src.repo_slug, '') AS source_slug, "+
			"tgt.id AS target_id, coalesce(tgt.name, '') AS target_name, coalesce(tgt.repo_slug, '') AS target_slug, "+
			"'SATISFIED_BY' AS verb, coalesce(rel.source_tool, 'crossplane') AS source_tool\n"+
			"ORDER BY source_name, source_id, target_name, target_id, verb, source_tool\n"+
			"LIMIT $limit",
		ecosystemGrantCondition(access, "src"),
		ecosystemGrantCondition(access, "tgt"),
	)
}

// fetchEcosystemRepositories runs the scope's repository statement with a
// limit+1 over-fetch so the caller can report truncation honestly.
func (h *InfraHandler) fetchEcosystemRepositories(
	ctx context.Context, scope string, access querycontract.RepositoryAccessFilter, limit int,
) ([]ecosystemRepoRow, error) {
	params := access.GraphParams(map[string]any{"limit": limit})
	rows, err := h.Neo4j.Run(ctx, ecosystemRepositoriesCypher(scope, access), params)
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

// fetchEcosystemEdges runs one bounded edge statement and projects its rows.
func (h *InfraHandler) fetchEcosystemEdges(
	ctx context.Context, cypher string, access querycontract.RepositoryAccessFilter, limit int,
) ([]ecosystemEdgeRow, error) {
	params := access.GraphParams(map[string]any{"limit": limit})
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
