// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// fenceNewerOrEqual admits a row whose fence is not older than the stored
// node's under the generation-aware rule the #12257 read models use
// (#12769). The fencing token is a per-work-item lease token that restarts
// at 1 every generation, so it orders only writes of one generation: the
// same generation compares the token, then observed_at; different
// generations compare observed_at, then the token, then the greater
// generation_id. A newer generation on its first lease therefore replaces an
// older generation that retried, a late retry of the older generation never
// regresses the newer one, and of two generations with the same
// (observed_at, token) exactly one wins in either arrival order, as in
// graphmodel.Fence.After.
const fenceNewerOrEqual = `((coalesce(n.generation_id, '') = row.generation_id AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.observed_at_ns >= n.observed_at_ns))) OR (coalesce(n.generation_id, '') <> row.generation_id AND (row.observed_at_ns > n.observed_at_ns OR (row.observed_at_ns = n.observed_at_ns AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.generation_id > coalesce(n.generation_id, '')))))))`

// fenceIsWinner admits a row only when the stored node carries exactly its
// fence (generation, token, and observed_at), that is, after the node
// statements accepted this row. Edge writes and retracts of an outranked row
// are skipped.
const fenceIsWinner = `coalesce(n.generation_id, '') = row.generation_id AND n.fencing_token = row.fencing_token AND n.observed_at_ns = row.observed_at_ns`

// fenceRejectedReturn reports, as the counted-write column, how many matched
// rows the stored node's fence outranked. The writer reads it through
// sourcecypher.CountedWriteExecutor and reports it as
// graphmodel.WriteStats.FenceRejected; a plain executor ignores the row. An
// aggregate with no grouping key returns exactly one row, even when nothing
// matched.
const fenceRejectedReturn = `
RETURN count(CASE WHEN admitted THEN null ELSE 1 END) AS ` + sourcecypher.MatchedCountColumn

// NodeCreateCypherTemplate MERGEs the node on id alone (a unique id
// constraint backs every label) and stamps every property and the fence only
// when the MERGE creates it, so a replay on a matched node sets nothing.
// Null property values are skipped by the map merge.
const NodeCreateCypherTemplate = `UNWIND $rows AS row
MERGE (n:{{label}} {id: row.id})
ON CREATE SET n += row.props, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source`

// NodeUpdateCypherTemplate resyncs a matched node when the row's fence is
// not older and its content hash differs. The hash covers the properties,
// fence, scope, and generation, so a replay sets zero properties. A null in
// row.props removes the stored property. It returns the count of matched
// rows the stored fence rejected (fenceRejectedReturn).
const NodeUpdateCypherTemplate = `UNWIND $rows AS row
MATCH (n:{{label}} {id: row.id})
WITH n, row, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted AND coalesce(n.content_hash, '') <> row.content_hash THEN [1] ELSE [] END |
  SET n += row.props, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source)` +
	fenceRejectedReturn

// EdgeMergeCypherTemplate MERGEs one owned edge on its endpoint pair. The
// anchor is MATCHed, never MERGEd: an absent anchor writes no edge and no
// stub node. The node must carry the row's fence, so an outranked write adds
// nothing. Stamps are set only on create; a replay sets nothing.
const EdgeMergeCypherTemplate = `UNWIND $rows AS row
MATCH (n:{{label}} {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (t:{{target}} {{{key}}: row.target_key})
MERGE {{pattern}}
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// EdgeRetractCypherTemplate deletes the node's owned edges that are not in
// its current desired set. Each edge is keyed type|anchor-identity, the same
// key the writer builds the keep list from, so a full replay retracts
// nothing. Either image label keys by digest, so an edge to a multi-arch
// :ContainerImageIndex is kept exactly like one to a :ContainerImage. The relationship types are the label's own, so no other writer's
// edge is touched. Gated on the winning fence like the merges.
const EdgeRetractCypherTemplate = `UNWIND $rows AS row
MATCH (n:{{label}} {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (n)-[e:{{rels}}]-(t)
WITH e, row, type(e) + '|' + CASE WHEN t:ContainerImage OR t:ContainerImageIndex THEN t.digest WHEN t:Environment THEN t.name ELSE t.id END AS key
WHERE NOT key IN row.keep
DELETE e`

// NodeDeleteCypherTemplate removes a tombstoned node and every edge on it,
// when the tombstone's fence is not older than the stored node's. It returns
// the count of matched rows the stored fence rejected (fenceRejectedReturn).
const NodeDeleteCypherTemplate = `UNWIND $rows AS row
MATCH (n:{{label}} {id: row.id})
WITH n, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted THEN [1] ELSE [] END | DETACH DELETE n)` +
	fenceRejectedReturn

// ComponentRetractCypher deletes an SBOM document's stale CONTAINS_COMPONENT
// edges. It runs before the node update so it can still read the stored
// subject digest: edges under a digest that is no longer the document's
// subject are always stale; edges under the current digest are retracted
// against the keep list only when the document's components all decoded.
// The image is seeked by digest (the stored and the new one), never by a
// label scan, and the edge by its document_id identity.
const ComponentRetractCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceNewerOrEqual + `
UNWIND [d IN [n.subject_digest, row.subject_digest] WHERE d IS NOT NULL] AS digest
WITH DISTINCT row, digest
MATCH (img:ContainerImage {digest: digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
WITH e, row, img, img.digest + '|' + CASE WHEN t:PackageVersion THEN 'PackageVersion|' + t.package_id + '|' + t.version ELSE 'Package|' + t.uid END AS key
WHERE img.digest <> coalesce(row.subject_digest, '') OR (row.components_complete AND NOT key IN row.keep)
DELETE e`

// ComponentIndexRetractCypher is ComponentRetractCypher for the
// CONTAINS_COMPONENT edges of a multi-arch :ContainerImageIndex, seeked by
// the container_image_index_digest index.
const ComponentIndexRetractCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceNewerOrEqual + `
UNWIND [d IN [n.subject_digest, row.subject_digest] WHERE d IS NOT NULL] AS digest
WITH DISTINCT row, digest
MATCH (img:ContainerImageIndex {digest: digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
WITH e, row, img, img.digest + '|' + CASE WHEN t:PackageVersion THEN 'PackageVersion|' + t.package_id + '|' + t.version ELSE 'Package|' + t.uid END AS key
WHERE img.digest <> coalesce(row.subject_digest, '') OR (row.components_complete AND NOT key IN row.keep)
DELETE e`

// ComponentPackageMergeCypher MERGEs (ContainerImage)-[:CONTAINS_COMPONENT
// {document_id}]->(Package) for an exact package uid. Both endpoints are
// MATCHed; the document must carry the row's fence.
const ComponentPackageMergeCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (img:ContainerImage {digest: row.via_digest})
MATCH (t:Package {uid: row.target_key})
MERGE (img)-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ComponentIndexPackageMergeCypher is ComponentPackageMergeCypher from a
// multi-arch :ContainerImageIndex, seeked by its digest index.
const ComponentIndexPackageMergeCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (img:ContainerImageIndex {digest: row.via_digest})
MATCH (t:Package {uid: row.target_key})
MERGE (img)-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ComponentVersionMergeCypher MERGEs the CONTAINS_COMPONENT edge to a
// PackageVersion matched on package_id (package_version_package_id index)
// and version. SBOM components carry no version uid, so more than one match
// is ambiguous and writes no edge: the size(...) = 1 guard fails closed.
const ComponentVersionMergeCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (img:ContainerImage {digest: row.via_digest})
MATCH (t:PackageVersion {package_id: row.target_key})
WHERE t.version = row.target_version
WITH row, img, collect(t) AS versions
WHERE size(versions) = 1
WITH row, img, versions[0] AS t
MERGE (img)-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ComponentIndexVersionMergeCypher is ComponentVersionMergeCypher from a
// multi-arch :ContainerImageIndex, with the same size(...) = 1 ambiguity
// guard.
const ComponentIndexVersionMergeCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceIsWinner + `
MATCH (img:ContainerImageIndex {digest: row.via_digest})
MATCH (t:PackageVersion {package_id: row.target_key})
WHERE t.version = row.target_version
WITH row, img, collect(t) AS versions
WHERE size(versions) = 1
WITH row, img, versions[0] AS t
MERGE (img)-[e:CONTAINS_COMPONENT {document_id: row.id}]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ComponentDeleteCypher deletes a tombstoned SBOM document's
// CONTAINS_COMPONENT edges before the node itself is deleted. The edges
// hang off the image, not the document, so DETACH DELETE of the node alone
// would strand them.
const ComponentDeleteCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceNewerOrEqual + `
MATCH (img:ContainerImage {digest: n.subject_digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->()
DELETE e`

// ComponentIndexDeleteCypher is ComponentDeleteCypher for the edges that
// hang off a multi-arch :ContainerImageIndex.
const ComponentIndexDeleteCypher = `UNWIND $rows AS row
MATCH (n:SBOMDocument {id: row.id})
WHERE ` + fenceNewerOrEqual + `
MATCH (img:ContainerImageIndex {digest: n.subject_digest})-[e:CONTAINS_COMPONENT {document_id: row.id}]->()
DELETE e`

func render(template string, label string) string {
	return strings.ReplaceAll(template, "{{label}}", label)
}

// renderEdgeMerge renders the owned-edge MERGE for one physical anchor
// label: edge.targetLabel itself, or, for an image anchor, either label
// imageTargets names.
func renderEdgeMerge(label string, edge edgeSpec, target string) string {
	pattern := "(n)-[e:" + edge.rel + "]->(t)"
	if edge.inbound {
		pattern = "(t)-[e:" + edge.rel + "]->(n)"
	}
	return strings.NewReplacer(
		"{{label}}", label, "{{target}}", target,
		"{{key}}", anchorKeys[target], "{{pattern}}", pattern,
	).Replace(EdgeMergeCypherTemplate)
}

func renderEdgeRetract(spec labelSpec) string {
	return strings.NewReplacer("{{label}}", spec.label, "{{rels}}", strings.Join(spec.relTypes(), "|")).
		Replace(EdgeRetractCypherTemplate)
}
