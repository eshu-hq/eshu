// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

// Batched UNWIND Cypher for documentation DOCUMENTS edges (issue #2231).
//
// A DOCUMENTS edge links an identity-only DocumentationSection node to the code
// entity or workload an exact-resolved documentation entity mention points at.
// The section node carries identity and a bounded excerpt handle only; the
// section body stays in the Postgres content/fact store (design 430). Both
// templates MERGE the section node inline (it has no separate node-writer phase)
// and are scoped by section.scope_id so the retract can remove a prior
// generation's edges without a repository anchor (documentation is scope-scoped,
// not repo-scoped).

// documentationMaterializedEdgeTypes is the documentation_edges family's
// owned relationship types (#12263 made it multi-type). Every type here is
// written by a template in this file and deleted by all three retracts;
// TestDocumentationRegistryMatchesRetractDisjunction pins them together.
var documentationMaterializedEdgeTypes = map[string]string{
	"DOCUMENTS":      "doc section to code entity, workload, or cloud resource (BatchCanonicalDocumentationEntityEdgeCypher and siblings)",
	"DOCUMENTS_REPO": "doc section to repository (BatchCanonicalDocumentationRepositoryEdgeCypher, BatchCanonicalDocumentationRepositoryURLEdgeCypher)",
}

// DocumentationMaterializedEdgeTypes returns the documentation_edges family's
// materialized relationship types keyed by type, each mapped to a short reason
// naming the template that writes it. It returns a copy so a caller cannot
// mutate the package's source of truth. The Ifá live baseline gate reads it
// to scope `assert-edges -domain documentation_edges` to the family's edges.
func DocumentationMaterializedEdgeTypes() map[string]string {
	out := make(map[string]string, len(documentationMaterializedEdgeTypes))
	for edgeType, reason := range documentationMaterializedEdgeTypes {
		out[edgeType] = reason
	}
	return out
}

const BatchCanonicalDocumentationEntityEdgeCypher = `UNWIND $rows AS row
MATCH (target:Function|Class|Struct|Interface|TypeAlias|Enum|File|SqlTable {uid: row.target_entity_id})
MERGE (section:DocumentationSection {uid: row.section_uid})
SET section.type = 'documentation_section',
    section.scope_id = row.scope_id,
    section.document_id = row.document_id,
    section.section_id = row.section_id,
    section.heading_text = row.heading_text,
    section.section_anchor = row.section_anchor,
    section.excerpt_hash = row.excerpt_hash,
    section.evidence_source = row.evidence_source
MERGE (section)-[rel:DOCUMENTS]->(target)
SET rel.confidence = 0.95,
    rel.reason = 'Exact documentation entity mention resolved to a code entity',
    rel.evidence_source = row.evidence_source,
    rel.mention_kind = row.mention_kind`

const BatchCanonicalDocumentationWorkloadEdgeCypher = `UNWIND $rows AS row
MATCH (target:Workload {id: row.target_entity_id})
MERGE (section:DocumentationSection {uid: row.section_uid})
SET section.type = 'documentation_section',
    section.scope_id = row.scope_id,
    section.document_id = row.document_id,
    section.section_id = row.section_id,
    section.heading_text = row.heading_text,
    section.section_anchor = row.section_anchor,
    section.excerpt_hash = row.excerpt_hash,
    section.evidence_source = row.evidence_source
MERGE (section)-[rel:DOCUMENTS]->(target)
SET rel.confidence = 0.95,
    rel.reason = 'Exact documentation entity mention resolved to a workload',
    rel.evidence_source = row.evidence_source,
    rel.mention_kind = row.mention_kind`

// RetractDocumentationEdgesCypher removes a scope's prior-generation DOCUMENTS
// and DOCUMENTS_REPO edges by section scope id and evidence source; the three
// retracts cover every relationship type the documentation writer creates, so
// a removed link never survives (#12263). Identity-only section nodes are
// re-MERGEd on the next generation under their stable uid, so they do not
// accumulate duplicates; orphan-section cleanup is intentionally out of scope.
const RetractDocumentationEdgesCypher = `MATCH (section:DocumentationSection)-[rel:DOCUMENTS|DOCUMENTS_REPO]->()
WHERE section.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// RetractDocumentationEdgesByDocumentCypher deletes DOCUMENTS and
// DOCUMENTS_REPO edges for specific document IDs in the given scopes owned by
// the specified evidence source.
const RetractDocumentationEdgesByDocumentCypher = `MATCH (section:DocumentationSection)-[rel:DOCUMENTS|DOCUMENTS_REPO]->()
WHERE section.scope_id IN $scope_ids
  AND section.document_id IN $document_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// RetractDocumentationEdgesBySectionCypher deletes DOCUMENTS and
// DOCUMENTS_REPO edges for specific section UIDs in the given scopes owned by
// the specified evidence source.
const RetractDocumentationEdgesBySectionCypher = `MATCH (section:DocumentationSection)-[rel:DOCUMENTS|DOCUMENTS_REPO]->()
WHERE section.scope_id IN $scope_ids
  AND section.uid IN $section_uids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// BatchCanonicalDocumentationCloudResourceEdgeCypher links a section to the
// CloudResource an exact cloud_resource mention names, MATCHed through the
// cloud_resource uid constraint and never created (#12263).
const BatchCanonicalDocumentationCloudResourceEdgeCypher = `UNWIND $rows AS row
MATCH (target:CloudResource {uid: row.target_entity_id})
MERGE (section:DocumentationSection {uid: row.section_uid})
SET section.type = 'documentation_section',
    section.scope_id = row.scope_id,
    section.document_id = row.document_id,
    section.section_id = row.section_id,
    section.heading_text = row.heading_text,
    section.section_anchor = row.section_anchor,
    section.excerpt_hash = row.excerpt_hash,
    section.evidence_source = row.evidence_source
MERGE (section)-[rel:DOCUMENTS]->(target)
SET rel.confidence = 0.95,
    rel.reason = 'Exact documentation entity mention resolved to a cloud resource',
    rel.evidence_source = row.evidence_source,
    rel.mention_kind = row.mention_kind`

// BatchCanonicalDocumentationRepositoryEdgeCypher links a section to the
// Repository an exact repository mention names by canonical repository id
// (repository_id constraint); the Repository is never created (#12263).
const BatchCanonicalDocumentationRepositoryEdgeCypher = `UNWIND $rows AS row
MATCH (target:Repository {id: row.target_entity_id})
MERGE (section:DocumentationSection {uid: row.section_uid})
SET section.type = 'documentation_section',
    section.scope_id = row.scope_id,
    section.document_id = row.document_id,
    section.section_id = row.section_id,
    section.heading_text = row.heading_text,
    section.section_anchor = row.section_anchor,
    section.excerpt_hash = row.excerpt_hash,
    section.evidence_source = row.evidence_source
MERGE (section)-[rel:DOCUMENTS_REPO]->(target)
SET rel.confidence = 0.95,
    rel.reason = 'Exact documentation entity mention resolved to a repository',
    rel.match_basis = 'repository_id',
    rel.evidence_source = row.evidence_source,
    rel.mention_kind = row.mention_kind`

// BatchCanonicalDocumentationRepositoryURLEdgeCypher links a section to the
// Repository a documentation link points at. target_entity_id is the
// normalized https remote URL; the Repository is seeked through the
// repository_normalized_remote_url index, because the raw remote_url keeps
// the collector's .git or SCP form, and it must be the only one with that
// URL, so a fork or mirror sharing the URL writes nothing (#12263).
//
// An exact repository_id mention from the same section MERGEs the same
// relationship. That basis is stronger, so this template never overwrites
// it: whichever row runs last, the edge keeps the repository_id basis,
// confidence, and reason. match_basis is SET last because each SET item
// reads the values the items before it wrote.
const BatchCanonicalDocumentationRepositoryURLEdgeCypher = `UNWIND $rows AS row
MATCH (candidate:Repository {normalized_remote_url: row.target_entity_id})
WITH row, collect(candidate) AS candidates
WHERE size(candidates) = 1
WITH row, candidates[0] AS target
MERGE (section:DocumentationSection {uid: row.section_uid})
SET section.type = 'documentation_section',
    section.scope_id = row.scope_id,
    section.document_id = row.document_id,
    section.section_id = row.section_id,
    section.heading_text = row.heading_text,
    section.section_anchor = row.section_anchor,
    section.excerpt_hash = row.excerpt_hash,
    section.evidence_source = row.evidence_source
MERGE (section)-[rel:DOCUMENTS_REPO]->(target)
SET rel.confidence = CASE WHEN rel.match_basis = 'repository_id' THEN rel.confidence ELSE 0.9 END,
    rel.reason = CASE WHEN rel.match_basis = 'repository_id' THEN rel.reason
      ELSE 'Documentation link resolved to a unique repository remote URL' END,
    rel.evidence_source = row.evidence_source,
    rel.link_id = row.link_id,
    rel.match_basis = CASE WHEN rel.match_basis = 'repository_id' THEN rel.match_basis ELSE 'remote_url' END`
