// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// buildDocumentationRowMap routes a documentation DOCUMENTS edge row (issue
// #2231) to the template for its resolved target. An exact entity mention
// resolves to a code entity (matched by uid), a workload (matched by id), a
// CloudResource (matched by uid), or a Repository (matched by id); a mention
// whose candidate is a service is dropped because no Service graph node exists
// yet — provenance is never allowed to fabricate a node. A documentation link
// row resolves to a Repository by unique normalized remote URL (#12263).
func buildDocumentationRowMap(
	payload map[string]any,
	evidenceSource string,
) (string, map[string]any, bool) {
	sectionUID := sourcecypher.PayloadString(payload, "section_uid")
	targetEntityID := sourcecypher.PayloadString(payload, "target_entity_id")
	if sectionUID == "" || targetEntityID == "" {
		return "", nil, false
	}

	rowMap := map[string]any{
		"section_uid":      sectionUID,
		"target_entity_id": targetEntityID,
		"scope_id":         sourcecypher.PayloadString(payload, "scope_id"),
		"document_id":      sourcecypher.PayloadString(payload, "document_id"),
		"section_id":       sourcecypher.PayloadString(payload, "section_id"),
		"heading_text":     sourcecypher.PayloadString(payload, "heading_text"),
		"section_anchor":   sourcecypher.PayloadString(payload, "section_anchor"),
		"excerpt_hash":     sourcecypher.PayloadString(payload, "excerpt_hash"),
		"mention_kind":     sourcecypher.PayloadString(payload, "mention_kind"),
		"link_id":          sourcecypher.PayloadString(payload, "link_id"),
		"evidence_source":  evidenceSource,
	}

	switch sourcecypher.PayloadString(payload, "target_kind") {
	case "workload":
		return node.BatchCanonicalDocumentationWorkloadEdgeCypher, rowMap, true
	case "service":
		// No Service graph node exists; never fabricate one.
		return "", nil, false
	case "cloud_resource":
		return node.BatchCanonicalDocumentationCloudResourceEdgeCypher, rowMap, true
	case "repository":
		return node.BatchCanonicalDocumentationRepositoryEdgeCypher, rowMap, true
	case docgraph.TargetKindRepositoryRemoteURL:
		return node.BatchCanonicalDocumentationRepositoryURLEdgeCypher, rowMap, true
	default:
		return node.BatchCanonicalDocumentationEntityEdgeCypher, rowMap, true
	}
}

// BuildRetractDocumentationEdges builds a scope-scoped DOCUMENTS edge retraction
// statement. The id list carries documentation scope ids (not repository ids):
// documentation is scope-scoped, so the retract anchors on section.scope_id.
func BuildRetractDocumentationEdges(scopeIDs []string, evidenceSource string) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    node.RetractDocumentationEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":       scopeIDs,
			"evidence_source": evidenceSource,
		},
	}
}

// BuildRetractDocumentationEdgesByDocumentID builds a DOCUMENTS edge retraction
// statement for documentation sections owned by the given scope and document ids.
func BuildRetractDocumentationEdgesByDocumentID(
	scopeIDs []string,
	documentIDs []string,
	evidenceSource string,
) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    node.RetractDocumentationEdgesByDocumentCypher,
		Parameters: map[string]any{
			"scope_ids":       scopeIDs,
			"document_ids":    documentIDs,
			"evidence_source": evidenceSource,
		},
	}
}

// BuildRetractDocumentationEdgesBySectionUID builds a DOCUMENTS edge retraction
// statement for the given documentation section identities within a scope.
func BuildRetractDocumentationEdgesBySectionUID(
	scopeIDs []string,
	sectionUIDs []string,
	evidenceSource string,
) sourcecypher.Statement {
	return sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    node.RetractDocumentationEdgesBySectionCypher,
		Parameters: map[string]any{
			"scope_ids":       scopeIDs,
			"section_uids":    sectionUIDs,
			"evidence_source": evidenceSource,
		},
	}
}
