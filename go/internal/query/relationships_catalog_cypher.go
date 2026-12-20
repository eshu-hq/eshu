// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// relationshipSourceAnchor pairs a labeled source node with the indexed
// property that anchors its bounded edge scan and primary sort order.
type relationshipSourceAnchor struct {
	label    string
	property string
}

// relationshipEdgesQueryOptions configures optional source-tool filtering,
// non-null anchor indexing, and keyset cursor continuation for edge slices.
type relationshipEdgesQueryOptions struct {
	filterSourceTool bool
	indexed          bool
	cursor           *pagination.RelationshipEdgeCursor
}

// relationshipVerbEntry describes one typed-edge verb in the relationships
// catalog: its layer, source-node anchor(s) for bounded edge slices, and
// display metadata. Counts use whole-graph relationship-type aggregates
// (`MATCH ()-[r:VERB]->() RETURN count(r)`) and do not anchor on sourceLabel.
type relationshipVerbEntry struct {
	// verb is the relationship type as written in the canonical graph.
	verb string
	// layer is the fixed code-to-cloud layer the verb belongs to.
	layer string
	// sourceLabel is the primary label that anchors the bounded edge-slice query.
	sourceLabel string
	// sourceProperty is the indexed anchor property on sourceLabel.
	sourceProperty string
	// extraSourceAnchors lists additional indexed source anchors when one shared
	// verb is written from more than one source label and the edges slice must
	// surface all of them (e.g. DEPENDS_ON carries both Workload and Repository
	// edges). Multi-anchor verbs render a CALL { ... UNION ALL ... } ordered by
	// (source_label, cursor_source_key, cursor_target_key).
	extraSourceAnchors []relationshipSourceAnchor
	// targetIdentityProperty overrides the default target_id/tie-breaker
	// coalesce() order when the target label's canonical identity is not
	// id/uid/name (e.g. MANAGES targets Directory, which has only path).
	targetIdentityProperty string
	// targetIdentityExpr overrides the whole target_id projection with a literal
	// Cypher expression when target identity spans multiple properties (IMPORTS
	// targets Module keyed by (name, lang), #6102).
	targetIdentityExpr string
	// evidence is the human-facing source/evidence label shown on the verb tile.
	evidence string
	// detail is a one-line description of what the edge means.
	detail string
	// carriesSourceTool is true for Tier-2 shared verbs stamped with source_tool.
	carriesSourceTool bool
	// sourceToolSourceLabel is the source label that owns edges stamped with
	// source_tool (can differ from sourceLabel, e.g. DEPENDS_ON stamps Repository).
	sourceToolSourceLabel string
	// edgeScopeAttributable is true when the verb's authoritative reducer scope
	// is stamped on the relationship (r.scope_id) rather than either endpoint
	// node (AWS_lambda_function_uses_image, #5450 P1-C). Requires a
	// target-unattributable querycontract classification.
	edgeScopeAttributable bool
}

// sourceAnchors returns every source anchor for the verb sorted by label so
// multi-anchor union ordering and cursor continuation are strictly monotonic.
func (e relationshipVerbEntry) sourceAnchors() []relationshipSourceAnchor {
	if len(e.extraSourceAnchors) == 0 {
		return []relationshipSourceAnchor{{label: e.sourceLabel, property: e.sourceProperty}}
	}
	anchors := make([]relationshipSourceAnchor, 0, 1+len(e.extraSourceAnchors))
	anchors = append(anchors, relationshipSourceAnchor{label: e.sourceLabel, property: e.sourceProperty})
	anchors = append(anchors, e.extraSourceAnchors...)
	slices.SortFunc(anchors, func(a, b relationshipSourceAnchor) int {
		return strings.Compare(a.label, b.label)
	})
	return anchors
}

// sourceAnchorLabels returns the sorted anchor labels valid for cursor tokens.
func (e relationshipVerbEntry) sourceAnchorLabels() []string {
	anchors := e.sourceAnchors()
	labels := make([]string, len(anchors))
	for i, anchor := range anchors {
		labels[i] = anchor.label
	}
	return labels
}

// relationshipVerbCatalog is the fixed set of typed-edge verbs the relationships
// surface browses, spanning all six layers (code, deploy, infra, runtime,
// security, ops). Every verb is grounded in a relationship type the canonical
// graph actually writes, and every edge-slice source anchor carries a schema
// index.
var relationshipVerbCatalog = append([]relationshipVerbEntry{
	// code layer
	{verb: "CALLS", layer: "code", sourceLabel: "Function", sourceProperty: "uid", evidence: "Call graph", detail: "Function invokes another function"},
	{verb: "IMPORTS", layer: "code", sourceLabel: "File", sourceProperty: "path", targetIdentityExpr: importsTargetIdentityExpr, evidence: "Module imports", detail: "File imports a module or symbol"},
	{verb: "INHERITS", layer: "code", sourceLabel: "Class", sourceProperty: "uid", evidence: "Type hierarchy", detail: "Class inherits from a base type"},
	{verb: "REFERENCES", layer: "code", sourceLabel: "Function", sourceProperty: "uid", evidence: "Symbol references", detail: "Symbol references another symbol"},
	{verb: "OVERRIDES", layer: "code", sourceLabel: "Function", sourceProperty: "uid", evidence: "Type hierarchy", detail: "Method overrides a base method"},
	{verb: "QUERIES_TABLE", layer: "code", sourceLabel: "Function", sourceProperty: "uid", evidence: "Data access", detail: "Function queries a database table"},
	// deploy layer
	{verb: "DEPLOYS_FROM", layer: "deploy", sourceLabel: "Repository", sourceProperty: "id", evidence: "Deployment evidence", detail: "Repository deploys from a source", carriesSourceTool: true, sourceToolSourceLabel: "Repository"},
	{verb: "INSTANCE_OF", layer: "deploy", sourceLabel: "WorkloadInstance", sourceProperty: "id", evidence: "Workload model", detail: "Instance realizes a workload definition"},
	{verb: "RECONCILES_FROM", layer: "deploy", sourceLabel: "FluxKustomization", sourceProperty: "uid", evidence: "Flux GitOps", detail: "Flux Kustomization or HelmRelease reconciles from its source"},
	// infra layer
	{verb: "PROVISIONS_DEPENDENCY_FOR", layer: "infra", sourceLabel: "Repository", sourceProperty: "id", evidence: "Terraform", detail: "Repository provisions infrastructure for a target", carriesSourceTool: true, sourceToolSourceLabel: "Repository"},
	{verb: "USES_MODULE", layer: "infra", sourceLabel: "Repository", sourceProperty: "id", evidence: "Terraform modules", detail: "Repository consumes a module repository", carriesSourceTool: true, sourceToolSourceLabel: "Repository"},
	{verb: "DISCOVERS_CONFIG_IN", layer: "infra", sourceLabel: "Repository", sourceProperty: "id", evidence: "Config discovery", detail: "Repository discovers configuration in a target", carriesSourceTool: true, sourceToolSourceLabel: "Repository"},
	{verb: "MANAGES", layer: "infra", sourceLabel: "AtlantisProject", sourceProperty: "uid", targetIdentityProperty: "path", evidence: "Atlantis governance", detail: "Atlantis project manages a Terraform directory"},
	{verb: "ATLANTIS_DEPENDS_ON", layer: "infra", sourceLabel: "AtlantisProject", sourceProperty: "uid", evidence: "Atlantis governance", detail: "Atlantis project applies after another project"},
	{verb: "USES_WORKFLOW", layer: "infra", sourceLabel: "AtlantisProject", sourceProperty: "uid", evidence: "Atlantis governance", detail: "Atlantis project uses a custom workflow"},
	// SATISFIED_BY links a K8sResource (Crossplane Claim / XR) to the
	// CrossplaneXRD that satisfies it (canonical/crossplane/edges.go). Both
	// endpoints carry repo_id and are bound for scoped callers.
	{verb: "SATISFIED_BY", layer: "infra", sourceLabel: "K8sResource", sourceProperty: "uid", evidence: "Crossplane", detail: "Crossplane claim or composite resource is satisfied by an XRD"},
	// READS_REMOTE_STATE links a TerraformStateResource remote-state data
	// source to the TerraformBackend whose outputs it reads
	// (cloud/tfstate/cross_stack_edge_writer.go). Source scope binds via
	// MATCHES_STATE; target TerraformBackend carries repo_id.
	{verb: "READS_REMOTE_STATE", layer: "infra", sourceLabel: "TerraformStateResource", sourceProperty: "uid", evidence: "Terraform state", detail: "Terraform remote-state data source reads outputs from a Terraform backend"},
	// runtime layer
	{verb: "RUNS_ON", layer: "runtime", sourceLabel: "WorkloadInstance", sourceProperty: "id", evidence: "Runtime placement", detail: "Workload instance runs on a platform", carriesSourceTool: true, sourceToolSourceLabel: "WorkloadInstance"},
	{verb: "AWS_lambda_function_uses_image", layer: "runtime", sourceLabel: "CloudResource", sourceProperty: "uid", evidence: "Lambda container image", detail: "AWS Lambda function uses a container image", edgeScopeAttributable: true},
	// DEPENDS_ON spans both Workload->Workload and Repository->Repository edges
	// (#12709); both anchors carry unique id indexes and both endpoints are
	// target-attributable under scoped grants.
	{
		verb:                  "DEPENDS_ON",
		layer:                 "runtime",
		sourceLabel:           "Workload",
		sourceProperty:        "id",
		extraSourceAnchors:    []relationshipSourceAnchor{{label: "Repository", property: "id"}},
		evidence:              "Runtime dependency",
		detail:                "Workload or repository depends on another workload or repository",
		carriesSourceTool:     true,
		sourceToolSourceLabel: "Repository",
	},
	// security layer
	{verb: "INVOKES_CLOUD_ACTION", layer: "security", sourceLabel: "Function", sourceProperty: "uid", evidence: "IAM call analysis", detail: "Function invokes a cloud action"},
	// ops layer
	{verb: "READS_CONFIG_FROM", layer: "ops", sourceLabel: "Repository", sourceProperty: "id", evidence: "Config access", detail: "Repository reads configuration from a target", carriesSourceTool: true, sourceToolSourceLabel: "Repository"},
	{verb: "TAINT_FLOWS_TO", layer: "ops", sourceLabel: "Function", sourceProperty: "uid", evidence: "Taint analysis", detail: "Tainted data flows to a sink"},
}, cloudRelationshipVerbCatalog...)

// relationshipVerbByName indexes the catalog by upper-cased verb for O(1)
// lookup while preserving mixed-case entry.verb for Cypher and API echoes.
var relationshipVerbByName = func() map[string]relationshipVerbEntry {
	index := make(map[string]relationshipVerbEntry, len(relationshipVerbCatalog))
	for _, entry := range relationshipVerbCatalog {
		index[strings.ToUpper(entry.verb)] = entry
	}
	return index
}()

// relationshipCountCypher builds the bounded whole-graph count query for a verb.
// Anonymous endpoints `()` allow the backend relationship-type index to answer
// across all source labels without scanning any label population.
func relationshipCountCypher(entry relationshipVerbEntry) string {
	return "MATCH ()-[r:" + entry.verb + "]->()\n" +
		"RETURN count(r) AS count"
}

// relationshipEdgesCypher builds the indexed initial-page edge-slice query for
// a verb.
func relationshipEdgesCypher(entry relationshipVerbEntry, access querycontract.RepositoryAccessFilter) string {
	return relationshipEdgesCypherWithAnchor(entry, access, true)
}

func relationshipEdgesCypherWithAnchor(entry relationshipVerbEntry, access querycontract.RepositoryAccessFilter, indexed bool) string {
	return relationshipEdgesCypherForOptions(entry, access, relationshipEdgesQueryOptions{indexed: indexed})
}

func relationshipEdgesCypherFilteredWithAnchor(entry relationshipVerbEntry, access querycontract.RepositoryAccessFilter, indexed bool) string {
	return relationshipEdgesCypherForOptions(entry, access, relationshipEdgesQueryOptions{
		filterSourceTool: true,
		indexed:          indexed,
	})
}

// relationshipEdgesActiveAnchors returns the verb's source anchors that can
// still yield rows at or after opts.cursor in sorted source_label order.
func relationshipEdgesActiveAnchors(
	entry relationshipVerbEntry,
	cursor *pagination.RelationshipEdgeCursor,
) []relationshipSourceAnchor {
	anchors := entry.sourceAnchors()
	if cursor == nil {
		return anchors
	}
	active := make([]relationshipSourceAnchor, 0, len(anchors))
	for _, anchor := range anchors {
		if anchor.label < cursor.SourceLabel {
			continue
		}
		active = append(active, anchor)
	}
	return active
}

// relationshipEdgesCypherForOptions builds the bounded, source-label-anchored
// edge slice query for one catalog verb. Single-anchor verbs emit one MATCH
// statement; multi-anchor verbs (DEPENDS_ON) emit a CALL { ... UNION ALL ... }
// with caller grants, source_tool filters, and keyset cursor predicates pushed
// inside every branch BEFORE ORDER BY and LIMIT.
func relationshipEdgesCypherForOptions(
	entry relationshipVerbEntry,
	access querycontract.RepositoryAccessFilter,
	opts relationshipEdgesQueryOptions,
) string {
	anchors := relationshipEdgesActiveAnchors(entry, opts.cursor)
	if len(anchors) == 0 {
		anchors = entry.sourceAnchors()
	}
	if len(anchors) == 1 {
		return relationshipEdgesBranchCypher(entry, anchors[0], access, opts, false)
	}
	branches := make([]string, 0, len(anchors))
	for _, anchor := range anchors {
		branches = append(branches, relationshipEdgesBranchCypher(entry, anchor, access, opts, true))
	}
	return "CALL {\n" + strings.Join(branches, "\nUNION ALL\n") + "\n}\n" +
		"RETURN source_label,\n" +
		"       cursor_source_key,\n" +
		"       cursor_target_key,\n" +
		"       source_id,\n" +
		"       source_name,\n" +
		"       target_id,\n" +
		"       target_name,\n" +
		"       evidence,\n" +
		"       source_tool, source_node_label, source_repo_id, source_file_path,\n" +
		"       target_node_label, target_repo_id, target_file_path\n" +
		"ORDER BY source_label, cursor_source_key, cursor_target_key\n" +
		"LIMIT $limit"
}

// relationshipEdgeEndpointProjections are the additive endpoint-context
// columns read from the already-matched s and t nodes (no extra MATCH hop).
// The label is source_node_label, never source_label: cursors read the anchor.
var relationshipEdgeEndpointProjections = []string{
	"labels(s)[0] AS source_node_label",
	"s.repo_id AS source_repo_id",
	"coalesce(s.relative_path, s.path) AS source_file_path",
	"labels(t)[0] AS target_node_label",
	"t.repo_id AS target_repo_id",
	"coalesce(t.relative_path, t.path) AS target_file_path",
}

func relationshipEdgesBranchCypher(
	entry relationshipVerbEntry,
	anchor relationshipSourceAnchor,
	access querycontract.RepositoryAccessFilter,
	opts relationshipEdgesQueryOptions,
	includeSourceLabel bool,
) string {
	targetKeyExpr := targetCursorKeyExpr(entry)
	where := relationshipEdgesBranchWhere(entry, anchor, access, opts, targetKeyExpr)
	returnCols := make([]string, 0, 10+len(relationshipEdgeEndpointProjections))
	if includeSourceLabel {
		returnCols = append(returnCols, "'"+anchor.label+"' AS source_label")
	}
	returnCols = append(returnCols,
		"s."+anchor.property+" AS cursor_source_key",
		targetKeyExpr+" AS cursor_target_key",
		"coalesce(s.id, s.uid, s.name, s.path) AS source_id",
		"coalesce(s.name, s.path, s.id, s.uid) AS source_name",
		targetIdentityCoalesce(entry)+" AS target_id",
		"coalesce(t.name, t.path, t.id, t.uid) AS target_name",
		"r.rationale AS evidence",
		"r.source_tool AS source_tool",
	)
	returnCols = append(returnCols, relationshipEdgeEndpointProjections...)
	returnCols = append(returnCols, relationshipEdgeExtraReturnColumns(entry)...)
	return "MATCH (s:" + anchor.label + ")-[r:" + entry.verb + "]->(t)\n" +
		where +
		"RETURN " + strings.Join(returnCols, ",\n       ") + "\n" +
		"ORDER BY s." + anchor.property + ", " + targetKeyExpr + "\n" +
		"LIMIT $limit"
}

func relationshipEdgesBranchWhere(
	entry relationshipVerbEntry,
	anchor relationshipSourceAnchor,
	access querycontract.RepositoryAccessFilter,
	opts relationshipEdgesQueryOptions,
	targetKeyExpr string,
) string {
	predicates := make([]string, 0, 4)
	if opts.filterSourceTool {
		predicates = append(predicates, "r.source_tool = $source_tool")
	}
	cursorOnAnchor := opts.cursor != nil && opts.cursor.SourceLabel == anchor.label
	if opts.indexed && !cursorOnAnchor {
		predicates = append(predicates, "s."+anchor.property+" IS NOT NULL")
	}
	if cursorOnAnchor {
		predicates = append(predicates, relationshipEdgesCursorPredicate(
			anchor.property,
			targetKeyExpr,
			opts.cursor.SourceNull,
			opts.indexed,
		))
	}
	if access.Scoped() {
		scalars, _ := access.ScopeGrantInlineScalars()
		predicates = append(predicates, relationshipEdgesScopeExpr(entry, scalars))
	}
	if len(predicates) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(predicates, " AND ") + "\n"
}

// relationshipEdgesCursorPredicate builds the strict keyset continuation
// predicate aligned with Neo4j ascending ORDER BY s.<prop>, <targetKeyExpr>
// (where NULL sorts strictly after all non-null strings).
//   - sourceNull == true: all non-null anchors were visited; resume strictly
//     within the NULL tail (`s.<prop> IS NULL AND <target> > $cursor_target`).
//   - sourceNull == false && indexed: range-seekable prefix on non-null anchors
//     (`s.<prop> >= $cursor_source AND (...)`) so Neo4j can use
//     NodeUniqueIndexSeekByRange; callers fall back to the complete predicate
//     when fewer than limit+1 non-null rows remain.
//   - sourceNull == false && !indexed: complete continuation preserving NULL
//     anchors after non-null rows via `((...) OR s.<prop> IS NULL)`.
func relationshipEdgesCursorPredicate(sourceProp, targetKeyExpr string, sourceNull, indexed bool) string {
	if sourceNull {
		return "s." + sourceProp + " IS NULL AND " + targetKeyExpr + " > $cursor_target"
	}
	nonNull := "s." + sourceProp + " >= $cursor_source AND " +
		"(s." + sourceProp + " > $cursor_source OR " + targetKeyExpr + " > $cursor_target)"
	if indexed {
		return nonNull
	}
	return "((" + nonNull + ") OR s." + sourceProp + " IS NULL)"
}

// encodeRelationshipEdgeNextCursor serializes the keyset boundary of the last
// returned row, distinguishing NULL anchor properties from empty strings so
// continuation pages stay aligned with Neo4j NULL-last ascending ORDER BY.
func encodeRelationshipEdgeNextCursor(
	entry relationshipVerbEntry,
	tool string,
	cursor *pagination.RelationshipEdgeCursor,
	last map[string]any,
) (string, error) {
	activeAnchors := relationshipEdgesActiveAnchors(entry, cursor)
	defaultLabel := entry.sourceLabel
	if len(activeAnchors) > 0 {
		defaultLabel = activeAnchors[0].label
	}
	sourceLabel := StringVal(last, "source_label")
	if sourceLabel == "" {
		sourceLabel = defaultLabel
	}
	var (
		sourceKey  string
		sourceNull bool
	)
	if rawSourceKey, ok := last["cursor_source_key"]; !ok {
		sourceKey = StringVal(last, "source_id")
	} else if rawSourceKey == nil {
		sourceNull = true
	} else {
		sourceKey = StringVal(last, "cursor_source_key")
	}
	targetKey := StringVal(last, "cursor_target_key")
	if _, ok := last["cursor_target_key"]; !ok {
		targetKey = StringVal(last, "target_id")
	}
	return pagination.EncodeRelationshipEdgeCursor(pagination.RelationshipEdgeCursor{
		Verb:        entry.verb,
		SourceTool:  tool,
		SourceLabel: sourceLabel,
		SourceKey:   sourceKey,
		SourceNull:  sourceNull,
		TargetKey:   targetKey,
	})
}

// targetIdentityCoalesceProperties returns the coalesce() property order for
// the target_id projection.
func targetIdentityCoalesceProperties(entry relationshipVerbEntry) []string {
	order := []string{"id", "uid", "name", "path"}
	if entry.targetIdentityProperty == "" {
		return order
	}
	out := make([]string, 0, len(order))
	out = append(out, entry.targetIdentityProperty)
	for _, property := range order {
		if property == entry.targetIdentityProperty {
			continue
		}
		out = append(out, property)
	}
	return out
}

func coalesceExpr(variable string, properties []string) string {
	parts := make([]string, 0, len(properties))
	for _, property := range properties {
		parts = append(parts, variable+"."+property)
	}
	return "coalesce(" + strings.Join(parts, ", ") + ")"
}

// importsTargetIdentityExpr is the language-qualified target_id projection for
// IMPORTS (#6102, #8168). Both null guards prevent literal "<nil>" output when
// a Module lacks name or lang.
const importsTargetIdentityExpr = "coalesce(t.id, t.uid, " +
	"CASE WHEN t.name IS NULL THEN NULL ELSE t.name + '@' + coalesce(t.lang, '') END, " +
	"t.path)"

// targetIdentityCoalesce builds the target_id RETURN projection expression.
func targetIdentityCoalesce(entry relationshipVerbEntry) string {
	if entry.targetIdentityExpr != "" {
		return entry.targetIdentityExpr
	}
	return coalesceExpr("t", targetIdentityCoalesceProperties(entry))
}

// targetCursorKeyExpr builds the non-null string key expression aligned with
// target_id for deterministic keyset pagination and tie-breaking.
func targetCursorKeyExpr(entry relationshipVerbEntry) string {
	if entry.targetIdentityExpr != "" {
		return "coalesce(" + entry.targetIdentityExpr + ", '')"
	}
	properties := targetIdentityCoalesceProperties(entry)
	parts := make([]string, 0, len(properties)+1)
	for _, property := range properties {
		parts = append(parts, "t."+property)
	}
	parts = append(parts, "''")
	return "coalesce(" + strings.Join(parts, ", ") + ")"
}

// relationshipEdgesScopeExpr builds the #5167 access-scope WHERE-body for a
// verb (no leading "WHERE"). Source s is always bound; target t is bound when
// querycontract.RelationshipVerbTargetAttributable reports the verb target-
// attributable. Edge-scope-attributable verbs (AWS_lambda_function_uses_image)
// fold `r.scope_id IN $allowed_scope_ids` into the flat source OR-group.
func relationshipEdgesScopeExpr(entry relationshipVerbEntry, scalars []string) string {
	if entry.edgeScopeAttributable {
		disjuncts := append(infraResourceScopeCoreDisjuncts("s", scalars),
			"r.scope_id IN $allowed_scope_ids")
		return "(" + strings.Join(disjuncts, " OR ") + ")"
	}
	clauses := []string{relationshipEndpointScopePredicate("s", scalars)}
	if querycontract.RelationshipVerbTargetAttributable(entry.verb) {
		clauses = append(clauses, relationshipEndpointScopePredicate("t", scalars))
	}
	return strings.Join(clauses, " AND ")
}

// relationshipEndpointScopePredicate binds a relationships/edges endpoint alias
// to the caller's grant via durable provenance (infraResourceScopeCoreDisjuncts,
// excluding DEFINES so shared-name Workloads cannot leak cross-tenant edges).
func relationshipEndpointScopePredicate(alias string, scalars []string) string {
	return "(" + strings.Join(infraResourceScopeCoreDisjuncts(alias, scalars), " OR ") + ")"
}

// relationshipSourceToolBreakdownCyphers builds one source_tool aggregate per
// owning source label. Labels and relationship types come only from the fixed
// catalog.
func relationshipSourceToolBreakdownCyphers() []string {
	ownerOrder := make([]string, 0, 2)
	verbsByOwner := make(map[string][]string, 2)
	for _, entry := range relationshipVerbCatalog {
		if !entry.carriesSourceTool {
			continue
		}
		owner := entry.sourceToolSourceLabel
		if _, ok := verbsByOwner[owner]; !ok {
			ownerOrder = append(ownerOrder, owner)
		}
		verbsByOwner[owner] = append(verbsByOwner[owner], entry.verb)
	}

	queries := make([]string, 0, len(ownerOrder))
	for _, owner := range ownerOrder {
		queries = append(queries,
			"MATCH (s:"+owner+")-[r:"+strings.Join(verbsByOwner[owner], "|")+"]->()\n"+
				"WHERE r.source_tool IS NOT NULL\n"+
				"RETURN type(r) AS verb, r.source_tool AS source_tool, count(r) AS count\n"+
				"ORDER BY verb, source_tool",
		)
	}
	return queries
}
