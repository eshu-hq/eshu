// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"fmt"
	"strings"
)

// DefaultScopeRetirementBatchSize bounds each edge-delete, node-delete, or
// shared-node demote transaction during standalone collector scope retraction.
const DefaultScopeRetirementBatchSize = 500

// scopeRetirementRetractLabels is the closed, deterministic list of
// scope_id-indexed node labels retracted or demoted when retiring a standalone
// non-repository collector scope (#12770). Every label here has a backing
// scope_id index (or leading composite constraint) in go/internal/graph.
//
// Allowlisted standalone collector anchor coverage:
//   - package_registry: Package, PackageVersion, PackageDependency,
//     PackageArtifact, RegistryEvent
//   - oci_registry: ContainerImage, ContainerImageIndex,
//     ContainerImageDescriptor, ContainerImageTagObservation,
//     OciRegistryRepository, OciImageReferrer
//   - sbom_attestation: SBOMDocument, Attestation (HAS_SBOM/HAS_ATTESTATION
//     anchored on SBOMDocument/Attestation; CONTAINS_COMPONENT between
//     ContainerImage/ContainerImageIndex and Package/PackageVersion anchored
//     via SBOMDocument.subject_digest -> ContainerImage/ContainerImageIndex.digest)
//   - security_alert: SecurityAlert (FLAGS_REPOSITORY -> Repository and
//     REFERENCES_ADVISORY -> AdvisoryGroup both anchored on SecurityAlert)
//   - vulnerability_intelligence: SourceLocalRecord (Postgres-backed advisory
//     catalog; no other scope_id-stamped graph nodes)
//   - vault_live: SecretsIAMServiceAccount, SecretsIAMVaultAuthRole,
//     SecretsIAMVaultPolicy, SecretsIAMSecretMetadataPath (every SECRETS_IAM_*
//     edge has at least one SecretsIAM* endpoint)
//   - jira: WorkItem (LINKED_TO_REPO, CHILD_OF, BLOCKS, RELATES_TO all
//     anchored on WorkItem)
var scopeRetirementRetractLabels = []string{
	"Attestation",
	"CloudSecurityFinding",
	"ContainerImage",
	"ContainerImageDescriptor",
	"ContainerImageIndex",
	"ContainerImageTagObservation",
	"DNSRecord",
	"DocumentationDocument",
	"IAMWildcardScope",
	"OciImageReferrer",
	"OciRegistryRepository",
	"Package",
	"PackageArtifact",
	"PackageDependency",
	"PackageVersion",
	"RegistryEvent",
	"ResourceVulnerabilityPosture",
	"SBOMDocument",
	"SecretsIAMSecretMetadataPath",
	"SecretsIAMServiceAccount",
	"SecretsIAMVaultAuthRole",
	"SecretsIAMVaultPolicy",
	"SecurityAlert",
	"SourceLocalRecord",
	"ToxicCombinationFinding",
	"TrustedAdvisorCheck",
	"WorkItem",
}

// scopeRetirementSBOMImageLabels lists the digest-indexed image labels that
// carry SBOM-owned CONTAINS_COMPONENT edges whose endpoints belong to
// oci_registry and package_registry scopes rather than the sbom_attestation scope.
var scopeRetirementSBOMImageLabels = []string{
	"ContainerImage",
	"ContainerImageIndex",
}

// ScopeRetirementRetractLabels returns a copy of the closed label list used by
// standalone collector scope graph retraction and preview.
func ScopeRetirementRetractLabels() []string {
	out := make([]string, len(scopeRetirementRetractLabels))
	copy(out, scopeRetirementRetractLabels)
	return out
}

// ScopeRetirementQueryRunner runs a single Cypher statement and returns its
// rows. Read-only callers pass querycontract.GraphQuery for dry-run preview;
// the reducer runner passes a write-session adapter for RetractStandaloneScope.
type ScopeRetirementQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// ScopeRetirementGraphCounts holds read-only preview counts for one scope_id.
type ScopeRetirementGraphCounts struct {
	Nodes         int64
	Relationships int64
}

// ScopeRetirementGraphResult summarizes one completed standalone scope graph
// retraction pass.
type ScopeRetirementGraphResult struct {
	RelationshipsDeleted int64
	NodesDeleted         int64
	NodesDemoted         int64
	StepCursor           string
}

// ScopeRetirementDeleteLabelEdgesCypher returns the per-label index-anchored
// bounded delete statement for relationships stamped with scope_id that are
// incident on a node carrying label and scope_id. Seeking on the label's
// scope_id index avoids any AllRelationshipsScan.
func ScopeRetirementDeleteLabelEdgesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {scope_id: $scope_id})-[r]-()
WHERE r.scope_id = $scope_id
WITH DISTINCT r LIMIT $batch_size
DELETE r
RETURN count(r) AS deleted`, label)
}

// ScopeRetirementCountLabelEdgesCypher returns the per-label index-anchored
// read-only count statement for incident relationships stamped with scope_id.
// Counting outgoing edges unconditionally and incoming edges only when the
// opposite endpoint does not belong to scope_id avoids double-counting edges
// whose endpoints both carry scope_id (across the same or different labels).
func ScopeRetirementCountLabelEdgesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {scope_id: $scope_id})-[r]-(other)
WHERE r.scope_id = $scope_id
  AND (startNode(r) = n OR coalesce(other.scope_id, '') <> $scope_id)
RETURN count(DISTINCT r) AS total`, label)
}

// ScopeRetirementDeleteSBOMComponentEdgesCypher returns the index-anchored
// bounded delete statement for SBOM-owned CONTAINS_COMPONENT edges whose
// endpoints are digest-indexed image nodes and package nodes belonging to
// other collector scopes.
func ScopeRetirementDeleteSBOMComponentEdgesCypher(imageLabel string) string {
	return fmt.Sprintf(`MATCH (s:SBOMDocument {scope_id: $scope_id})
WHERE s.subject_digest IS NOT NULL
MATCH (img:%s {digest: s.subject_digest})-[r:CONTAINS_COMPONENT {document_id: s.id}]->()
WHERE r.scope_id = $scope_id
WITH DISTINCT r LIMIT $batch_size
DELETE r
RETURN count(r) AS deleted`, imageLabel)
}

// ScopeRetirementCountSBOMComponentEdgesCypher returns the index-anchored
// read-only count statement for SBOM-owned CONTAINS_COMPONENT edges whose
// endpoints do not carry scope_id (excluding edges already counted by
// ScopeRetirementCountLabelEdgesCypher).
func ScopeRetirementCountSBOMComponentEdgesCypher(imageLabel string) string {
	return fmt.Sprintf(`MATCH (s:SBOMDocument {scope_id: $scope_id})
WHERE s.subject_digest IS NOT NULL
MATCH (img:%s {digest: s.subject_digest})-[r:CONTAINS_COMPONENT {document_id: s.id}]->(t)
WHERE r.scope_id = $scope_id
  AND coalesce(img.scope_id, '') <> $scope_id
  AND coalesce(t.scope_id, '') <> $scope_id
RETURN count(DISTINCT r) AS total`, imageLabel)
}

// ScopeRetirementDeleteOrphanNodesCypher returns the per-label bounded delete
// statement for nodes carrying scope_id that have zero remaining incident
// relationships. It intentionally never uses DETACH DELETE so shared nodes
// referenced by another active scope survive intact.
func ScopeRetirementDeleteOrphanNodesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {scope_id: $scope_id})
WHERE NOT (n)--()
WITH n LIMIT $batch_size
DELETE n
RETURN count(n) AS deleted`, label)
}

// ScopeRetirementDemoteSharedNodesCypher returns the per-label bounded demote
// statement for nodes carrying scope_id that still have incident relationships
// from another active scope. Removing scope_id and generation_id preserves the
// shared node and all surviving edges while removing it from the retired scope.
func ScopeRetirementDemoteSharedNodesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {scope_id: $scope_id})
WHERE (n)--()
WITH n LIMIT $batch_size
REMOVE n.scope_id, n.generation_id
RETURN count(n) AS demoted`, label)
}

// ScopeRetirementCountLabelNodesCypher returns the per-label read-only count
// statement anchored on the label's scope_id index for dry-run preview.
func ScopeRetirementCountLabelNodesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {scope_id: $scope_id})
RETURN count(n) AS total`, label)
}

// PreviewStandaloneScopeGraph counts edges and nodes stamped with scope_id
// using a strictly read-only query runner (such as querycontract.GraphQuery)
// via per-label index-anchored seeks.
func PreviewStandaloneScopeGraph(
	ctx context.Context,
	reader ScopeRetirementQueryRunner,
	scopeID string,
) (ScopeRetirementGraphCounts, error) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return ScopeRetirementGraphCounts{}, fmt.Errorf("scope retirement graph preview: empty scope_id")
	}
	if reader == nil {
		return ScopeRetirementGraphCounts{}, nil
	}
	params := map[string]any{"scope_id": scopeID}
	var nodes, rels int64
	for _, label := range ScopeRetirementRetractLabels() {
		edgeCount, err := querySingleInt64(ctx, reader, ScopeRetirementCountLabelEdgesCypher(label), params, "total")
		if err != nil {
			return ScopeRetirementGraphCounts{}, fmt.Errorf("scope retirement graph preview edges %s: %w", label, err)
		}
		rels += edgeCount
		nodeCount, err := querySingleInt64(ctx, reader, ScopeRetirementCountLabelNodesCypher(label), params, "total")
		if err != nil {
			return ScopeRetirementGraphCounts{}, fmt.Errorf("scope retirement graph preview %s: %w", label, err)
		}
		nodes += nodeCount
	}
	for _, imgLabel := range scopeRetirementSBOMImageLabels {
		compCount, err := querySingleInt64(ctx, reader, ScopeRetirementCountSBOMComponentEdgesCypher(imgLabel), params, "total")
		if err != nil {
			return ScopeRetirementGraphCounts{}, fmt.Errorf("scope retirement graph preview sbom component edges %s: %w", imgLabel, err)
		}
		rels += compCount
	}
	return ScopeRetirementGraphCounts{Nodes: nodes, Relationships: rels}, nil
}

// RetractStandaloneScope retracts one standalone collector scope from Neo4j in
// two safe, bounded, index-anchored, idempotent phases:
//  1. Delete all relationships with r.scope_id = $scope_id in bounded batches
//     anchored on each label's scope_id index (plus SBOM-anchored
//     CONTAINS_COMPONENT edges over digest-indexed ContainerImage/ContainerImageIndex).
//  2. Over the closed scope_id-indexed label list, delete only zero-degree
//     nodes (NOT (n)--()) and demote still-referenced shared nodes by removing
//     scope_id and generation_id. Never issues DETACH DELETE.
func RetractStandaloneScope(
	ctx context.Context,
	writer ScopeRetirementQueryRunner,
	scopeID string,
	batchSize int,
) (ScopeRetirementGraphResult, error) {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return ScopeRetirementGraphResult{}, fmt.Errorf("scope retirement graph retract: empty scope_id")
	}
	if writer == nil {
		return ScopeRetirementGraphResult{}, fmt.Errorf("scope retirement graph retract: writer is required")
	}
	if batchSize <= 0 {
		batchSize = DefaultScopeRetirementBatchSize
	}
	params := map[string]any{
		"scope_id":   scopeID,
		"batch_size": batchSize,
	}
	var res ScopeRetirementGraphResult

	// Step 1a: per-label index-anchored incident edge deletion.
	for _, label := range ScopeRetirementRetractLabels() {
		edgeQuery := ScopeRetirementDeleteLabelEdgesCypher(label)
		for {
			deleted, err := querySingleInt64(ctx, writer, edgeQuery, params, "deleted")
			if err != nil {
				return res, fmt.Errorf("scope retirement retract edges %s: %w", label, err)
			}
			res.RelationshipsDeleted += deleted
			if deleted < int64(batchSize) {
				break
			}
		}
		res.StepCursor = "edges:" + label
	}
	// Step 1b: SBOMDocument-anchored CONTAINS_COMPONENT edge deletion.
	for _, imgLabel := range scopeRetirementSBOMImageLabels {
		compQuery := ScopeRetirementDeleteSBOMComponentEdgesCypher(imgLabel)
		for {
			deleted, err := querySingleInt64(ctx, writer, compQuery, params, "deleted")
			if err != nil {
				return res, fmt.Errorf("scope retirement retract sbom component edges %s: %w", imgLabel, err)
			}
			res.RelationshipsDeleted += deleted
			if deleted < int64(batchSize) {
				break
			}
		}
	}
	res.StepCursor = "edges_deleted"

	// Step 2: per-label orphan delete, then shared-node demote.
	for _, label := range ScopeRetirementRetractLabels() {
		delQuery := ScopeRetirementDeleteOrphanNodesCypher(label)
		for {
			deleted, err := querySingleInt64(ctx, writer, delQuery, params, "deleted")
			if err != nil {
				return res, fmt.Errorf("scope retirement retract orphan %s: %w", label, err)
			}
			res.NodesDeleted += deleted
			if deleted < int64(batchSize) {
				break
			}
		}
		demoteQuery := ScopeRetirementDemoteSharedNodesCypher(label)
		for {
			demoted, err := querySingleInt64(ctx, writer, demoteQuery, params, "demoted")
			if err != nil {
				return res, fmt.Errorf("scope retirement demote shared %s: %w", label, err)
			}
			res.NodesDemoted += demoted
			if demoted < int64(batchSize) {
				break
			}
		}
		res.StepCursor = "label:" + label
	}
	res.StepCursor = "complete"
	return res, nil
}

func querySingleInt64(
	ctx context.Context,
	runner ScopeRetirementQueryRunner,
	query string,
	params map[string]any,
	key string,
) (int64, error) {
	rows, err := runner.Run(ctx, query, params)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	raw, ok := rows[0][key]
	if !ok || raw == nil {
		return 0, nil
	}
	switch v := raw.(type) {
	case int64:
		return v, nil
	case int:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case float64:
		return int64(v), nil
	default:
		return 0, fmt.Errorf("unexpected count type %T for %q", raw, key)
	}
}
