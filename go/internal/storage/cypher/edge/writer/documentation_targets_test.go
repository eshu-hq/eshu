// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

func documentationTargetPayload(kind, target string) map[string]any {
	return map[string]any{
		"section_uid":      "docsection:doc-1|sec-1",
		"target_entity_id": target,
		"scope_id":         "scope-1",
		"document_id":      "doc-1",
		"section_id":       "sec-1",
		"target_kind":      kind,
	}
}

// A cloud_resource mention used to fall through to the code-entity template,
// whose label set has no CloudResource, so the MATCH missed and the edge was
// silently dropped (#12263).
func TestBuildDocumentationRowMapRoutesCloudResourceTarget(t *testing.T) {
	cypher, rowMap, ok := buildDocumentationRowMap(documentationTargetPayload("cloud_resource", "cloud:uid-1"), "reducer/documentation")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if cypher != node.BatchCanonicalDocumentationCloudResourceEdgeCypher {
		t.Fatalf("cloud_resource routed to %q, want the CloudResource template", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:CloudResource {uid: row.target_entity_id})") ||
		!strings.Contains(cypher, "MERGE (section)-[rel:DOCUMENTS]->(target)") {
		t.Fatalf("CloudResource template shape wrong: %q", cypher)
	}
	if strings.Contains(cypher, "MERGE (target") {
		t.Fatalf("CloudResource template must never create its target: %q", cypher)
	}
	if rowMap["target_entity_id"] != "cloud:uid-1" {
		t.Fatalf("row target = %v", rowMap["target_entity_id"])
	}
}

func TestBuildDocumentationRowMapRoutesRepositoryMentionToDocumentsRepo(t *testing.T) {
	cypher, _, ok := buildDocumentationRowMap(documentationTargetPayload("repository", "repository:r_1"), "reducer/documentation")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if cypher != node.BatchCanonicalDocumentationRepositoryEdgeCypher {
		t.Fatalf("repository mention routed to %q", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:Repository {id: row.target_entity_id})") ||
		!strings.Contains(cypher, "MERGE (section)-[rel:DOCUMENTS_REPO]->(target)") {
		t.Fatalf("repository template shape wrong: %q", cypher)
	}
}

func TestBuildDocumentationRowMapRoutesRepositoryLinkByUniqueRemoteURL(t *testing.T) {
	cypher, rowMap, ok := buildDocumentationRowMap(
		documentationTargetPayload("repository_remote_url", "https://github.com/acme/api"), "reducer/documentation")
	if !ok {
		t.Fatal("ok = false, want true")
	}
	if cypher != node.BatchCanonicalDocumentationRepositoryURLEdgeCypher {
		t.Fatalf("repository link routed to %q", cypher)
	}
	for _, want := range []string{
		"MATCH (candidate:Repository {normalized_remote_url: row.target_entity_id})",
		"WHERE size(candidates) = 1",
		"MERGE (section)-[rel:DOCUMENTS_REPO]->(target)",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("repository link template missing %q: %q", want, cypher)
		}
	}
	if rowMap["target_entity_id"] != "https://github.com/acme/api" {
		t.Fatalf("row target = %v", rowMap["target_entity_id"])
	}
}

// The URL route must never downgrade an exact repository_id mention from the
// same section, which MERGEs the same DOCUMENTS_REPO relationship.
func TestRepositoryURLTemplateKeepsTheRepositoryIDBasis(t *testing.T) {
	cypher := node.BatchCanonicalDocumentationRepositoryURLEdgeCypher
	for _, want := range []string{
		"rel.confidence = CASE WHEN rel.match_basis = 'repository_id' THEN rel.confidence ELSE 0.9 END",
		"rel.match_basis = CASE WHEN rel.match_basis = 'repository_id' THEN rel.match_basis ELSE 'remote_url' END",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("repository URL template missing %q: %q", want, cypher)
		}
	}
	if strings.Index(cypher, "rel.match_basis = CASE") < strings.Index(cypher, "rel.reason = CASE") {
		t.Fatal("match_basis must be SET after confidence and reason, which read its old value")
	}
}

// Every DOCUMENTS-family retract must cover each relationship type the
// documentation writer can create, or a removed link edge survives forever.
func TestDocumentationRetractsCoverEveryWrittenRelationshipType(t *testing.T) {
	templates := map[string]string{
		"scope":    node.RetractDocumentationEdgesCypher,
		"document": node.RetractDocumentationEdgesByDocumentCypher,
		"section":  node.RetractDocumentationEdgesBySectionCypher,
	}
	for name, cypher := range templates {
		if !strings.Contains(cypher, "MATCH (section:DocumentationSection)-[rel:DOCUMENTS|DOCUMENTS_REPO]->()") {
			t.Errorf("%s retract does not cover every documentation relationship type: %q", name, cypher)
		}
	}
}
