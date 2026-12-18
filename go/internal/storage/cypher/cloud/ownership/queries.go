// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

// UpsertDerivedOwnedByCloudResourceCypher upserts derived ownership edges from
// existing :CloudResource nodes to existing :Repository nodes without
// fabricating either endpoint.
const UpsertDerivedOwnedByCloudResourceCypher = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (repo:Repository {id: row.repository_id})
MERGE (source)-[rel:DERIVED_OWNED_BY {
  scope_id: row.scope_id,
  evidence_source: row.evidence_source
}]->(repo)
SET rel.generation_id = row.generation_id,
    rel.source_confidence = row.source_confidence,
    rel.provenance_tier = row.provenance_tier,
    rel.match_basis = row.match_basis,
    rel.match_key = row.match_key,
    rel.confidence = row.confidence,
    rel.evidence_kinds = row.evidence_kinds,
    rel.resource_type = row.resource_type,
    rel.evidence_refs = row.evidence_refs`

// UpsertDerivedOwnedByOCIRepositoryCypher mirrors derived ownership edges from
// existing :OciRegistryRepository nodes to existing :Repository nodes without
// fabricating either endpoint.
const UpsertDerivedOwnedByOCIRepositoryCypher = `UNWIND $rows AS row
MATCH (source:OciRegistryRepository {uid: row.source_uid})
MATCH (repo:Repository {id: row.repository_id})
MERGE (source)-[rel:DERIVED_OWNED_BY {
  scope_id: row.scope_id,
  evidence_source: row.evidence_source
}]->(repo)
SET rel.generation_id = row.generation_id,
    rel.source_confidence = row.source_confidence,
    rel.provenance_tier = row.provenance_tier,
    rel.match_basis = row.match_basis,
    rel.match_key = row.match_key,
    rel.confidence = row.confidence,
    rel.evidence_kinds = row.evidence_kinds,
    rel.resource_type = row.resource_type,
    rel.evidence_refs = row.evidence_refs`

// RetractDerivedOwnedByCloudResourceCypher deletes DERIVED_OWNED_BY edges from
// :CloudResource nodes owned by the requested scope(s) and evidence_source.
const RetractDerivedOwnedByCloudResourceCypher = `MATCH (:CloudResource)-[rel:DERIVED_OWNED_BY]->(:Repository)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// RetractDerivedOwnedByOCIRepositoryCypher deletes mirrored DERIVED_OWNED_BY
// edges from :OciRegistryRepository nodes owned by the requested scope(s) and
// evidence_source.
const RetractDerivedOwnedByOCIRepositoryCypher = `MATCH (:OciRegistryRepository)-[rel:DERIVED_OWNED_BY]->(:Repository)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

const checkExistingCloudResourceUIDsCypher = `UNWIND $uids AS candidate_uid
MATCH (n:CloudResource {uid: candidate_uid})
RETURN n.uid AS existing_id`

const checkExistingOCIRepoUIDsCypher = `UNWIND $uids AS candidate_uid
MATCH (n:OciRegistryRepository {uid: candidate_uid})
RETURN n.uid AS existing_id`

const checkExistingRepositoryIDsCypher = `UNWIND $ids AS candidate_id
MATCH (r:Repository {id: candidate_id})
RETURN r.id AS existing_id`

const countRetractCloudResourceEdgesCypher = `MATCH (:CloudResource)-[rel:DERIVED_OWNED_BY]->(:Repository)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
RETURN count(rel) AS edge_count`

const countRetractOCIRepositoryEdgesCypher = `MATCH (:OciRegistryRepository)-[rel:DERIVED_OWNED_BY]->(:Repository)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
RETURN count(rel) AS edge_count`
