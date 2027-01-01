// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestLegacyRulePackNullFenceAdoptsSameEvidenceSource(t *testing.T) {
	t.Parallel()

	edge, err := EdgeRetractCypher(EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{"CAN_ASSUME"}, RulePack: "iam_can_assume",
	})
	if err != nil {
		t.Fatalf("EdgeRetractCypher: %v", err)
	}
	if !strings.Contains(edge, "rel.evidence_source = $evidence_source") {
		t.Fatalf("edge retract lost evidence_source fence:\n%s", edge)
	}
	if !strings.Contains(edge, "coalesce(rel.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("edge retract must adopt legacy rule_pack IS NULL rows:\n%s", edge)
	}

	exec := &recordingGroupExecutor{}
	nodes := NewGenericNodeWriter(exec, 500)
	if err := nodes.RetractNodesByScope(context.Background(), NodeRetractSpec{
		Label: "CidrBlock", ScopeIDs: []string{"scope-1"},
		EvidenceSource: "reducer/security-group-endpoints", RulePack: "security_group_cidr",
	}); err != nil {
		t.Fatalf("RetractNodesByScope: %v", err)
	}
	nodeCypher := exec.executeCalls[0].Cypher
	if !strings.Contains(nodeCypher, "n.evidence_source = $evidence_source") {
		t.Fatalf("node retract lost evidence_source fence:\n%s", nodeCypher)
	}
	if !strings.Contains(nodeCypher, "coalesce(n.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("node retract must adopt legacy rule_pack IS NULL rows:\n%s", nodeCypher)
	}

	props := NewGenericNodePropertyWriter(exec, 500)
	if err := props.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
		Label: "CloudResource", IdentityKey: "uid",
		Properties: []string{"s3_internet_exposure_state"}, ProvenancePrefix: "s3_internet_exposure_",
		ScopeIDs: []string{"scope-1"}, EvidenceSource: "reducer/s3-internet-exposure", RulePack: "s3_internet_exposure",
	}); err != nil {
		t.Fatalf("RetractNodeProperties: %v", err)
	}
	propCypher := exec.executeCalls[len(exec.executeCalls)-1].Cypher
	if !strings.Contains(propCypher, "n.s3_internet_exposure_evidence_source = $evidence_source") {
		t.Fatalf("property retract lost evidence_source fence:\n%s", propCypher)
	}
	if !strings.Contains(propCypher, "coalesce(n.s3_internet_exposure_rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("property retract must adopt legacy prefixed rule_pack IS NULL rows:\n%s", propCypher)
	}

	owned := NewGenericNodeWriter(exec, 500)
	if _, err := owned.WriteNodesCounted(context.Background(), NodeWriteSpec{
		Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"},
		PreserveForeignOwner: true,
	}, []map[string]any{{"uid": "cidr-1", "cidr": "10.0.0.0/8"}}, Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/security-group-endpoints",
		TruthLevel: TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
	}); err != nil && err != sourcecypher.ErrCountedWriteUnsupported {
		// The recording executor may not implement counted writes; the Cypher
		// still has to compile through WriteNodes.
		if writeErr := owned.WriteNodes(context.Background(), NodeWriteSpec{
			Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"},
			PreserveForeignOwner: true,
		}, []map[string]any{{"uid": "cidr-1", "cidr": "10.0.0.0/8"}}, Provenance{
			ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/security-group-endpoints",
			TruthLevel: TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
		}); writeErr != nil {
			t.Fatalf("WriteNodes: %v", writeErr)
		}
	}
	var upsert string
	for _, stmt := range exec.groupCalls {
		for _, s := range stmt {
			if strings.Contains(s.Cypher, "MERGE (n:CidrBlock") {
				upsert = s.Cypher
			}
		}
	}
	if upsert == "" {
		for _, s := range exec.executeCalls {
			if strings.Contains(s.Cypher, "MERGE (n:CidrBlock") {
				upsert = s.Cypher
			}
		}
	}
	if upsert == "" {
		t.Fatal("missing CidrBlock upsert cypher")
	}
	if !strings.Contains(upsert, "coalesce(n.rule_pack, row.rule_pack) = row.rule_pack") {
		t.Fatalf("owned-node upsert must adopt legacy rule_pack IS NULL nodes:\n%s", upsert)
	}
}
