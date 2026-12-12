// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"regexp"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// relationshipTypeTokenPattern matches a Cypher relationship pattern's bracket
// body -- "[:TYPE]", "[r:TYPE]", "[:A|B|C]", "[:TYPE*1..5]" -- and captures
// the pipe-separated type list. It intentionally does not match node-label
// brackets: those use parentheses ("(n:Label)"), never square brackets, in
// Cypher syntax, so this pattern cannot mistake a node label for a
// relationship type. A trailing variable-length quantifier ("*1..5") is not
// part of the identifier character class, so it is left unmatched and never
// pollutes the captured type list.
var relationshipTypeTokenPattern = regexp.MustCompile(
	`\[\s*(?:[A-Za-z_][A-Za-z0-9_]*)?\s*:\s*([A-Za-z_][A-Za-z0-9_]*(?:\s*\|\s*[A-Za-z_][A-Za-z0-9_]*)*)`,
)

// ExtractRelationshipTypeTokens returns every relationship-type token a
// Cypher string's relationship patterns name, in source order, including
// duplicates. It handles a bound or anonymous relationship variable
// ("-[:A]->", "-[r:A]->"), either arrow direction, a pipe-separated type
// union ("-[:A|B|C]->", split into "A","B","C"), and a variable-length
// quantifier ("-[:A*1..3]->", which does not affect extraction since "*" is
// outside the identifier character class). Node labels are out of scope (see
// package doc comment on TestImpactBlastRadiusQueriesOnlyTraverseDisclosedEdges).
func ExtractRelationshipTypeTokens(cypher string) []string {
	var tokens []string
	for _, match := range relationshipTypeTokenPattern.FindAllStringSubmatch(cypher, -1) {
		for _, token := range strings.Split(match[1], "|") {
			tokens = append(tokens, strings.TrimSpace(token))
		}
	}
	return tokens
}

// distinctStrings returns the unique values in values, preserving first-seen
// order.
func distinctStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// unmaterializedAnnotatedImpactEdgeTypes is the explicit escape hatch for an
// edge type traversed by an impact/blast-radius query that owns no
// coverage-edge-type list (so it has no coverage/complete API disclosure)
// and that EdgeMaterializationCoverage does not yet recognize as
// materialized, but that has been manually reviewed and accepted -- for
// example, a known future-writer edge tracked by its own issue. Empty today:
// every edge every blastRadiusGateQueries entry traverses is either
// owned by that query's coverage-edge-type list or genuinely materialized
// per EdgeMaterializationCoverage. A new entry here is a deliberate,
// reviewed exception, not a place to silence a real gap -- prefer adding a
// coverage-edge-type list entry (if the target_type has one) or a real
// writer instead.
var unmaterializedAnnotatedImpactEdgeTypes = map[string]struct{}{}

// blastRadiusGateQuery names one production Cypher constant in
// blast_radius.go the #5335 edge-materialization gate audits.
type blastRadiusGateQuery struct {
	// ConstName is the Go identifier of the `const ... = \`...\`` literal in
	// blast_radius.go, verified present as a literal string constant
	// by TestImpactBlastRadiusGateQueriesAreLiteralConstants (the "LITERAL-ONLY
	// discipline" anti-false-green mitigation).
	ConstName string
	// Cypher is the constant's value, referenced directly (not re-parsed)
	// since it lives in the same package.
	Cypher string
	// CoverageEdgeTypes is the coverage-edge-type list this query's
	// target_type owns and discloses via the API response's coverage/complete
	// fields (sqlTableBlastRadiusEdgeTypes, crossplaneXrdBlastRadiusEdgeTypes).
	// Nil for a query whose target_type has no coverage list at all
	// (repository, terraform_module): every edge type such a query traverses
	// must instead be genuinely materialized (EdgeMaterializationCoverage) or
	// explicitly annotated (unmaterializedAnnotatedImpactEdgeTypes), since
	// there is no coverage/complete field to disclose an unwritten edge.
	CoverageEdgeTypes []string
	// MinDistinctEdgeTypes is the positive-extraction floor: the minimum
	// number of distinct relationship-type tokens this query must yield.
	// Seeded from today's known token count so a tokenizer regression that
	// silently drops tokens fails this floor instead of vacuously passing an
	// empty or partial extraction.
	MinDistinctEdgeTypes int
}

// blastRadiusGateQueries is the closed list of production Cypher
// constants in blast_radius.go this gate audits: the six
// target_type-scoped blast-radius queries feeding blastRadiusAffected's
// switch, plus the shared tier-lookup query. See the package-level doc
// comment on TestImpactBlastRadiusQueriesOnlyTraverseDisclosedEdges for the
// v1 scope limit (this file only, not every "impact" query in the package).
// blastRadiusGateQueries audits the edge types traversed by the
// blast-radius queries. It builds each query with a NON-scoped access filter so
// the audited text is the base (grant-predicate-free) shape -- the #5167 W3 P1
// grant predicate only adds an `a.id/repo.id IN $...` node filter for scoped
// callers and traverses no additional edge types, so the edge-disclosure audit
// is identical for both shapes.
var blastRadiusGateQueries = func() []blastRadiusGateQuery {
	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	return []blastRadiusGateQuery{
		{ConstName: "blastRadiusRepositoryCypher", Cypher: BlastRadiusRepositoryQuery(unscoped), MinDistinctEdgeTypes: 5},
		{ConstName: "blastRadiusRepositoryOutgoingCypher", Cypher: BlastRadiusRepositoryOutgoingQuery(unscoped), MinDistinctEdgeTypes: 3},
		{ConstName: "blastRadiusRepositoryCrossplaneCypher", Cypher: BlastRadiusRepositoryCrossplaneQuery(unscoped), MinDistinctEdgeTypes: 3},
		{ConstName: "blastRadiusTerraformSourceReposCypher", Cypher: blastRadiusTerraformSourceReposQuery(unscoped), MinDistinctEdgeTypes: 2},
		{ConstName: "blastRadiusDependentsByIDCypher", Cypher: blastRadiusDependentsByIDQuery(unscoped), MinDistinctEdgeTypes: 5},
		{ConstName: "blastRadiusDependentsOutgoingByIDCypher", Cypher: BlastRadiusDependentsOutgoingByIDQuery(unscoped), MinDistinctEdgeTypes: 3},
		{ConstName: "blastRadiusCrossplaneCypher", Cypher: blastRadiusCrossplaneQuery(unscoped), CoverageEdgeTypes: crossplaneXrdBlastRadiusEdgeTypes, MinDistinctEdgeTypes: 3},
		{ConstName: "blastRadiusSqlTableCypher", Cypher: BlastRadiusSqlTableQuery(unscoped), CoverageEdgeTypes: sqlTableBlastRadiusEdgeTypes, MinDistinctEdgeTypes: 9},
		{ConstName: "blastRadiusTierLookupCypher", Cypher: blastRadiusTierLookupCypher, MinDistinctEdgeTypes: 1},
	}
}()

// resolveImpactEdgeType reports whether edgeType, traversed by query, is
// disclosed rather than silent: owned by query's coverage-edge-type list
// (disclosed via the API coverage/complete fields either way), genuinely
// materialized per EdgeMaterializationCoverage, or explicitly annotated in
// unmaterializedAnnotatedImpactEdgeTypes.
func resolveImpactEdgeType(query blastRadiusGateQuery, edgeType string) (ok bool, reason string) {
	for _, owned := range query.CoverageEdgeTypes {
		if owned == edgeType {
			return true, ""
		}
	}
	if querycontract.EdgeMaterializationCoverage(edgeType).Materialized {
		return true, ""
	}
	if _, annotated := unmaterializedAnnotatedImpactEdgeTypes[edgeType]; annotated {
		return true, ""
	}
	return false, "edge type " + edgeType + " traversed by " + query.ConstName +
		" is neither in its coverage-edge-type list, materialized per EdgeMaterializationCoverage, " +
		"nor in unmaterializedAnnotatedImpactEdgeTypes -- add a writer and a coverage-edge-type " +
		"list entry, or explicitly annotate it as unmaterialized"
}

// The repository impact edge contract lives beside the token gate above
// because the gate and gitops_traversal_test.go pin every repository impact
// traversal's relationship types to these sets.

// incomingRepositoryImpactEdgeTypes and outgoingRepositoryImpactEdgeTypes
// are the ONE shared directional definition of repository impact edges for
// blast radius and change surface, built from the STORED directions the
// writers use: DEPENDS_ON, USES_MODULE and READS_CONFIG_FROM run
// consumer->provider and CORRELATES_DEPLOYABLE_UNIT runs app->hub, so they are
// read INCOMING; DISCOVERS_CONFIG_IN runs hub->app and
// PROVISIONS_DEPENDENCY_FOR provider->consumer, so they are read OUTGOING.
// DEPLOYS_FROM sits in both sets, but each stored edge is walked in at most one
// direction, chosen by its evidence_kinds (#12670; see
// classifyDeploysFromEvidence and deploysFromHubOwnAppClause). Walking any
// one edge both ways reports an anchor's own upstream (F1), a consumer's
// provisioner (F2), or a sibling app through a shared hub (F7, #12644). The
// impact README holds the full table. The Cypher constants stay string
// literals for the #5335 gate; gitops_traversal_test.go pins their token sets
// to these maps.
var incomingRepositoryImpactEdgeTypes = map[string]struct{}{
	"DEPENDS_ON":                 {},
	"USES_MODULE":                {},
	"READS_CONFIG_FROM":          {},
	"CORRELATES_DEPLOYABLE_UNIT": {},
	"DEPLOYS_FROM":               {},
}

var outgoingRepositoryImpactEdgeTypes = map[string]struct{}{
	"PROVISIONS_DEPENDENCY_FOR": {},
	"DEPLOYS_FROM":              {},
	"DISCOVERS_CONFIG_IN":       {},
}

// deploysFromDeployerEvidenceKinds are the evidence kinds that store a
// DEPLOYS_FROM edge deployer -> the repository whose code or artifact it
// deploys. Two families: control-plane sources (an ArgoCD Application
// source, an ApplicationSet template source written from the control
// repository, a Flux GitRepository source, a Crossplane package install) and
// image references (a Helm values image_repositories entry, a Kustomize
// images entry, a Docker Compose image). An image reference names an artifact
// the source repository rolls out; the source never reads the target's files,
// so a change to the target does not change the source, while a change to the
// source changes how the target runs. These edges are walked OUTGOING. A hub
// values file that only sets an app's image is therefore still a hub edge.
var deploysFromDeployerEvidenceKinds = []string{
	string(relationships.EvidenceKindArgoCDAppSource),
	string(relationships.EvidenceKindArgoCDApplicationSetTemplateSource),
	string(relationships.EvidenceKindCrossplanePackageInstall),
	string(relationships.EvidenceKindDockerComposeImage),
	string(relationships.EvidenceKindFluxGitRepositorySource),
	string(relationships.EvidenceKindHelmValues),
	string(relationships.EvidenceKindKustomizeImage),
}

// deploysFromConsumerEvidenceKinds are the evidence kinds that store a
// DEPLOYS_FROM edge consumer -> the repository whose files it reads: a Helm
// chart dependency, a Kustomize resource or Helm chart, a Docker Compose build
// context, a Dockerfile source label, a GitHub Actions reusable workflow, and
// an ApplicationSet deploy source (written deployed repository -> config
// repository). A change to the provider's files changes what the consumer
// renders or runs, so these edges are walked INCOMING.
var deploysFromConsumerEvidenceKinds = []string{
	string(relationships.EvidenceKindArgoCDApplicationSetDeploySource),
	string(relationships.EvidenceKindDockerComposeBuildContext),
	string(relationships.EvidenceKindDockerfileSourceLabel),
	string(relationships.EvidenceKindGitHubActionsLocalReusableWorkflow),
	string(relationships.EvidenceKindGitHubActionsReusableWorkflow),
	string(relationships.EvidenceKindHelmChart),
	string(relationships.EvidenceKindKustomizeHelmChart),
	string(relationships.EvidenceKindKustomizeResource),
}

// deploysFromDirection is the impact direction one DEPLOYS_FROM edge's
// evidence supports.
type deploysFromDirection int

const (
	// deploysFromUnclassified: no evidence kind places the edge (an asserted
	// edge carries none; a future kind is unknown here). Fails closed: the
	// edge is walked in neither direction.
	deploysFromUnclassified deploysFromDirection = iota
	// deploysFromDeployer: walked outgoing only.
	deploysFromDeployer
	// deploysFromConsumer: walked incoming only.
	deploysFromConsumer
)

// classifyDeploysFromEvidence places one DEPLOYS_FROM edge from its
// evidence_kinds (the raw, sorted EvidenceKind list the repo_dependency
// writer stores on every edge it aggregates). Any deployer kind wins: a hub
// edge that also carries, say, a Kustomize resource reference is still a hub
// edge, and walking it incoming would report the hub when the deployed app
// changes (F7). Otherwise any consumer kind makes it a consumer edge;
// otherwise it is unclassified. evidence_type and source_tool cannot do
// this: evidence_type names only the primary kind, and the argocd
// source_tool covers both directions.
func classifyDeploysFromEvidence(kinds []string) deploysFromDirection {
	consumer := false
	for _, kind := range kinds {
		if slices.Contains(deploysFromDeployerEvidenceKinds, kind) {
			return deploysFromDeployer
		}
		if slices.Contains(deploysFromConsumerEvidenceKinds, kind) {
			consumer = true
		}
	}
	if consumer {
		return deploysFromConsumer
	}
	return deploysFromUnclassified
}

// deploysFromOutgoingPathPredicate and deploysFromIncomingPathPredicate are
// the Cypher twins of repositoryImpactEdgeAdmitsDirection, rendered from the
// same kind lists. Each repository impact traversal binds `path` and ANDs one
// of them into its WHERE, so an edge the evidence does not admit in that
// direction is pruned before min(length(path)) and LIMIT, never after. A null
// evidence_kinds reads as empty: such an edge matches neither. Both are
// per-relationship predicates, so Neo4j keeps the pruning BFS expand.
//
// The incoming twin also drops a consumer edge that a hub stores toward one
// of its OWN apps (deploysFromHubOwnAppClause): a hub overlay whose Kustomize
// resource reads an app's base, while that app correlates back to the hub.
// Walking it incoming would report the hub when the app changes and then,
// over the hub's correlation edges, every sibling app (F7). The hub still
// reaches that app over its incoming correlation edge.
var (
	deploysFromOutgoingPathPredicate = " AND all(r IN relationships(path) WHERE type(r) <> 'DEPLOYS_FROM' OR " +
		cypherEvidenceKindIn(deploysFromDeployerEvidenceKinds) + ")"
	deploysFromIncomingPathPredicate = " AND all(r IN relationships(path) WHERE type(r) <> 'DEPLOYS_FROM' OR (" +
		cypherEvidenceKindIn(deploysFromConsumerEvidenceKinds) + " AND NOT " +
		cypherEvidenceKindIn(deploysFromDeployerEvidenceKinds) + deploysFromHubOwnAppClause + "))"
)

// deploysFromHubOwnAppClause is true for a DEPLOYS_FROM edge r whose target
// app has no CORRELATES_DEPLOYABLE_UNIT edge back to r's source. It is
// Cypher-only: the change-surface Go path filter sees just the path's own
// edges, so it admits a superset and relies on this clause in the consumers
// query (RunChangeSurfaceRepositoryConsumers) for the own-app rule.
//
// The WITH binds both endpoints before the MATCH so Neo4j expands from the
// app instead of scanning every CORRELATES_DEPLOYABLE_UNIT relationship
// (155,740 dbHits against 272,733 for a WHERE-equality form on a 2,186-node
// fan-in seed; the labels satisfy the queryplan unlabeled-anchor lint).
const deploysFromHubOwnAppClause = " AND NOT EXISTS { WITH endNode(r) AS app, startNode(r) AS hub MATCH (app:Repository)-[:CORRELATES_DEPLOYABLE_UNIT]->(hub:Repository) }"

// cypherEvidenceKindIn renders "r carries any of kinds" as a literal list.
// The kinds are EvidenceKind constants ([A-Z0-9_]), so quoting is exact.
func cypherEvidenceKindIn(kinds []string) string {
	quoted := make([]string, len(kinds))
	for i, kind := range kinds {
		quoted[i] = "'" + kind + "'"
	}
	return "any(k IN coalesce(r.evidence_kinds, []) WHERE k IN [" + strings.Join(quoted, ", ") + "])"
}

// repositoryImpactEdgeAdmitsDirection reports whether one stored edge may be
// walked in the given direction (outgoing = along its stored direction). Only
// DEPLOYS_FROM is partitioned by evidence; every other type is governed by
// the type-level incoming/outgoing sets alone. It is the Go twin of
// deploysFromOutgoingPathPredicate / deploysFromIncomingPathPredicate.
func repositoryImpactEdgeAdmitsDirection(relType string, evidenceKinds []string, outgoing bool) bool {
	if relType != "DEPLOYS_FROM" {
		return true
	}
	switch classifyDeploysFromEvidence(evidenceKinds) {
	case deploysFromDeployer:
		return outgoing
	case deploysFromConsumer:
		return !outgoing
	default:
		return false
	}
}

// repositoryImpactConsumerEdgeTypes is the incoming set the change-surface
// consumers branch admits, plus SATISFIED_BY for Crossplane consumer paths.
func repositoryImpactConsumerEdgeTypes() map[string]struct{} {
	out := make(map[string]struct{}, len(incomingRepositoryImpactEdgeTypes)+1)
	for edgeType := range incomingRepositoryImpactEdgeTypes {
		out[edgeType] = struct{}{}
	}
	out["SATISFIED_BY"] = struct{}{}
	return out
}

// repositoryImpactUpstreamEdgeTypes is the incoming-only subset: the
// dependency and app->hub correlation edges an outgoing walk must reject
// because they reach the anchor's own upstream dependencies or its
// deployment hub (and, one hop further, sibling apps), not repositories
// it impacts. DEPLOYS_FROM is in both sets, so it is absent here; the
// change-surface outgoing branch rejects its consumer and unclassified edges
// per edge through repositoryImpactEdgeAdmitsDirection instead.
func repositoryImpactUpstreamEdgeTypes() map[string]struct{} {
	out := make(map[string]struct{}, len(incomingRepositoryImpactEdgeTypes))
	for edgeType := range incomingRepositoryImpactEdgeTypes {
		if _, outgoing := outgoingRepositoryImpactEdgeTypes[edgeType]; !outgoing {
			out[edgeType] = struct{}{}
		}
	}
	return out
}
