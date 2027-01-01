// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestLegacyRulePackNullFenceAdoptsSameEvidenceSource(t *testing.T) {
	t.Parallel()

	edge, err := EdgeRetractCypher(EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{"CAN_ASSUME"}, RulePack: "iam_can_assume", AdoptLegacyUnpackedOwner: true,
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
		AdoptLegacyUnpackedOwner: true,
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
		AdoptLegacyUnpackedOwner: true,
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
		PreserveForeignOwner: true, AdoptLegacyUnpackedOwner: true,
	}, []map[string]any{{"uid": "cidr-1", "cidr": "10.0.0.0/8"}}, Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/security-group-endpoints",
		TruthLevel: TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
	}); err != nil && err != sourcecypher.ErrCountedWriteUnsupported {
		// The recording executor may not implement counted writes; the Cypher
		// still has to compile through WriteNodes.
		if writeErr := owned.WriteNodes(context.Background(), NodeWriteSpec{
			Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"},
			PreserveForeignOwner: true, AdoptLegacyUnpackedOwner: true,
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
	if !strings.Contains(upsert, ownedNodeAdoptLegacyPredicate) {
		t.Fatalf("owned-node upsert must adopt legacy rule_pack IS NULL nodes:\n%s", upsert)
	}
}

// TestLegacyRulePackNullFenceIsStrictWithoutOptIn is the strict mirror of
// TestLegacyRulePackNullFenceAdoptsSameEvidenceSource: without
// AdoptLegacyUnpackedOwner every retract fence is an exact rule_pack match and
// the owned-node upsert guard never treats a NULL rule_pack as owned.
func TestLegacyRulePackNullFenceIsStrictWithoutOptIn(t *testing.T) {
	t.Parallel()
	edge, err := EdgeRetractCypher(EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{"CAN_ASSUME"}, RulePack: "iam_can_assume",
	})
	if err != nil {
		t.Fatalf("EdgeRetractCypher: %v", err)
	}
	exec := &recordingGroupExecutor{}
	if err := NewGenericNodeWriter(exec, 500).RetractNodesByScope(context.Background(), NodeRetractSpec{
		Label: "CidrBlock", ScopeIDs: []string{"scope-1"},
		EvidenceSource: "reducer/security-group-endpoints", RulePack: "security_group_cidr",
	}); err != nil {
		t.Fatalf("RetractNodesByScope: %v", err)
	}
	nodeCypher := exec.executeCalls[0].Cypher
	if err := NewGenericNodePropertyWriter(exec, 500).RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
		Label: "CloudResource", IdentityKey: "uid",
		Properties: []string{"s3_internet_exposure_state"}, ProvenancePrefix: "s3_internet_exposure_",
		ScopeIDs: []string{"scope-1"}, EvidenceSource: "reducer/s3-internet-exposure", RulePack: "s3_internet_exposure",
	}); err != nil {
		t.Fatalf("RetractNodeProperties: %v", err)
	}
	propCypher := exec.executeCalls[len(exec.executeCalls)-1].Cypher
	for name, tc := range map[string]struct{ cypher, want string }{
		"edge":     {edge, "rel.rule_pack = $rule_pack"},
		"node":     {nodeCypher, "n.rule_pack = $rule_pack"},
		"property": {propCypher, "n.s3_internet_exposure_rule_pack = $rule_pack"},
	} {
		if !strings.Contains(tc.cypher, tc.want) {
			t.Errorf("%s retract missing strict fence %q:\n%s", name, tc.want, tc.cypher)
		}
		if strings.Contains(tc.cypher, "coalesce(") || strings.Contains(tc.cypher, "IS NULL") {
			t.Errorf("%s retract must not adopt legacy rows without opt-in:\n%s", name, tc.cypher)
		}
	}
	if err := NewGenericNodeWriter(exec, 500).WriteNodes(context.Background(), NodeWriteSpec{
		Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"},
		PreserveForeignOwner: true,
	}, []map[string]any{{"uid": "cidr-1", "cidr": "10.0.0.0/8"}}, Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/security-group-endpoints",
		TruthLevel: TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
	}); err != nil {
		t.Fatalf("WriteNodes: %v", err)
	}
	var upsert string
	for _, group := range exec.groupCalls {
		for _, stmt := range group {
			if strings.Contains(stmt.Cypher, "MERGE (n:CidrBlock") {
				upsert = stmt.Cypher
			}
		}
	}
	for _, stmt := range exec.executeCalls {
		if strings.Contains(stmt.Cypher, "MERGE (n:CidrBlock") {
			upsert = stmt.Cypher
		}
	}
	if !strings.Contains(upsert, ownedNodePredicate) || strings.Contains(upsert, "IS NULL") {
		t.Fatalf("strict owned-node upsert must use ownedNodePredicate and never adopt NULL rule_pack:\n%s", upsert)
	}
}

// TestLegacyAdoptionFailsClosedWithBlankRulePack proves every writer refuses an
// adoption request that names no rule_pack, because the widened fence would
// then match every NULL-rule_pack row under the evidence_source.
func TestLegacyAdoptionFailsClosedWithBlankRulePack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	exec := &recordingGroupExecutor{}
	nodes := NewGenericNodeWriter(exec, 500)
	edges := NewGenericEdgeWriter(exec, 500)
	props := NewGenericNodePropertyWriter(exec, 500)
	prov := Provenance{ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/x", TruthLevel: TruthLevelDerived}
	edgeRetract := EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource", EdgeTypes: []string{"CAN_ASSUME"},
		ScopeIDs: []string{"scope-1"}, EvidenceSource: "reducer/x", AdoptLegacyUnpackedOwner: true,
	}
	nodeRetract := NodeRetractSpec{
		Label: "CidrBlock", IdentityKeys: []string{"uid"}, ScopeIDs: []string{"scope-1"},
		EvidenceSource: "reducer/x", AdoptLegacyUnpackedOwner: true,
	}
	cases := map[string]func() error{
		"EdgeRetractCypher": func() error { _, err := EdgeRetractCypher(edgeRetract); return err },
		"RetractEdges":      func() error { return edges.RetractEdges(ctx, edgeRetract) },
		"RetractEdgesBySourceIDs": func() error {
			spec := edgeRetract
			spec.SourceIdentityKey = "uid"
			return edges.RetractEdgesBySourceIDs(ctx, spec, []string{"a"})
		},
		"RetractNodesByScope": func() error { return nodes.RetractNodesByScope(ctx, nodeRetract) },
		"RetractNodes": func() error {
			return nodes.RetractNodes(ctx, nodeRetract, []map[string]any{{"uid": "a"}})
		},
		"RetractNodeProperties": func() error {
			return props.RetractNodeProperties(ctx, NodePropertyRetractSpec{
				Label: "CloudResource", IdentityKey: "uid", Properties: []string{"s3_internet_exposure_state"},
				ProvenancePrefix: "s3_internet_exposure_", ScopeIDs: []string{"scope-1"},
				EvidenceSource: "reducer/x", AdoptLegacyUnpackedOwner: true,
			})
		},
		"WriteNodes": func() error {
			return nodes.WriteNodes(ctx, NodeWriteSpec{
				Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"},
				PreserveForeignOwner: true, AdoptLegacyUnpackedOwner: true,
			}, []map[string]any{{"uid": "a", "cidr": "10.0.0.0/8"}}, prov)
		},
		"WriteEdges": func() error {
			return edges.WriteEdges(ctx, EdgeWriteSpec{
				SourceLabel: "CloudResource", TargetLabel: "CloudResource",
				SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: "CAN_ASSUME",
				PreserveForeignOwner: true, AdoptLegacyUnpackedOwner: true,
			}, []map[string]any{{"source_uid": "a", "target_uid": "b"}}, prov)
		},
	}
	for name, run := range cases {
		if err := run(); !errors.Is(err, ErrAdoptRequiresRulePack) {
			t.Errorf("%s with AdoptLegacyUnpackedOwner and blank RulePack: err = %v, want ErrAdoptRequiresRulePack", name, err)
		}
	}
	// Positive pair: the same retract with a rule_pack is accepted.
	spec := edgeRetract
	spec.RulePack = "iam_can_assume"
	if _, err := EdgeRetractCypher(spec); err != nil {
		t.Fatalf("EdgeRetractCypher with rule_pack: %v", err)
	}
}
