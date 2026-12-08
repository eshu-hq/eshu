// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package broad

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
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

func TestWriterUpsertsAndRetractsViaDetachDelete(t *testing.T) {
	t.Parallel()

	exec := &recordedExecutor{}
	writer := NewWildcardScopeWriter(exec, 1)
	rows := []map[string]any{
		{
			"uid":              "scope-uid-1",
			"id":               "scope-uid-1",
			"account_id":       "111122223333",
			"scope_kind":       "service_wildcard",
			"service":          "s3",
			"resource_pattern": "*",
			"principal_uid":    "aws:111122223333:global:aws_iam_role:role-a",
			"actions":          []string{"s3:*"},
			"action_count":     1,
			"wildcard_tier":    "service_full",
			"conditioned":      true,
			"condition_keys":   []string{"aws:SourceVpce"},
			"grant_sources":    []string{"inline"},
			"evaluation_scope": "identity_policy_broad_grant",
			"confidence_tier":  "broad_grant",
			"resolution_mode":  "wildcard_pattern",
			"source_fact_ids":  []string{"fact-1"},
		},
		{
			"uid":              "scope-uid-2",
			"id":               "scope-uid-2",
			"account_id":       "111122223333",
			"scope_kind":       "admin_wildcard",
			"service":          "*",
			"resource_pattern": "*",
			"principal_uid":    "aws:111122223333:global:aws_iam_role:role-b",
			"actions":          []string{"*:*"},
			"action_count":     1,
			"wildcard_tier":    "full_admin",
			"conditioned":      false,
			"condition_keys":   []string{},
			"grant_sources":    []string{"attached_managed"},
			"evaluation_scope": "identity_policy_broad_grant",
			"confidence_tier":  "broad_grant",
			"resolution_mode":  "wildcard_pattern",
			"source_fact_ids":  []string{"fact-2"},
		},
	}

	if err := writer.WriteIAMBroadGrants(context.Background(), rows, "scope-1", "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("expected 1 ExecuteGroup call with 2 batches, got %d", len(exec.groupCalls))
	}
	cypher := exec.groupCalls[0][0].Cypher
	matchIdx := strings.Index(cypher, "MATCH (p:CloudResource")
	mergeIdx := strings.Index(cypher, "MERGE (scope:IAMWildcardScope")
	if matchIdx < 0 || mergeIdx < 0 || matchIdx > mergeIdx {
		t.Fatalf("MATCH (p:CloudResource) must precede MERGE (scope:IAMWildcardScope) so missing principals do not leave orphan scope nodes:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MERGE (p)-[rel:CAN_PERFORM_BROAD]->(scope)") {
		t.Fatalf("missing static CAN_PERFORM_BROAD edge merge:\n%s", cypher)
	}

	if err := writer.RetractIAMBroadGrants(context.Background(), []string{"scope-1"}, "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractIAMBroadGrants error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("retract must run edge + node deletes sequentially via Execute, got execCalls=%d", len(exec.execCalls))
	}
	edgeRetract := exec.execCalls[0]
	if !strings.Contains(edgeRetract.Cypher, "MATCH (:CloudResource)-[rel:CAN_PERFORM_BROAD]->(:IAMWildcardScope)") || !strings.Contains(edgeRetract.Cypher, "DELETE rel") {
		t.Fatalf("first retract must DELETE stale CAN_PERFORM_BROAD edges:\n%s", edgeRetract.Cypher)
	}
	if !strings.Contains(edgeRetract.Cypher, "coalesce(rel.generation_id, '') <> $generation_id") {
		t.Fatalf("edge retract must filter prior generations via coalesce(rel.generation_id, '') <> $generation_id:\n%s", edgeRetract.Cypher)
	}
	if gotGen, _ := edgeRetract.Parameters["generation_id"].(string); gotGen != "gen-1" {
		t.Fatalf("edge retract generation_id param = %q, want %q", gotGen, "gen-1")
	}

	retract := exec.execCalls[1]
	if !strings.Contains(retract.Cypher, "MATCH (n:IAMWildcardScope)") || !strings.Contains(retract.Cypher, "DETACH DELETE n") {
		t.Fatalf("retract must DETACH DELETE n:IAMWildcardScope:\n%s", retract.Cypher)
	}
	if !strings.Contains(retract.Cypher, "coalesce(n.generation_id, '') <> $generation_id") {
		t.Fatalf("retract must filter prior generations via coalesce(n.generation_id, '') <> $generation_id:\n%s", retract.Cypher)
	}
	if gotGen, _ := retract.Parameters["generation_id"].(string); gotGen != "gen-1" {
		t.Fatalf("retract generation_id param = %q, want %q", gotGen, "gen-1")
	}
}

func TestWriterTwoPrincipalSharedNodePartialRevocationAndEmptyScope(t *testing.T) {
	t.Parallel()

	exec := &recordedExecutor{}
	writer := NewWildcardScopeWriter(exec, 10)
	sharedUID := "shared-scope-s3-star"
	rowsGen1 := []map[string]any{
		{
			"uid": sharedUID, "id": sharedUID, "account_id": "111122223333",
			"scope_kind": "service_wildcard", "service": "s3", "resource_pattern": "*",
			"principal_uid": "aws:111122223333:global:aws_iam_role:role-a",
			"actions":       []string{"s3:*"}, "action_count": 1, "wildcard_tier": "service_full",
			"conditioned": false, "condition_keys": []string{}, "grant_sources": []string{"inline"},
			"evaluation_scope": "identity_policy", "confidence_tier": "broad_grant",
			"resolution_mode": "wildcard_pattern", "source_fact_ids": []string{"f-a"},
		},
		{
			"uid": sharedUID, "id": sharedUID, "account_id": "111122223333",
			"scope_kind": "service_wildcard", "service": "s3", "resource_pattern": "*",
			"principal_uid": "aws:111122223333:global:aws_iam_role:role-b",
			"actions":       []string{"s3:*"}, "action_count": 1, "wildcard_tier": "service_full",
			"conditioned": false, "condition_keys": []string{}, "grant_sources": []string{"inline"},
			"evaluation_scope": "identity_policy", "confidence_tier": "broad_grant",
			"resolution_mode": "wildcard_pattern", "source_fact_ids": []string{"f-b"},
		},
	}
	if err := writer.WriteIAMBroadGrants(context.Background(), rowsGen1, "scope-1", "gen-1", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(gen-1) error = %v", err)
	}
	// Gen-2 revokes role-b while role-a still writes the shared IAMWildcardScope UID.
	if err := writer.WriteIAMBroadGrants(context.Background(), rowsGen1[:1], "scope-1", "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("WriteIAMBroadGrants(gen-2) error = %v", err)
	}
	if err := writer.RetractIAMBroadGrants(context.Background(), []string{"scope-1"}, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractIAMBroadGrants(gen-2) error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("expected 2 sequential Execute retract calls (edge + node), got %d", len(exec.execCalls))
	}
	if !strings.Contains(exec.execCalls[0].Cypher, "[rel:CAN_PERFORM_BROAD]") ||
		!strings.Contains(exec.execCalls[0].Cypher, "coalesce(rel.generation_id, '') <> $generation_id") ||
		!strings.Contains(exec.execCalls[0].Cypher, "DELETE rel") {
		t.Fatalf("edge retract must target stale CAN_PERFORM_BROAD edges by generation_id:\n%s", exec.execCalls[0].Cypher)
	}
	if !strings.Contains(exec.execCalls[1].Cypher, "MATCH (n:IAMWildcardScope)") ||
		!strings.Contains(exec.execCalls[1].Cypher, "DETACH DELETE n") {
		t.Fatalf("node retract must DETACH DELETE stale IAMWildcardScope nodes:\n%s", exec.execCalls[1].Cypher)
	}
	if err := writer.RetractIAMBroadGrants(context.Background(), nil, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("empty scopeIDs retract error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("empty scopeIDs must be a no-op, got execCalls=%d", len(exec.execCalls))
	}

	if err := writer.RetractScopeIAMBroadGrants(context.Background(), []string{"scope-1"}, "gen-2", IAMBroadGrantEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIAMBroadGrants error = %v", err)
	}
	if len(exec.execCalls) != 4 {
		t.Fatalf("RetractScopeIAMBroadGrants must run 2 sequential Execute calls, got total execCalls=%d", len(exec.execCalls))
	}
	scopeEdge := exec.execCalls[2]
	scopeNode := exec.execCalls[3]
	if strings.Contains(scopeEdge.Cypher, "generation_id") || !strings.Contains(scopeEdge.Cypher, "DELETE rel") {
		t.Fatalf("RetractScopeIAMBroadGrants edge retract must sweep scope without generation filter:\n%s", scopeEdge.Cypher)
	}
	if strings.Contains(scopeNode.Cypher, "generation_id") || !strings.Contains(scopeNode.Cypher, "DETACH DELETE n") {
		t.Fatalf("RetractScopeIAMBroadGrants node retract must sweep scope without generation filter:\n%s", scopeNode.Cypher)
	}
}
