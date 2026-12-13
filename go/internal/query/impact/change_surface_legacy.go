// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/graph/rows"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	// ChangeSurfaceLegacyDefaultDepth bounds the variable-length impact
	// traversal when the caller does not request a depth. It mirrors the
	// investigation handler default so both change-surface surfaces stay
	// within the same repo-scale traversal budget.
	ChangeSurfaceLegacyDefaultDepth = 4
	// changeSurfaceLegacyMaxDepth caps the requested traversal depth. The prior
	// hardcoded *1..8 expansion over a densely connected Workload node exploded
	// the path frontier at repo scale (issue #3384); clamping keeps the worst
	// case bounded while preserving the documented 8-hop reach.
	changeSurfaceLegacyMaxDepth = 8
)

// Fixed failure bodies for the legacy change-surface route. The backend error
// goes to the request span, never the body (#7674).
const (
	changeSurfaceLegacyTargetFailedMessage    = "legacy change surface target resolution failed"
	changeSurfaceLegacyTraversalFailedMessage = "legacy change surface impact traversal failed"
)

// findChangeSurface analyzes the legacy entity-anchored change surface.
// Prefer investigateChangeSurface for prompt-facing code-topic and path flows.
//
// The start node is resolved through label-anchored, indexed probes (driven by
// the optional kind/target_type hint, with an ordered label fallback when it is
// absent) instead of an unlabeled `MATCH (start) WHERE start.id = $target_id`
// scan, and the impact traversal anchors the resolved label with a bounded,
// parameterized depth. Both changes remove the full-node scan and the unbounded
// 8-hop expansion that hung service-kind targets at repo scale (issue #3384).
func (h *Handler) findChangeSurface(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.change_surface") {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"change surface analysis requires authoritative platform truth",
			"unsupported_capability",
			"platform_impact.change_surface",
			h.profile(),
			querycontract.RequiredProfile("platform_impact.change_surface"),
		)
		return
	}

	var req struct {
		Target      string `json:"target"`
		Kind        string `json:"kind"`
		TargetType  string `json:"target_type"`
		Environment string `json:"environment"`
		MaxDepth    int    `json:"max_depth"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Target == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "target is required")
		return
	}
	if err := validateImpactOffset(req.Offset); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	limit := normalizeImpactListLimit(req.Limit)
	depth := normalizeChangeSurfaceLegacyDepth(req.MaxDepth)

	// Resolve the start node with bounded, label-anchored indexed probes. The
	// kind/target_type hint selects the probe set; an empty hint falls back to
	// the ordered label probes. Neither path issues an unlabeled scan.
	resolverReq := ChangeSurfaceInvestigationRequest{
		Target:     req.Target,
		TargetType: legacyChangeSurfaceTargetType(req.Kind, req.TargetType),
		Limit:      limit,
	}
	// resolveChangeSurfaceTarget already binds the resolved start candidate to
	// the caller's grant (#5167 W3); findChangeSurfaceImpactRows independently
	// binds every impacted row below, since the traversal can transitively
	// reach a repository the caller does not hold.
	selected, _, err := h.resolveChangeSurfaceTarget(r.Context(), resolverReq)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, "platform_impact.change_surface") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, changeSurfaceLegacyTargetFailedMessage)
		return
	}

	target := map[string]any{"id": req.Target}
	impacted := make([]map[string]any, 0)
	truncated := false
	if selected != nil {
		target = map[string]any{"id": selected.ID, "name": selected.Name}
		rows, rowsTruncated, traversalErr := h.FindChangeSurfaceImpactRowsPage(r.Context(), *selected, req.Environment, depth, limit, req.Offset, querycontract.RepositoryAccessFilterFromContext(r.Context()))
		if traversalErr != nil {
			if tracing.WriteGraphReadError(w, r, traversalErr, "platform_impact.change_surface") {
				return
			}
			tracing.WriteServerFailure(w, r, traversalErr, http.StatusInternalServerError, changeSurfaceLegacyTraversalFailedMessage)
			return
		}
		impacted = rows
		truncated = rowsTruncated
	}

	resp := map[string]any{"target": target, "impacted": impacted, "count": len(impacted), "limit": limit, "truncated": truncated}
	attachImpactPagination(resp, len(impacted), limit, req.Offset, truncated)
	if req.Environment != "" {
		resp["environment"] = req.Environment
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "platform_impact.change_surface", querycontract.TruthBasisHybrid, "resolved from graph and impact relationships"))
}

// changeSurfaceLegacyCypher is the single-anchor-clause impact traversal for the
// legacy endpoint. Verbs: %s = the label-anchored start node pattern,
// %d..%d = the one exact depth this statement reads, %s = the optional
// environment predicate (empty or an ` AND (…)` clause). Callers read one
// depth per statement and merge depth-major (see runChangeSurfaceDepthRange):
// the [*d..d] slice of [*1..max] enumerates the same depth-d path multiset,
// and ORDER BY name, id within the fixed depth reproduces the global
// ORDER BY depth, name, id relative order, so the merged page is identical
// while a shallow probe-full page never expands the deep fan-out (#7677).
// It projects the raw relationships(path) list (unwound
// per-edge in Go) rather than the old OPTIONAL MATCH + UNWIND + WITH + RETURN
// DISTINCT shape, which returned a single all-null row on the pinned NornicDB
// (#5287). The environment filter is applied server-side (before LIMIT) so an
// environment-scoped read cannot under-report when the limit is reached.
//
// The impacted-label whitelist is an OR of `'Label' IN labels(impacted)`
// terms. The earlier any(label IN labels(impacted) WHERE label IN [...]) form
// is ignored by NornicDB v1.3.3 in the WHERE of a relationship MATCH, so LIMIT
// ran over every reachable node and File/Function rows crowded real impacts
// out of the page before the Go filter could drop them (#6786 X11). A
// WITH-attached label test would also be evaluated but breaks the
// single-clause contract TestChangeSurfaceTraversalQueriesAreNornicDBSafe
// holds this read to (#5287).
//
// A cheap `impacted:Label` conjunct sits in front of that disjunction (#7246).
// On Neo4j 2026.08.1 (SLOTTED) the planner evaluates the label test first
// (PROFILE: identical DB hits for the label-test-only and combined forms), so
// it discards every non-whitelisted path before the six labels() calls run: for
// a repository with 263,186 four-hop paths the labels() Filter was 1.84M of
// 2.25M DB hits for a 0-row answer. The `IN labels()` terms stay as the NornicDB guard: that
// backend ignores a label test in this clause position, so the conjunct is a
// no-op there and the IN labels() terms still enforce the whitelist.
// TestChangeSurfaceLegacyCypherGuardsWhitelistWithLabelTest pins the shape.
//
// The exact-depth bracket keeps the #6786 pairing exemption: [*d..d] is still
// one variable-length relationship, the live-proven position. A bracketless
// fixed-length hop would fall outside that proof and is not used here.
const changeSurfaceLegacyCypher = `MATCH path = %s-[*%d..%d]->(impacted)
WHERE impacted.id <> $target_id
  AND (impacted:Repository OR impacted:Workload OR impacted:WorkloadInstance
    OR impacted:CloudResource OR impacted:TerraformModule OR impacted:DataAsset)
  AND ('Repository' IN labels(impacted) OR 'Workload' IN labels(impacted) OR 'WorkloadInstance' IN labels(impacted)
    OR 'CloudResource' IN labels(impacted) OR 'TerraformModule' IN labels(impacted) OR 'DataAsset' IN labels(impacted))%s
  AND NOT ('CloudResource' IN labels(impacted) AND (coalesce(impacted.resource_type, '') = 'aws_appsync_api_key' OR coalesce(impacted.data_type, '') = 'aws_appsync_api_key'))
RETURN impacted.id as id, impacted.name as name, labels(impacted) as labels, impacted.environment as environment,
	impacted.repo_id as repo_id, length(path) as depth, relationships(path) as rels
ORDER BY name, id
LIMIT $limit`

// findChangeSurfaceImpactRows runs the bounded impact traversal from a resolved
// start node. It anchors the resolved label in the start MATCH (indexed lookup),
// caps the variable-length expansion at depth, over-fetches one row beyond limit
// to detect truncation honestly, and preserves the legacy per-relationship
// projection (rel_type, confidence, reason) so callers keep edge provenance.
// Exported because the root live-backend proof test calls it; the home stays
// this package. See #6060. It returns the first page; FindChangeSurfaceImpactRowsPage
// serves an offset page.
func (h *Handler) FindChangeSurfaceImpactRows(
	ctx context.Context,
	target ChangeSurfaceTargetCandidate,
	environment string,
	depth int,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, error) {
	return h.FindChangeSurfaceImpactRowsPage(ctx, target, environment, depth, limit, 0, access)
}

// FindChangeSurfaceImpactRowsPage returns the per-edge provenance entries at
// [offset, offset+limit) of the deterministic (depth, name, id, edge) order.
// The traversal reads offset+limit+1 impacted rows; each row unwinds to at
// least one entry, so the read covers the page and the boolean reports
// whether entries remain past it (#12741).
func (h *Handler) FindChangeSurfaceImpactRowsPage(
	ctx context.Context,
	target ChangeSurfaceTargetCandidate,
	environment string,
	depth int,
	limit int,
	offset int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, error) {
	// #5167 W3: mirror changeSurfaceImpactRows's empty-grant short circuit --
	// the caller's target is already resolved through the grant-filtered
	// resolveChangeSurfaceTarget, but a scoped caller with no granted
	// repositories must never see impacted rows.
	if access.Empty() {
		return nil, false, nil
	}
	rows, rawTruncated, err := h.changeSurfaceTraversalRows(
		ctx, target, environment, depth, offset+limit, access,
	)
	if err != nil {
		return nil, false, err
	}

	// Unwind relationships(path) per impacted path into per-edge provenance
	// entries (the old UNWIND relationships(path) done in Go), deduplicating on
	// the same tuple the old RETURN DISTINCT collapsed.
	entries := make([]map[string]any, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		env := querycontract.StringVal(row, "environment")
		base := map[string]any{"id": querycontract.StringVal(row, "id"), "name": querycontract.StringVal(row, "name"), "labels": querycontract.StringSliceVal(row, "labels"), "depth": querycontract.IntVal(row, "depth")}
		if env != "" {
			base["environment"] = env
		}
		for _, edge := range changeSurfaceRelEdges(row["rels"]) {
			entry := map[string]any{"id": base["id"], "name": base["name"], "labels": base["labels"], "depth": base["depth"]}
			if env != "" {
				entry["environment"] = env
			}
			if edge.relType != "" {
				entry["rel_type"] = edge.relType
			}
			if edge.hasConfidence {
				entry["confidence"] = edge.confidence
			}
			if edge.reason != "" {
				entry["reason"] = edge.reason
			}
			// Dedup on the same tuple the old RETURN DISTINCT collapsed. Encode
			// confidence with a sentinel for the unset case so a missing confidence
			// and an explicit 0.0 do not produce different keys (a `%v` of a nil map
			// value formats as "<nil>" but 0.0 formats as "0").
			confKey := "\x00unset"
			if edge.hasConfidence {
				confKey = fmt.Sprintf("%g", edge.confidence)
			}
			key := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", querycontract.StringVal(entry, "id"), edge.relType, confKey, edge.reason, querycontract.IntVal(entry, "depth"))
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			entries = append(entries, entry)
		}
	}
	entries, hasMore := pageImpactRows(entries, offset, limit, rawTruncated)
	return entries, hasMore, nil
}

// changeSurfaceRelEdge is one relationship's provenance unwound from a graph
// path row.
type changeSurfaceRelEdge struct {
	relType       string
	confidence    float64
	hasConfidence bool
	reason        string
	// evidenceKinds is the edge's stored evidence_kinds; DEPLOYS_FROM is
	// direction-partitioned by it (repositoryImpactEdgeAdmitsDirection).
	evidenceKinds []string
}

// changeSurfaceRelEdges extracts per-relationship provenance from a
// relationships(path) value. A scalar comprehension over rel properties corrupts
// on the pinned NornicDB, so the raw list is unwound here. The two supported
// backends serialize the list differently: the Neo4j Go driver returns
// `neo4j.Relationship` values (with Type/Props), while NornicDB returns each
// relationship as a `map[string]any` with a `type` and a nested `properties`
// map. Both shapes are decoded so the edge provenance survives on either backend.
func changeSurfaceRelEdges(raw any) []changeSurfaceRelEdge {
	rels, ok := raw.([]any)
	if !ok {
		return nil
	}
	edges := make([]changeSurfaceRelEdge, 0, len(rels))
	for _, item := range rels {
		if rel, ok := rows.GraphRelationshipFromValue(item); ok {
			edges = append(edges, changeSurfaceRelEdgeFromProps(rel.Type, rel.Props))
			continue
		}
		if rel, ok := item.(map[string]any); ok {
			props, _ := rel["properties"].(map[string]any)
			edges = append(edges, changeSurfaceRelEdgeFromProps(querycontract.StringVal(rel, "type"), props))
		}
	}
	return edges
}

// changeSurfaceRelEdgeFromProps builds a provenance edge from a relationship type
// and its property map, tolerating a nil property map.
func changeSurfaceRelEdgeFromProps(relType string, props map[string]any) changeSurfaceRelEdge {
	edge := changeSurfaceRelEdge{relType: relType}
	if conf, ok := props["confidence"].(float64); ok {
		edge.confidence = conf
		edge.hasConfidence = true
	}
	if reason, ok := props["reason"].(string); ok {
		edge.reason = reason
	}
	edge.evidenceKinds = changeSurfaceStringList(props["evidence_kinds"])
	return edge
}

// changeSurfaceStringList decodes a string-list property as either backend
// returns it ([]any from the Neo4j driver, []string from a decoded map),
// dropping non-string and blank entries.
func changeSurfaceStringList(raw any) []string {
	var out []string
	switch values := raw.(type) {
	case []string:
		for _, value := range values {
			if value != "" {
				out = append(out, value)
			}
		}
	case []any:
		for _, value := range values {
			if text, ok := value.(string); ok && text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

// changeSurfaceConsumerEdgeTypes is the shared incoming repository impact
// set the consumers branch admits, plus SATISFIED_BY for Crossplane
// consumer paths (repositoryImpactConsumerEdgeTypes,
// edge_materialization_gate.go).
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
// provisions for (#12644). DEPLOYS_FROM is partitioned per edge by its
// evidence_kinds on both branches (repositoryImpactEdgeAdmitsDirection,
// #12670): outgoing admits only deployer edges, the consumer branch only
// consumer edges, and an unclassified edge fails closed on both. The
// hub-own-app rule (deploysFromHubOwnAppClause) is enforced by the consumers
// Cypher alone.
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
		} else if _, upstream := changeSurfaceUpstreamEdgeTypes[edge.relType]; upstream {
			return false
		}
		if !repositoryImpactEdgeAdmitsDirection(edge.relType, edge.evidenceKinds, !consumerBranch) {
			return false
		}
	}
	return true
}

// legacyChangeSurfaceTargetType maps the legacy request hint to a normalized
// resolver target type. It accepts both the historical `target_type` field and
// the issue #3384 `kind` field, preferring kind when both are present, and
// normalizes the value so it routes to the label-anchored resolver probes. An
// unrecognized hint normalizes to empty, which uses the ordered label fallback.
func legacyChangeSurfaceTargetType(kind, targetType string) string {
	if kind != "" {
		return normalizeChangeSurfaceTargetType(kind)
	}
	return normalizeChangeSurfaceTargetType(targetType)
}

// normalizeChangeSurfaceLegacyDepth defaults and clamps the requested traversal
// depth to the bounded range so a caller cannot reintroduce the deep scan.
func normalizeChangeSurfaceLegacyDepth(depth int) int {
	if depth <= 0 {
		return ChangeSurfaceLegacyDefaultDepth
	}
	if depth > changeSurfaceLegacyMaxDepth {
		return changeSurfaceLegacyMaxDepth
	}
	return depth
}
