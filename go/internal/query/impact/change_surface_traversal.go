// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// changeSurfaceRepositoryConsumersCypher follows the shared incoming
// repository impact set (incomingRepositoryImpactEdgeTypes in
// blast_radius_rows.go) against its stored direction: writers store the
// dependency types consumer->provider and CORRELATES_DEPLOYABLE_UNIT
// app->hub, so consumers of the changed repository sit incoming.
// PROVISIONS_DEPENDENCY_FOR (provider->consumer) and DEPLOYS_FROM /
// DISCOVERS_CONFIG_IN (hub->app) are deliberately absent; the outgoing
// branch reads them instead, so changing a consumer never reports its
// provisioner and changing an app never reports its hub or siblings (F7).
// Reading only DEPENDS_ON here reported zero consumers for GitOps and IaC
// hub repositories (#12644). Verbs: %d..%d = the one exact depth this
// statement reads, %s = the optional environment predicate, %d = this
// depth's LIMIT (the remaining probe need). It merges depth-major through
// runChangeSurfaceDepthRange, the same order-preserving iterative-deepening
// read as the outgoing branch (#7677).
const changeSurfaceRepositoryConsumersCypher = `MATCH path = (start:Repository {id: $target_id})<-[:DEPENDS_ON|USES_MODULE|READS_CONFIG_FROM|CORRELATES_DEPLOYABLE_UNIT*%d..%d]-(impacted:Repository)
WHERE impacted.id <> $target_id%s
RETURN impacted.id as id, impacted.name as name, labels(impacted) as labels,
       impacted.environment as environment, impacted.repo_id as repo_id,
       length(path) as depth, relationships(path) as rels
ORDER BY name, id
LIMIT %d`

// changeSurfaceCrossplaneConsumersCypher resolves repositories whose
// Crossplane claims are satisfied by an XRD defined in the changed
// repository. No repository-to-repository edge connects them; the linkage
// runs start repo -> file -> XRD <- claim <- file <- consumer repo, stored
// claim-[:SATISFIED_BY]->xrd (#12644). The RETURN aggregates per impacted
// repository (collect(sat) + min(claim.name)) BEFORE the LIMIT, so one
// consumer holding many claims occupies one slot, and rels carries only
// SATISFIED_BY, never the structural hops. Depth is 1; one anchored MATCH.
const changeSurfaceCrossplaneConsumersCypher = `MATCH (start:Repository {id: $target_id})-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(:CrossplaneXRD)<-[sat:SATISFIED_BY]-(claim:K8sResource)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(impacted:Repository)
WHERE impacted.id <> $target_id%s
RETURN impacted.id as id, impacted.name as name, labels(impacted) as labels,
       impacted.environment as environment, impacted.repo_id as repo_id,
       1 as depth, collect(sat) as rels, min(claim.name) as claim
ORDER BY name, id
LIMIT $limit`

// changeSurfaceScopedOutgoingCypher keeps grant filtering inside one graph
// statement and before the global ORDER/LIMIT. The property-owned branch is
// separated from its fixed label check by WITH because pinned NornicDB silently
// empties a traversal when the repo_id predicate and labels() predicate share
// one WHERE. Repository nodes use their canonical id in the second branch.
// CALL-subquery UNION is intentional: pinned NornicDB executes both subquery
// arms, while a top-level UNION silently ignores its second arm.
//
// Legacy AppSync key suppression is deliberately absent from this statement:
// the AND NOT ('CloudResource' IN labels(impacted) AND ...) conjunct shared
// the repo-scope WHERE and emptied the whole traversal on NornicDB
// (nornicdb=0 rows against neo4j=1 row, reproduced across both differential
// quorum pairings) while a property-only form is silently ignored there, so
// neither Cypher form suppresses on that backend. The statement projects
// resource_type/data_type and changeSurfaceFilterTraversalRows suppresses in
// Go, where both backends agree.
const changeSurfaceScopedOutgoingCypher = `CALL {
  MATCH path = %s-[*%d..%d]->(impacted)
  WHERE impacted.id <> $target_id AND (impacted.repo_id IN $allowed_repository_ids OR impacted.repo_id IN $allowed_scope_ids)%s
  WITH path, impacted
  WHERE impacted:Workload OR impacted:WorkloadInstance OR impacted:CloudResource OR impacted:TerraformModule OR impacted:DataAsset
  RETURN impacted.id as id, impacted.name as name, labels(impacted) as labels,
         impacted.environment as environment, impacted.repo_id as repo_id,
         impacted.resource_type as resource_type, impacted.data_type as data_type,
         length(path) as depth, relationships(path) as rels
  UNION
  MATCH path = %s-[*%d..%d]->(impacted:Repository)
  WHERE impacted.id <> $target_id AND (impacted.id IN $allowed_repository_ids OR impacted.id IN $allowed_scope_ids)%s
  RETURN impacted.id as id, impacted.name as name, labels(impacted) as labels,
         impacted.environment as environment, impacted.repo_id as repo_id,
         impacted.resource_type as resource_type, impacted.data_type as data_type,
         length(path) as depth, relationships(path) as rels
}
RETURN id, name, labels, environment, repo_id, resource_type, data_type, depth, rels
ORDER BY name, id
LIMIT $limit`

// changeSurfaceTraversalRows merges the bounded outward-causal and incoming
// repository-consumer reads. The opposite traversal directions remain separate
// auto-commit reads with eventual-read consistency. Each direction reads one
// exact depth per statement and merges depth-major (runChangeSurfaceDepthRange),
// so a shallow probe-full page never expands the deep fan-out (#7677). Scoped
// outgoing reads use a CALL-subquery UNION because pinned NornicDB executes
// both subquery arms while silently ignoring the second arm of a top-level
// UNION.
func (h *Handler) changeSurfaceTraversalRows(
	ctx context.Context,
	target ChangeSurfaceTargetCandidate,
	environment string,
	depth int,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, error) {
	startPattern, err := changeSurfaceTraversalStartPattern(target)
	if err != nil {
		return nil, false, err
	}
	params := map[string]any{"target_id": target.ID}
	if environment != "" {
		params["environment"] = environment
	}

	outgoing, err := h.RunChangeSurfaceOutgoing(ctx, startPattern, environment, depth, limit, params, access)
	if err != nil {
		return nil, false, fmt.Errorf("query outgoing change surface impact: %w", err)
	}
	rawTruncated := len(outgoing) > limit
	rows := changeSurfaceFilterTraversalRows(outgoing, environment, access, false)

	if target.hasLabel("Repository") {
		consumers, consumerErr := h.RunChangeSurfaceRepositoryConsumers(ctx, environment, depth, limit, params, access)
		if consumerErr != nil {
			return nil, false, fmt.Errorf("query repository consumer impact: %w", consumerErr)
		}
		rawTruncated = rawTruncated || len(consumers) > limit
		rows = append(rows, changeSurfaceFilterTraversalRows(consumers, environment, access, true)...)

		xrdConsumers, xrdErr := h.RunChangeSurfaceCrossplaneConsumers(ctx, environment, limit, params, access)
		if xrdErr != nil {
			return nil, false, fmt.Errorf("query crossplane consumer impact: %w", xrdErr)
		}
		// Truncation counts distinct consumer repositories in the raw
		// rows, before the Go filter: not raw claim rows (one consumer
		// with many claims must never alone force truncated=true) and
		// not the post-filter count (branches above use raw counts).
		rawTruncated = rawTruncated || len(distinctFieldValues(xrdConsumers, "id")) > limit
		xrdRows := changeSurfaceFilterCrossplaneRows(xrdConsumers, environment, access)
		rows = append(rows, xrdRows...)
	}

	changeSurfaceSortRows(rows)
	return rows, rawTruncated, nil
}

// changeSurfaceOutgoingQueryName is the graph_query_name the outgoing
// traversal reports in graph-read telemetry (the query.graph_read.warning log
// and the eshu.graph_read.query_name span attribute). It follows the
// capability-prefixed naming of the other route reads and names the one stage
// of the change-surface routes that can run long (#7246).
const changeSurfaceOutgoingQueryName = "platform_impact.change_surface.outgoing"

// runChangeSurfaceDepthRange reads one anchored traversal depth by depth
// and merges the pages depth-major. want is the limit+1 probe bound: each
// depth is read with the remaining need, a depth that returns fewer rows than
// requested is exhausted and the next depth continues, and the read stops as
// soon as the probe is full. Because ORDER BY depth is the major sort key,
// the merged sequence equals the single [*1..max] read's ORDER BY
// depth, name, id page, and the collected count answers truncated identically.
// A backend error on any depth aborts the read: a shallower prefix is never
// returned as if it were complete.
func runChangeSurfaceDepthRange(
	ctx context.Context,
	maxDepth int,
	want int,
	readDepth func(ctx context.Context, oneDepth, need int) ([]map[string]any, error),
) ([]map[string]any, error) {
	collected := make([]map[string]any, 0, want)
	for oneDepth := 1; oneDepth <= maxDepth; oneDepth++ {
		need := want - len(collected)
		rows, err := readDepth(ctx, oneDepth, need)
		if err != nil {
			return nil, err
		}
		collected = append(collected, rows...)
		if len(rows) >= need {
			break
		}
	}
	return collected, nil
}

// RunChangeSurfaceOutgoing runs the outgoing change-surface traversal for
// one anchored start pattern. Exported because the root live-backend proof
// test calls it; the home stays this package. See #6060.
func (h *Handler) RunChangeSurfaceOutgoing(
	ctx context.Context,
	startPattern string,
	environment string,
	depth int,
	limit int,
	params map[string]any,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	environmentClause := changeSurfaceEnvironmentClause(environment)
	return runChangeSurfaceDepthRange(ctx, depth, limit+1, func(ctx context.Context, oneDepth, need int) ([]map[string]any, error) {
		cypher := fmt.Sprintf(changeSurfaceInvestigateCypher, startPattern, oneDepth, oneDepth, environmentClause)
		if access.Scoped() {
			cypher = fmt.Sprintf(
				changeSurfaceScopedOutgoingCypher,
				startPattern,
				oneDepth,
				oneDepth,
				environmentClause,
				startPattern,
				oneDepth,
				oneDepth,
				environmentClause,
			)
		}
		queryParams := make(map[string]any, len(params)+1)
		for key, value := range params {
			queryParams[key] = value
		}
		queryParams["limit"] = need
		queryParams = access.GraphParams(queryParams)
		return h.Neo4j.Run(querycontract.WithGraphQueryName(ctx, changeSurfaceOutgoingQueryName), cypher, queryParams)
	})
}

// RunChangeSurfaceRepositoryConsumers runs the repository-consumers
// traversal for one change surface. Exported because the root live-backend
// proof test calls it; the home stays this package. See #6060.
func (h *Handler) RunChangeSurfaceRepositoryConsumers(
	ctx context.Context,
	environment string,
	depth int,
	limit int,
	params map[string]any,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	grantClause := changeSurfaceEnvironmentClause(environment) + access.GraphPredicateOnProperty("impacted", "id")
	return runChangeSurfaceDepthRange(ctx, depth, limit+1, func(ctx context.Context, oneDepth, need int) ([]map[string]any, error) {
		cypher := fmt.Sprintf(
			changeSurfaceRepositoryConsumersCypher,
			oneDepth,
			oneDepth,
			grantClause,
			need,
		)
		queryParams := make(map[string]any, len(params)+2)
		for key, value := range params {
			queryParams[key] = value
		}
		return h.Neo4j.Run(ctx, cypher, access.GraphParams(queryParams))
	})
}

// RunChangeSurfaceCrossplaneConsumers runs the Crossplane XRD consumer read
// for one changed repository. Exported for symmetry with the sibling
// traversal runners the root live-backend proof test calls. See #6060.
func (h *Handler) RunChangeSurfaceCrossplaneConsumers(
	ctx context.Context,
	environment string,
	limit int,
	params map[string]any,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	grantClause := changeSurfaceEnvironmentClause(environment) + access.GraphPredicateOnProperty("impacted", "id")
	cypher := fmt.Sprintf(changeSurfaceCrossplaneConsumersCypher, grantClause)
	queryParams := make(map[string]any, len(params)+1)
	for key, value := range params {
		queryParams[key] = value
	}
	queryParams["limit"] = limit + 1
	return h.Neo4j.Run(ctx, cypher, access.GraphParams(queryParams))
}

// changeSurfaceFilterCrossplaneRows admits Crossplane consumer rows whose
// path actually carries the SATISFIED_BY linkage, under the same grant,
// label, and environment contract as the other branches. It dedups to one
// row per impacted repository (defense in depth behind the Cypher's
// per-repo aggregation) and rewrites rels to the single representative
// SATISFIED_BY edge, so the structural REPO_CONTAINS / CONTAINS hops on the
// path never reach impact provenance. This branch cannot reuse
// changeSurfacePathMatchesBranch, which validates whole-path edge sets.
func changeSurfaceFilterCrossplaneRows(
	rows []map[string]any,
	environment string,
	access querycontract.RepositoryAccessFilter,
) []map[string]any {
	filtered := make([]map[string]any, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		id := querycontract.StringVal(row, "id")
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		env := querycontract.StringVal(row, "environment")
		if environment != "" && env != "" && env != environment {
			continue
		}
		if !deployment.ImpactRepoIDAllowed(changeSurfaceImpactedRowRepoID(row), access) {
			continue
		}
		if !changeSurfaceRowLabelAdmitted(row) {
			continue
		}
		satisfied, found := changeSurfaceRelEdge{}, false
		for _, edge := range changeSurfaceRelEdges(row["rels"]) {
			if edge.relType == "SATISFIED_BY" {
				satisfied, found = edge, true
				break
			}
		}
		if !found {
			continue
		}
		seen[id] = struct{}{}
		props := map[string]any{}
		if satisfied.hasConfidence {
			props["confidence"] = satisfied.confidence
		}
		if satisfied.reason != "" {
			props["reason"] = satisfied.reason
		}
		row["rels"] = []any{map[string]any{"type": "SATISFIED_BY", "properties": props}}
		filtered = append(filtered, row)
	}
	return filtered
}

// changeSurfaceImpactedLabels is the set of node labels a change-surface
// traversal may return. It mirrors the whitelist in changeSurfaceLegacyCypher
// (TestChangeSurfaceImpactedLabelsMatchTheLegacyCypher) and in the scoped
// traversal's WITH-attached WHERE.
//
// Where a label test is evaluated depends on the NornicDB build. Older builds
// ignored a label test in a WHERE attached to a WITH; on v1.3.3 that position
// is evaluated, while a label test or any() over labels() in the WHERE of a
// relationship MATCH is ignored and only `'Label' IN labels(x)` is honoured
// there (#6786 X11). Combining the repo_id predicate and a label test in one
// MATCH-attached WHERE also empties the traversal. Because no single clause
// arrangement is trustworthy across builds, this set is where the whitelist is
// enforced for every caller; the Cypher copies exist so the server-side LIMIT
// runs over whitelisted rows on the builds that evaluate them.
var changeSurfaceImpactedLabels = map[string]struct{}{
	"Repository":       {},
	"Workload":         {},
	"WorkloadInstance": {},
	"CloudResource":    {},
	"TerraformModule":  {},
	"DataAsset":        {},
}

// changeSurfaceRowLabelAdmitted reports whether an impacted row carries at least
// one whitelisted label. A row with no readable labels is refused: the scoped
// traversal's server-side filter cannot be trusted, so an unlabelled row is
// unproven rather than assumed benign.
func changeSurfaceRowLabelAdmitted(row map[string]any) bool {
	for _, label := range querycontract.StringSliceVal(row, "labels") {
		if _, ok := changeSurfaceImpactedLabels[label]; ok {
			return true
		}
	}
	return false
}

// changeSurfaceFilterTraversalRows applies the parts of the change-surface
// contract that cannot be trusted to the graph backend: the impacted-label
// whitelist (see changeSurfaceImpactedLabels), the environment match, the
// repository grant, and the per-branch edge direction.
//
// This filter is shared by the scoped/governed path and the unscoped
// legacy/investigate path (changeSurfaceImpactRows, findChangeSurfaceImpactRows
// both route through changeSurfaceTraversalRows), so the label check runs on
// the unscoped path too. It is a no-op there on a backend that evaluates the
// unscoped Cypher's `'Label' IN labels(impacted)` whitelist, and
// TestChangeSurfaceImpactedLabelsMatchTheLegacyCypher keeps that list and
// changeSurfaceImpactedLabels equal. It stays a no-op only as long as
// querycontract.StringSliceVal(row, "labels") parses the "labels" value both
// backends hand back; if it ever returned nil for a legitimately-labelled row,
// the fail-closed changeSurfaceRowLabelAdmitted would silently drop every
// unscoped row, not just ones outside the whitelist.
//
// A third caller, changeSurfaceRepositoryConsumersCypher, is filtered here too.
// Its label constraint is the MATCH pattern (impacted:Repository) rather than a
// whitelist clause, so neither drift guard covers it directly; the check is a
// no-op for that query only because Repository is in the map.
//
// The label check cannot recover rows the server-side LIMIT already discarded.
// A backend that ignores the Cypher whitelist applies LIMIT to the unfiltered
// set, so a read whose first page is dominated by non-whitelisted nodes can return fewer impacts than
// the limit allows. That under-reporting is bounded and reported: the caller's
// truncation flag is computed from the raw row count before this filter runs, so
// a short page is flagged truncated rather than presented as complete.
// changeSurfaceRowIsLegacyAppSyncKey reports whether a projected traversal
// row describes a historical per-key AppSync CloudResource node. Labels plus
// either type field must agree; a bare resource_type on another label is not
// a key, and a row without the projected type keys (the legacy statement
// shape) is not one either. The check lives in Go because neither Cypher
// form suppresses on the pinned NornicDB executor: a labels() predicate in
// WHERE empties the whole result, while a property-only predicate is
// silently ignored there.
func changeSurfaceRowIsLegacyAppSyncKey(row map[string]any) bool {
	cloudResource := false
	for _, label := range querycontract.StringSliceVal(row, "labels") {
		if label == "CloudResource" {
			cloudResource = true
			break
		}
	}
	if !cloudResource {
		return false
	}
	return querycontract.StringVal(row, "resource_type") == legacyAppSyncKeyResourceType ||
		querycontract.StringVal(row, "data_type") == legacyAppSyncKeyResourceType
}

func changeSurfaceFilterTraversalRows(
	rows []map[string]any,
	environment string,
	access querycontract.RepositoryAccessFilter,
	consumerBranch bool,
) []map[string]any {
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if querycontract.StringVal(row, "id") == "" {
			continue
		}
		env := querycontract.StringVal(row, "environment")
		if environment != "" && env != "" && env != environment {
			continue
		}
		if !deployment.ImpactRepoIDAllowed(changeSurfaceImpactedRowRepoID(row), access) {
			continue
		}
		if !changeSurfaceRowLabelAdmitted(row) {
			continue
		}
		if changeSurfaceRowIsLegacyAppSyncKey(row) {
			continue
		}
		edges := changeSurfaceRelEdges(row["rels"])
		if !changeSurfacePathMatchesBranch(edges, consumerBranch) {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered
}

// changeSurfaceConsumerEdgeTypes is the shared incoming repository impact
// set the consumers branch admits, plus SATISFIED_BY for Crossplane
// consumer paths (repositoryImpactConsumerEdgeTypes, blast_radius_rows.go).
// PROVISIONS_DEPENDENCY_FOR is not in it: stored provider->consumer, it
// belongs to the outgoing set only.
var changeSurfaceConsumerEdgeTypes = repositoryImpactConsumerEdgeTypes()

// changeSurfaceUpstreamEdgeTypes is the incoming-only subset of the shared
// directional sets (repositoryImpactUpstreamEdgeTypes): dependency edges
// and CORRELATES_DEPLOYABLE_UNIT, whose stored direction runs from the
// changed repository toward its own dependency or deployment hub. An
// outgoing path over one reaches an upstream (or, past the hub, a sibling
// app) the change does not impact, so the outgoing branch rejects it; the
// consumer branch reads the same edges incoming instead. The hub-originated
// deployment edges and PROVISIONS_DEPENDENCY_FOR stay admissible outgoing
// because a hub or provider originates them toward what it deploys or
// provisions for (#12644).
var changeSurfaceUpstreamEdgeTypes = repositoryImpactUpstreamEdgeTypes()

func changeSurfacePathMatchesBranch(edges []changeSurfaceRelEdge, consumerBranch bool) bool {
	if len(edges) == 0 {
		return false
	}
	for _, edge := range edges {
		if edge.relType == "" {
			return false
		}
		if consumerBranch {
			if _, ok := changeSurfaceConsumerEdgeTypes[edge.relType]; !ok {
				return false
			}
			continue
		}
		if _, upstream := changeSurfaceUpstreamEdgeTypes[edge.relType]; upstream {
			return false
		}
	}
	return true
}

func changeSurfaceSortRows(rows []map[string]any) {
	slices.SortStableFunc(rows, func(left, right map[string]any) int {
		if order := cmp.Compare(querycontract.IntVal(left, "depth"), querycontract.IntVal(right, "depth")); order != 0 {
			return order
		}
		if order := cmp.Compare(querycontract.StringVal(left, "name"), querycontract.StringVal(right, "name")); order != 0 {
			return order
		}
		return cmp.Compare(querycontract.StringVal(left, "id"), querycontract.StringVal(right, "id"))
	})
}
