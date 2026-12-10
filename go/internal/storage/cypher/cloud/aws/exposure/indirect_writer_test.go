// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cypherec2 "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
)

type recordedExecutor struct {
	execCalls  []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
}

func (e *recordedExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.execCalls = append(e.execCalls, stmt)
	return nil
}

func (e *recordedExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	e.groupCalls = append(e.groupCalls, stmts)
	return nil
}

type stubExistenceReader struct {
	existing map[string]bool
	calls    int
}

func (r *stubExistenceReader) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	r.calls++
	var out []map[string]any
	if uids, ok := params["candidate_uids"].([]any); ok {
		for _, raw := range uids {
			if uid, ok := raw.(string); ok && r.existing[uid] {
				out = append(out, map[string]any{"existing_uid": uid})
			}
		}
	}
	return out, nil
}

func TestWriterEdgeUpsertAndRetractDispatch(t *testing.T) {
	t.Parallel()

	exec := &recordedExecutor{}
	writer := NewIndirectExposureWriter(exec, nil, 1)
	rows := []map[string]any{
		{
			"backend_uid":        "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
			"entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
			"exposure_mode":      "alb_target",
			"via_uids":           []string{"aws:111122223333:us-east-1:aws_elbv2_listener:l1"},
			"hop_count":          2,
			"port":               443,
			"protocol":           "HTTPS",
			"waf_posture":        "protected_l7",
			"origin_bypass_risk": false,
			"resolution_mode":    "relationship_chain",
			"source_fact_ids":    []string{"fact-1"},
		},
		{
			"backend_uid":        "aws:111122223333:us-east-1:aws_ec2_instance:i-2",
			"entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
			"exposure_mode":      "alb_target",
			"via_uids":           []string{"aws:111122223333:us-east-1:aws_elbv2_listener:l1"},
			"hop_count":          2,
			"port":               443,
			"protocol":           "HTTPS",
			"waf_posture":        "protected_l7",
			"origin_bypass_risk": false,
			"resolution_mode":    "relationship_chain",
			"source_fact_ids":    []string{"fact-2"},
		},
	}

	if err := writer.WriteIndirectExposureEdges(context.Background(), rows, "scope-1", "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureEdges error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("expected 1 ExecuteGroup call with 2 batches, got groupCalls=%d", len(exec.groupCalls))
	}
	stmt := exec.groupCalls[0][0]
	if !strings.Contains(stmt.Cypher, "MERGE (backend)-[rel:EXPOSED_VIA]->(entry)") {
		t.Fatalf("unexpected edge MERGE template:\n%s", stmt.Cypher)
	}

	if err := writer.RetractIndirectExposureEdges(context.Background(), []string{"scope-1"}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureEdges error = %v", err)
	}
	if len(exec.execCalls) != 1 {
		t.Fatalf("retract must run sequentially through Execute (never ExecuteGroup), got execCalls=%d", len(exec.execCalls))
	}
	retract := exec.execCalls[0]
	if !strings.Contains(retract.Cypher, "[rel:EXPOSED_VIA]") || !strings.Contains(retract.Cypher, "DELETE rel") || strings.Contains(retract.Cypher, "DETACH DELETE") {
		t.Fatalf("retract must DELETE [rel:EXPOSED_VIA] without DETACH DELETE:\n%s", retract.Cypher)
	}
	if !strings.Contains(retract.Cypher, "coalesce(rel.generation_id, '') <> $generation_id") {
		t.Fatalf("edge retract must filter prior generations via coalesce(rel.generation_id, '') <> $generation_id:\n%s", retract.Cypher)
	}
	if gotGen, _ := retract.Parameters["generation_id"].(string); gotGen != "gen-1" {
		t.Fatalf("edge retract generation_id param = %q, want %q", gotGen, "gen-1")
	}

	if err := writer.RetractScopeIndirectExposureEdges(context.Background(), []string{"scope-1"}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureEdges error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("expected 2 sequential Execute calls after scope retract, got %d", len(exec.execCalls))
	}
	scopeRetract := exec.execCalls[1]
	if strings.Contains(scopeRetract.Cypher, "generation_id") || !strings.Contains(scopeRetract.Cypher, "DELETE rel") {
		t.Fatalf("scope edge retract must sweep all EXPOSED_VIA edges in scope without generation filter:\n%s", scopeRetract.Cypher)
	}
}

func TestWriterNodePropertiesRequireExistenceConfirmationAndRemainDisjoint(t *testing.T) {
	t.Parallel()

	exec := &recordedExecutor{}
	noReader := NewIndirectExposureWriter(exec, nil, 0)
	sample := []map[string]any{{
		"uid":                "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
		"indirectly_exposed": true,
		"state":              "indirectly_exposed",
		"reason":             "exposed_via_internet_facing_alb",
		"entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
		"hop_count":          2,
		"via_uids":           []string{"l-1"},
		"waf_posture":        "protected_l7",
		"origin_bypass_risk": false,
		"source_fact_id":     "fact-1",
	}}
	if err := noReader.WriteIndirectExposureNodes(context.Background(), sample, "scope-1", "gen-1", IndirectExposureEvidenceSource); err == nil {
		t.Fatal("expected error when existence reader is nil")
	}

	reader := &stubExistenceReader{existing: map[string]bool{
		"aws:111122223333:us-east-1:aws_ec2_instance:i-1": true,
	}}
	writer := NewIndirectExposureWriter(exec, reader, 0)
	rows := []map[string]any{
		sample[0],
		{
			"uid":                "aws:111122223333:us-east-1:aws_ec2_instance:i-missing",
			"indirectly_exposed": true,
			"state":              "indirectly_exposed",
			"reason":             "exposed_via_internet_facing_alb",
			"entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
			"hop_count":          2,
			"via_uids":           []string{"l-1"},
			"waf_posture":        "protected_l7",
			"origin_bypass_risk": false,
			"source_fact_id":     "fact-2",
		},
	}
	if err := writer.WriteIndirectExposureNodes(context.Background(), rows, "scope-1", "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes error = %v", err)
	}
	if reader.calls != 1 {
		t.Fatalf("existence reader calls = %d, want 1", reader.calls)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("expected 1 batched write call, got %d", len(exec.groupCalls))
	}
	batchRows := exec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(batchRows) != 1 || batchRows[0]["uid"] != "aws:111122223333:us-east-1:aws_ec2_instance:i-1" {
		t.Fatalf("unconfirmed node must be dropped rather than fabricated; got rows=%v", batchRows)
	}
	cypher := exec.groupCalls[0][0].Cypher
	if strings.Contains(cypher, "ec2_internet_exposure") || strings.Contains(cypher, "resource.internet_exposed") {
		t.Fatalf("indirect exposure write must never touch ec2_internet_exposure_* properties:\n%s", cypher)
	}
	if strings.Contains(cypher, "SET resource.ec2_direct_exposure_tier") || strings.Contains(cypher, "SET resource.ec2_direct_open_internet_ports") {
		t.Fatalf("indirect exposure write must never mutate ec2_direct_* component properties:\n%s", cypher)
	}
	for _, want := range []string{
		"resource.indirect_exposure_tier = CASE WHEN row.exposure_tier IS NULL OR row.exposure_tier = '' THEN null ELSE row.exposure_tier END",
		"resource.indirect_open_internet_ports = coalesce(row.open_internet_ports, [])",
		"resource.exposure_tier = canonical_tier",
		"resource.open_internet_ports = CASE WHEN canonical_tier IS NULL THEN null ELSE merged_ports END",
		"reduce(acc = [], p IN coalesce(resource.ec2_direct_open_internet_ports, []) + coalesce(resource.indirect_open_internet_ports, [])",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("indirect exposure node upsert missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "CALL {") {
		t.Fatalf("indirect exposure node upsert must not use CALL {} correlated subqueries:\n%s", cypher)
	}

	if err := writer.RetractIndirectExposureNodes(context.Background(), []string{"scope-1"}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureNodes error = %v", err)
	}
	if len(exec.execCalls) != 1 || !strings.Contains(exec.execCalls[0].Cypher, "REMOVE ") || strings.Contains(exec.execCalls[0].Cypher, "DELETE ") {
		t.Fatalf("node retract must REMOVE indirect_exposure_* sequentially without deleting nodes:\n%v", exec.execCalls)
	}
	nodeRetract := exec.execCalls[0]
	if !strings.Contains(nodeRetract.Cypher, "coalesce(candidate.indirect_exposure_generation_id, '') <> $generation_id") {
		t.Fatalf("node retract must filter prior generations via coalesce(candidate.indirect_exposure_generation_id, '') <> $generation_id:\n%s", nodeRetract.Cypher)
	}
	if strings.Contains(nodeRetract.Cypher, "REMOVE resource.ec2_direct_exposure_tier") || strings.Contains(nodeRetract.Cypher, "REMOVE resource.ec2_direct_open_internet_ports") {
		t.Fatalf("indirect node retract must never remove ec2_direct_* component properties:\n%s", nodeRetract.Cypher)
	}
	for _, want := range []string{
		"resource.indirect_exposure_tier",
		"resource.indirect_open_internet_ports",
		"resource.exposure_tier = canonical_tier",
		"resource.open_internet_ports = CASE WHEN canonical_tier IS NULL THEN null ELSE merged_ports END",
		"reduce(acc = [], p IN coalesce(resource.ec2_direct_open_internet_ports, []) + coalesce(resource.indirect_open_internet_ports, [])",
	} {
		if !strings.Contains(nodeRetract.Cypher, want) {
			t.Fatalf("node retract missing %q:\n%s", want, nodeRetract.Cypher)
		}
	}
	if strings.Contains(nodeRetract.Cypher, "CALL {") {
		t.Fatalf("indirect node retract must not use CALL {} correlated subqueries:\n%s", nodeRetract.Cypher)
	}
	if gotGen, _ := nodeRetract.Parameters["generation_id"].(string); gotGen != "gen-1" {
		t.Fatalf("node retract generation_id param = %q, want %q", gotGen, "gen-1")
	}

	if err := writer.RetractScopeIndirectExposureNodes(context.Background(), []string{"scope-1"}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureNodes error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("expected 2 sequential Execute calls after scope node retract, got %d", len(exec.execCalls))
	}
	scopeNodeRetract := exec.execCalls[1]
	if strings.Contains(scopeNodeRetract.Cypher, "indirect_exposure_generation_id, '') <>") || !strings.Contains(scopeNodeRetract.Cypher, "REMOVE ") {
		t.Fatalf("scope node retract must REMOVE indirect_exposure_* properties without generation filter:\n%s", scopeNodeRetract.Cypher)
	}
	if strings.Contains(scopeNodeRetract.Cypher, "REMOVE resource.ec2_direct_exposure_tier") || strings.Contains(scopeNodeRetract.Cypher, "REMOVE resource.ec2_direct_open_internet_ports") {
		t.Fatalf("scope indirect node retract must never remove ec2_direct_* component properties:\n%s", scopeNodeRetract.Cypher)
	}
	for _, want := range []string{
		"resource.indirect_exposure_tier",
		"resource.indirect_open_internet_ports",
		"resource.exposure_tier = canonical_tier",
		"resource.open_internet_ports = CASE WHEN canonical_tier IS NULL THEN null ELSE merged_ports END",
		"reduce(acc = [], p IN coalesce(resource.ec2_direct_open_internet_ports, []) + coalesce(resource.indirect_open_internet_ports, [])",
	} {
		if !strings.Contains(scopeNodeRetract.Cypher, want) {
			t.Fatalf("scope node retract missing %q:\n%s", want, scopeNodeRetract.Cypher)
		}
	}
	if strings.Contains(scopeNodeRetract.Cypher, "CALL {") {
		t.Fatalf("scope indirect node retract must not use CALL {} correlated subqueries:\n%s", scopeNodeRetract.Cypher)
	}
}

func TestCanonicalExposureSynthesisCypherParityWithEC2DirectWriter(t *testing.T) {
	t.Parallel()

	if CanonicalExposureSynthesisCypher != cypherec2.CanonicalExposureSynthesisCypher {
		t.Fatalf("exposure and ec2 CanonicalExposureSynthesisCypher diverged:\nexposure:\n%s\nec2:\n%s",
			CanonicalExposureSynthesisCypher, cypherec2.CanonicalExposureSynthesisCypher)
	}
}
