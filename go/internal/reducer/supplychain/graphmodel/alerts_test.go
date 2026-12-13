// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func dependencyAlertFact(alertID string, token int64, cves ...any) facts.Envelope {
	return ownFact(facts.SecurityAlertRepositoryAlertFactKind, "dep-"+alertID, token, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_id": alertID,
		"cve_ids": cves, "ghsa_id": "GHSA-aaaa-bbbb-cccc", "severity": "high",
		"summary": "free text", "description": "free text",
	})
}

func TestBuildSecurityAlertGraphDependencyAdvisoryEdges(t *testing.T) {
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1, "cve-2026-0002", "CVE-2026-0001", "CVE-2026-0001", "not-a-cve")},
	})
	if len(write.Nodes) != 1 {
		t.Fatalf("nodes = %#v", write.Nodes)
	}
	node := write.Nodes[0]
	if node.ID != SecurityAlertNodeID(AlertKindDependency, "github", "repository:r1", "7") {
		t.Fatalf("id = %s", node.ID)
	}
	want := []Edge{
		{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"},
		{Type: RelReferencesAdvisory, TargetLabel: AnchorAdvisoryGroup, TargetKey: "CVE-2026-0001"},
		{Type: RelReferencesAdvisory, TargetLabel: AnchorAdvisoryGroup, TargetKey: "CVE-2026-0002"},
	}
	if !reflect.DeepEqual(node.Edges, want) {
		t.Fatalf("edges = %#v", node.Edges)
	}
	for _, key := range []string{"summary", "description"} {
		if _, leaked := node.Properties[key]; leaked {
			t.Fatalf("free-text %q must not be a node property", key)
		}
	}
	if stats.Edges != 3 {
		t.Fatalf("stats = %#v", stats)
	}

	// No CVE: the GHSA id is the advisory group id.
	write, _ = BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{dependencyAlertFact("8", 1)}})
	want = []Edge{
		{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"},
		{Type: RelReferencesAdvisory, TargetLabel: AnchorAdvisoryGroup, TargetKey: "GHSA-aaaa-bbbb-cccc"},
	}
	if !reflect.DeepEqual(write.Nodes[0].Edges, want) {
		t.Fatalf("ghsa edges = %#v", write.Nodes[0].Edges)
	}
}

func TestBuildSecurityAlertGraphAmbiguousAdvisorySetDropsAdvisoryEdges(t *testing.T) {
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1, "CVE-2026-0001"), dependencyAlertFact("7", 1, "CVE-2026-0009")},
	})
	want := []Edge{{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"}}
	if !reflect.DeepEqual(write.Nodes[0].Edges, want) || stats.AmbiguousSkipped != 1 {
		t.Fatalf("edges = %#v stats = %#v", write.Nodes[0].Edges, stats)
	}
}

func TestBuildSecurityAlertGraphScanningAlertsAreMetadataOnly(t *testing.T) {
	code := ownFact(facts.SecurityAlertCodeScanningAlertFactKind, "code-1", 1, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_number": 3, "rule_id": "js/xss",
	})
	secret := ownFact(facts.SecurityAlertSecretScanningAlertFactKind, "secret-1", 1, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_number": 4, "secret_type": "example_token",
	})
	leaky := ownFact(facts.SecurityAlertSecretScanningAlertFactKind, "secret-2", 1, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_number": 5, "secret_type": "example_token",
		"secret": "raw-value-must-never-land",
	})
	leaky.SchemaVersion = "1.0.0"
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{code, secret, leaky}})
	if stats.UndecodableSkipped != 1 || len(write.Nodes) != 2 {
		t.Fatalf("an undeclared raw secret key must fail decode: nodes %d stats %#v", len(write.Nodes), stats)
	}
	for _, n := range write.Nodes {
		for _, banned := range []string{"secret", "snippet", "message", "dismissed_comment", "resolution_comment"} {
			if _, ok := n.Properties[banned]; ok {
				t.Fatalf("node %s carries %q", n.ID, banned)
			}
		}
		want := []Edge{{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"}}
		if !reflect.DeepEqual(n.Edges, want) {
			t.Fatalf("scanning alerts own only FLAGS_REPOSITORY: %#v", n.Edges)
		}
	}
	byID := nodesByID(write.Nodes)
	if _, ok := byID[SecurityAlertNodeID(AlertKindSecretScanning, "github", "repository:r1", "4")]; !ok {
		t.Fatalf("secret alert id missing: %#v", byID)
	}
}

func TestBuildSecurityAlertGraphTombstoneAndScope(t *testing.T) {
	tomb := dependencyAlertFact("7", 2)
	tomb.IsTombstone = true
	tomb.Payload = map[string]any{"provider": "github", "repository_id": "repository:r1", "provider_alert_id": "7"}
	foreign := dependencyAlertFact("9", 1)
	foreign.ScopeID = "scope-other"
	write, _ := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1), tomb, foreign},
	})
	want := []Deletion{{Label: LabelSecurityAlert, ID: SecurityAlertNodeID(AlertKindDependency, "github", "repository:r1", "7"), Fence: Fence{GenerationID: testGen, Token: 2, ObservedAt: t0}}}
	if len(write.Nodes) != 0 || !reflect.DeepEqual(write.Deletions, want) {
		t.Fatalf("write = %#v", write)
	}
}
