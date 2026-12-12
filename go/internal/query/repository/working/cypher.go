// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	repoquery "github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

// Every read below anchors on (r:Repository {id: $repo_id}), a single-node
// seek on the repository_id uniqueness constraint, and either aggregates to
// one row or ends in LIMIT $scan_limit, which the reads set one past their
// bound so overflow is detected rather than hidden.

const (
	// RelationshipScanLimit bounds each direction of the related-repository
	// scan and each Crossplane read to this many distinct related
	// repositories.
	RelationshipScanLimit = 2000
	// EnvironmentScanLimit bounds each environment aggregate read.
	EnvironmentScanLimit = 200
)

// RepoLookupCypher resolves the anchor repository by its unique id.
const RepoLookupCypher = `
MATCH (r:Repository {id: $repo_id})
RETURN r.id AS id, r.name AS name, r.repo_slug AS repo_slug, r.remote_url AS remote_url
LIMIT 1
`

// relationshipScanTemplate aggregates every edge of the eight repository
// dependency types between the anchor and each related repository into one
// row per related repository, so the row count is the related-repository
// count, not the edge count. Each edge becomes a
// [type, evidence_type, source_tool, ci] tuple, where ci is 'ci' when the
// edge's persisted evidence_kinds hold one of $ci_evidence_kinds. The grant
// predicate on the related repository runs before the LIMIT, so a scoped
// caller's rows are never displaced by rows it may not see. Format verbs: the
// directed edge pattern and the grant predicate.
const relationshipScanTemplate = `
MATCH (r:Repository {id: $repo_id})%s(other:Repository)
WHERE other.id <> $repo_id%s
WITH other, collect(DISTINCT [type(rel), coalesce(rel.evidence_type, ''), coalesce(rel.source_tool, ''),
     CASE WHEN any(kind IN coalesce(rel.evidence_kinds, []) WHERE kind IN $ci_evidence_kinds) THEN 'ci' ELSE '' END]) AS edges
RETURN other.id AS other_id, other.name AS other_name, edges
ORDER BY other_name, other_id
LIMIT $scan_limit
`

// reverseDependentsTemplate counts distinct repositories with an incoming edge
// of the eight dependency types: the set the repository context route reports
// as consumers. It is an aggregate, so it stays exact past the scan limit.
// Format verbs: the type alternation and the grant predicate.
const reverseDependentsTemplate = `
MATCH (r:Repository {id: $repo_id})<-[:%s]-(dependent:Repository)
WHERE dependent.id <> $repo_id%s
RETURN count(DISTINCT dependent.id) AS reverse_dependents
`

// platformProvidersTemplate finds repositories whose CrossplaneXRDs satisfy
// claims the anchor declares, over the Claim -> XRD SATISFIED_BY shape
// impact/blast_radius.go traverses. A claim stays a K8sResource node; the
// SATISFIED_BY edge is the classification. Format verb: the grant predicate.
const platformProvidersTemplate = `
MATCH (r:Repository {id: $repo_id})-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(claim:K8sResource)-[:SATISFIED_BY]->(xrd:CrossplaneXRD)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(other:Repository)
WHERE other.id <> $repo_id%s
RETURN other.id AS other_id, other.name AS other_name, count(DISTINCT xrd) AS xrd_count, count(DISTINCT claim) AS claim_count
ORDER BY other_name, other_id
LIMIT $scan_limit
`

// platformConsumersTemplate finds repositories whose claims the anchor's
// CrossplaneXRDs satisfy. Format verb: the grant predicate.
const platformConsumersTemplate = `
MATCH (r:Repository {id: $repo_id})-[:REPO_CONTAINS]->(:File)-[:CONTAINS]->(xrd:CrossplaneXRD)<-[:SATISFIED_BY]-(claim:K8sResource)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(other:Repository)
WHERE other.id <> $repo_id%s
RETURN other.id AS other_id, other.name AS other_name, count(DISTINCT xrd) AS xrd_count, count(DISTINCT claim) AS claim_count
ORDER BY other_name, other_id
LIMIT $scan_limit
`

// EnvironmentInstancesCypher counts, per environment, the workloads the anchor
// defines and their materialized instances.
const EnvironmentInstancesCypher = `
MATCH (r:Repository {id: $repo_id})-[:DEFINES]->(w:Workload)<-[:INSTANCE_OF]-(inst:WorkloadInstance)
WHERE coalesce(inst.environment, '') <> ''
RETURN inst.environment AS environment, count(DISTINCT w) AS workload_count, count(DISTINCT inst) AS instance_count
ORDER BY environment
LIMIT $scan_limit
`

// EnvironmentOwnedEvidenceCypher counts, per environment, the deployment
// evidence artifacts the anchor repository's own files carry.
const EnvironmentOwnedEvidenceCypher = `
MATCH (r:Repository {id: $repo_id})-[:HAS_DEPLOYMENT_EVIDENCE]->(artifact:EvidenceArtifact)-[:TARGETS_ENVIRONMENT]->(env:Environment)
WHERE coalesce(env.name, '') <> ''
RETURN env.name AS environment, count(DISTINCT artifact) AS evidence_count
ORDER BY environment
LIMIT $scan_limit
`

// environmentTargetingEvidenceTemplate counts, per environment, the deployment
// evidence artifacts other repositories hold that target the anchor (for
// example an ArgoCD repository deploying it), as one connected pattern. The
// source repository carries the grant predicate. Format verb: the grant
// predicate.
const environmentTargetingEvidenceTemplate = `
MATCH (source:Repository)-[:HAS_DEPLOYMENT_EVIDENCE]->(artifact:EvidenceArtifact)-[:EVIDENCES_REPOSITORY_RELATIONSHIP]->(r:Repository {id: $repo_id}),
      (artifact)-[:TARGETS_ENVIRONMENT]->(env:Environment)
WHERE source.id <> $repo_id AND coalesce(env.name, '') <> ''%s
RETURN env.name AS environment, count(DISTINCT artifact) AS evidence_count
ORDER BY environment
LIMIT $scan_limit
`

// queries holds the grant-specific text of every section read.
type queries struct {
	outgoing          string
	incoming          string
	reverseDependents string
	providers         string
	consumers         string
	targetingEvidence string
}

// buildQueries renders the section reads for one caller grant. An unscoped
// caller gets no grant predicate.
func buildQueries(access querycontract.RepositoryAccessFilter) queries {
	types := repoquery.RepositoryDependencyRelationshipCypherAlternation()
	other := access.GraphPredicateOnProperty("other", "id")
	return queries{
		outgoing:          fmt.Sprintf(relationshipScanTemplate, "-[rel:"+types+"]->", other),
		incoming:          fmt.Sprintf(relationshipScanTemplate, "<-[rel:"+types+"]-", other),
		reverseDependents: fmt.Sprintf(reverseDependentsTemplate, types, access.GraphPredicateOnProperty("dependent", "id")),
		providers:         fmt.Sprintf(platformProvidersTemplate, other),
		consumers:         fmt.Sprintf(platformConsumersTemplate, other),
		targetingEvidence: fmt.Sprintf(environmentTargetingEvidenceTemplate, access.GraphPredicateOnProperty("source", "id")),
	}
}
