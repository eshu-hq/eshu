// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package observability

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
)

// TestLiveDocumentBridgeConvergesFromEitherSide is the live half of #12263
// ruling F2a. It drives the production observability topology writer and
// the production documentation document writer against one backend:
//
//   - document first, rule second, and rule first, document second each
//     land exactly one DOCUMENTED_IN edge with identical properties;
//   - re-pointing the rule's runbook_url drops the edge to the old document
//     without that document re-projecting, and binds the new one;
//   - two documents holding the rule's URL leave no edge from either side;
//   - the observability writer's own evidence never touches the edge.
//
// It skips unless ESHU_CYPHER_BOLT_DSN names a reachable backend.
func TestLiveDocumentBridgeConvergesFromEitherSide(t *testing.T) {
	runner := testkit.OpenBoltRunner(t)
	t.Cleanup(func() { runner.Close(context.Background()) })
	ctx := context.Background()

	const (
		scopeID  = "scope-12263-f2a-live"
		docScope = "docs-12263-f2a-live"
		evidence = "reducer/observability-topology"
		ruleUID  = "12263-f2a-live-rule"
		urlA     = "https://docs.example.test/12263-f2a/runbook-a"
		urlB     = "https://docs.example.test/12263-f2a/runbook-b"
	)
	docUID := func(name string) string { return "docdocument:12263-f2a-" + name }
	cleanup := func() {
		_ = testkit.BoltWriteStatement(context.Background(), runner,
			`MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`,
			map[string]any{"uids": []any{ruleUID, docUID("a"), docUID("b"), docUID("twin")}})
	}
	cleanup()
	t.Cleanup(cleanup)

	topology := NewObservabilityCoverageEdgeWriter(&testkit.BoltProbeExecutor{Runner: runner}, 0)
	documents := documentwriter.NewDocumentGraphWriter(&testkit.BoltProbeExecutor{Runner: runner}, 0)
	observed := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	token := int64(0)
	writeDocs := func(t *testing.T, names map[string]string) {
		t.Helper()
		token++
		write := docgraph.Write{ScopeID: docScope, GenerationID: "gen-docs"}
		for name, url := range names {
			write.Documents = append(write.Documents, docgraph.Document{
				UID: docUID(name), DocumentID: "12263-f2a-" + name, SourceURL: url,
				Fence:      docgraph.Fence{Token: token, ObservedAt: observed},
				Properties: map[string]any{"document_id": "12263-f2a-" + name, "title": "f2a " + name},
			})
		}
		if _, err := documents.WriteDocumentGraph(ctx, write); err != nil {
			t.Fatalf("document write: %v", err)
		}
	}
	writeRule := func(t *testing.T, runbook string) {
		t.Helper()
		nodes := []map[string]any{{
			"label": AlertRuleLabel, "uid": ruleUID, "name": "CheckoutF2A",
			"provider": "grafana", "source_instance_id": "graf-live", "provider_uid": "rule-f2a",
			"runbook_url": runbook,
		}}
		if err := topology.WriteObservabilityTopology(ctx, nodes, nil, scopeID, "gen-1", evidence, false); err != nil {
			t.Fatalf("topology write: %v", err)
		}
	}
	edgeTo := func(t *testing.T, name string) int64 {
		t.Helper()
		n, err := testkit.BoltCount(ctx, runner,
			`MATCH (:AlertRule {uid: $rule})-[e:DOCUMENTED_IN]->(:DocumentationDocument {uid: $doc})
WHERE e.evidence_source = $source AND e.scope_id = $scope AND e.generation_id = 'gen-docs' AND e.match_basis = 'exact_runbook_url'
RETURN count(e) AS count`,
			map[string]any{"rule": ruleUID, "doc": docUID(name), "source": docgraph.EvidenceSourceAlertRule, "scope": docScope})
		if err != nil {
			t.Fatalf("count bridge: %v", err)
		}
		return n
	}
	bridges := func(t *testing.T) int64 {
		t.Helper()
		n, err := testkit.BoltCount(ctx, runner,
			`MATCH (:AlertRule {uid: $rule})-[e:DOCUMENTED_IN]->(:DocumentationDocument) RETURN count(e) AS count`,
			map[string]any{"rule": ruleUID})
		if err != nil {
			t.Fatalf("count bridges: %v", err)
		}
		return n
	}

	// Document first, rule second.
	writeDocs(t, map[string]string{"a": urlA, "b": urlB})
	writeRule(t, urlA)
	if edgeTo(t, "a") != 1 || bridges(t) != 1 {
		t.Fatalf("document-first: edge to a = %d, bridges = %d, want 1 and 1", edgeTo(t, "a"), bridges(t))
	}

	// Rule re-points to b: the old edge drops without document a
	// re-projecting, and b binds.
	writeRule(t, urlB)
	if edgeTo(t, "a") != 0 || edgeTo(t, "b") != 1 || bridges(t) != 1 {
		t.Fatalf("re-point: edge to a = %d, to b = %d, bridges = %d", edgeTo(t, "a"), edgeTo(t, "b"), bridges(t))
	}

	// A cleared runbook_url drops the edge from the rule side.
	writeRule(t, "")
	if bridges(t) != 0 {
		t.Fatalf("cleared runbook_url left %d bridges", bridges(t))
	}

	// Rule first, document second: reset the documents, write the rule,
	// then re-project the document.
	cleanup()
	writeRule(t, urlA)
	if bridges(t) != 0 {
		t.Fatalf("rule without a document wrote %d bridges", bridges(t))
	}
	writeDocs(t, map[string]string{"a": urlA})
	if edgeTo(t, "a") != 1 || bridges(t) != 1 {
		t.Fatalf("rule-first: edge to a = %d, bridges = %d, want 1 and 1", edgeTo(t, "a"), bridges(t))
	}

	// Twins: a second document with the same URL clears the edge from the
	// document side, and the rule side writes nothing back.
	writeDocs(t, map[string]string{"a": urlA, "twin": urlA})
	if bridges(t) != 0 {
		t.Fatalf("twin documents left %d bridges after the document write", bridges(t))
	}
	writeRule(t, urlA)
	if bridges(t) != 0 {
		t.Fatalf("twin documents left %d bridges after the rule write", bridges(t))
	}
}
