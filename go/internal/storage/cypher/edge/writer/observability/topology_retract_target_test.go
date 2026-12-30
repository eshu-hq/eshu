// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"strings"
	"testing"
)

// An AlertRule can carry two DOCUMENTED_IN edges: the observability writer's
// edge to a Repository and the documentation writer's edge to a
// DocumentationDocument (#12263). The topology retracts must name their
// target labels so they can never reach the documentation edge, even before
// the evidence_source filter applies.
func TestTopologyRetractsNameTheirTargetLabels(t *testing.T) {
	for name, cypher := range map[string]string{
		"desired_set": topologyDesiredSetRetractCypher(AlertRuleLabel),
		"stale_sweep": topologyStaleEdgeSweepCypher(AlertRuleLabel),
	} {
		start := strings.Index(cypher, "]->(")
		if start < 0 {
			t.Fatalf("%s retract has no outgoing relationship target: %s", name, cypher)
		}
		target := cypher[start:]
		end := strings.Index(target, ")")
		if end < 0 {
			t.Fatalf("%s retract target is not closed: %s", name, target)
		}
		target = target[:end+1]
		if !strings.Contains(target, ":") || !strings.Contains(target, topologyRepositoryLabel) {
			t.Errorf("%s retract target %q does not name Repository", name, target)
		}
		if strings.Contains(target, "DocumentationDocument") {
			t.Errorf("%s retract target %q reaches DocumentationDocument", name, target)
		}
	}
}

// Every label a source's vocabulary targets is named, so tightening the
// retract never strands an owned edge.
func TestTopologyRetractTargetsCoverEveryVocabularyTarget(t *testing.T) {
	for _, label := range topologyNodeLabelsSorted() {
		targets := "|" + topologyTargetLabelsForSource(label) + "|"
		for _, shapes := range topologyEdgeVocabulary {
			for _, shape := range shapes {
				if shape.source == label && !strings.Contains(targets, "|"+shape.target+"|") {
					t.Errorf("source %s target labels %q miss %s", label, targets, shape.target)
				}
			}
		}
	}
}

// The runbook bridge's target key is a normalized HTTPS URL, while
// Repository.remote_url keeps the collector's raw .git or SCP form. Matching
// the raw property turned every collector-shaped repository into a silent
// no-op, so the bridge must match the normalized property (#12263).
func TestTopologyRemoteURLMatchUsesTheNormalizedProperty(t *testing.T) {
	got := topologyMatchPredicates("r", topologyMatchRemoteURL)
	if got != "r.normalized_remote_url = row.target_key" {
		t.Fatalf("remote_url match predicate = %q, want the normalized_remote_url equality", got)
	}
}
