// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type spyGroupExecutor struct {
	executed []sourcecypher.Statement
	grouped  [][]sourcecypher.Statement
	execErr  error
	groupErr error
}

func (s *spyGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	s.executed = append(s.executed, stmt)
	return s.execErr
}

func (s *spyGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	s.grouped = append(s.grouped, stmts)
	return s.groupErr
}

func TestWriterNodeAndEdgeUpsertUsesGroupExecutor(t *testing.T) {
	t.Parallel()

	exec := &spyGroupExecutor{}
	w := NewWriter(exec, 10)
	ttl := int64(300)

	err := w.WriteDNSRecordNodes(t.Context(), []map[string]any{{
		"uid":                     "dns_record:aws:123:Z1:app.example.com:A",
		"provider":                "aws",
		"account_id":              "123456789012",
		"hosted_zone_id":          "Z1",
		"hosted_zone_name":        "example.com",
		"record_name":             "app.example.com.",
		"normalized_record_name":  "app.example.com",
		"record_type":             "A",
		"ttl":                     ttl,
		"targets":                 []string(nil),
		"zone_cloud_resource_uid": "cloud_resource:aws:zone",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteDNSRecordNodes() error = %v", err)
	}

	err = w.WriteDNSRecordEdges(t.Context(), []map[string]any{
		{
			"source_uid":        "dns_record:aws:123:Z1:app.example.com:A",
			"target_uid":        "cloud_resource:aws:zone",
			"relationship_type": string(edgetype.InZone),
			"provider":          "aws",
			"account_id":        "123456789012",
			"resolution_mode":   "zone_exact",
		},
		{
			"source_uid":        "dns_record:aws:123:Z1:app.example.com:A",
			"target_uid":        "cloud_resource:aws:alb",
			"relationship_type": string(edgetype.RoutesTo),
			"provider":          "aws",
			"account_id":        "123456789012",
			"resolution_mode":   "alias_exact",
		},
	}, "scope-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteDNSRecordEdges() error = %v", err)
	}

	if len(exec.grouped) != 2 {
		t.Fatalf("ExecuteGroup calls = %d, want 2 (nodes then edges)", len(exec.grouped))
	}
	if len(exec.executed) != 0 {
		t.Fatalf("unexpected direct Execute calls = %d", len(exec.executed))
	}
	edgeStmts := exec.grouped[1]
	if len(edgeStmts) != 2 {
		t.Fatalf("edge group statements = %d, want 2 (IN_ZONE and ROUTES_TO)", len(edgeStmts))
	}
	if !strings.Contains(edgeStmts[0].Cypher, ":IN_ZONE]->") || !strings.Contains(edgeStmts[1].Cypher, ":ROUTES_TO]->") {
		t.Fatalf("unexpected deterministic edge order: %q, %q", edgeStmts[0].Cypher, edgeStmts[1].Cypher)
	}
	if !strings.Contains(exec.grouped[0][0].Cypher, "SET d.id = row.uid") {
		t.Fatalf("node upsert Cypher must set d.id = row.uid:\n%s", exec.grouped[0][0].Cypher)
	}
	nodeRows := exec.grouped[0][0].Parameters["rows"].([]map[string]any)
	if nodeRows[0]["uid"] != "dns_record:aws:123:Z1:app.example.com:A" {
		t.Fatalf("unexpected node uid = %v", nodeRows[0]["uid"])
	}
	if targets := nodeRows[0]["targets"].([]string); targets == nil {
		t.Fatal("nil Targets should normalize to non-nil empty slice")
	}
}

func TestWriterRejectsUnknownEdgeType(t *testing.T) {
	t.Parallel()

	exec := &spyGroupExecutor{}
	w := NewWriter(exec, 10)
	err := w.WriteDNSRecordEdges(t.Context(), []map[string]any{{
		"source_uid":        "dns:1",
		"target_uid":        "cr:1",
		"relationship_type": "ARBITRARY_EDGE",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("expected error for unsupported relationship_type")
	}
	if len(exec.grouped) != 0 || len(exec.executed) != 0 {
		t.Fatal("writer dispatched statements after rejecting edge vocabulary")
	}
}

func TestWriterRetractsUseSequentialExecuteAndCallSubqueryAnchors(t *testing.T) {
	t.Parallel()

	exec := &spyGroupExecutor{}
	w := NewWriter(exec, 2)

	if err := w.RetractStaleDNSRecordEdges(t.Context(), "scope-1", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleDNSRecordEdges() error = %v", err)
	}
	if err := w.RetractStaleDNSRecordNodes(t.Context(), "scope-1", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleDNSRecordNodes() error = %v", err)
	}
	if err := w.RetractDNSRecordEdges(t.Context(), []string{"scope-1"}, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractDNSRecordEdges() error = %v", err)
	}
	if err := w.RetractDNSRecordEdgesByUIDs(t.Context(), []string{"scope-1"}, []string{"u1", "u2", "u3"}, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractDNSRecordEdgesByUIDs() error = %v", err)
	}
	if err := w.RetractScopeDNSRecordNodes(t.Context(), []string{"scope-1"}, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractScopeDNSRecordNodes() error = %v", err)
	}

	if len(exec.grouped) != 0 {
		t.Fatalf("retracts must never use ExecuteGroup; got %d grouped calls", len(exec.grouped))
	}
	if len(exec.executed) != 6 {
		t.Fatalf("executed retract count = %d, want 6 (including 2 uid batches)", len(exec.executed))
	}
	for i, stmt := range exec.executed {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Errorf("stmt[%d] operation = %q, want %q", i, stmt.Operation, sourcecypher.OperationCanonicalRetract)
		}
		if !strings.Contains(stmt.Cypher, "CALL {\n  WITH d\n") {
			t.Errorf("stmt[%d] must anchor via CALL { WITH d ... } subquery:\n%s", i, stmt.Cypher)
		}
	}
}

func TestWriterEmptyAndRetryableErrors(t *testing.T) {
	t.Parallel()

	wNil := NewWriter(nil, 0)
	if err := wNil.WriteDNSRecordNodes(t.Context(), nil, "s", "g", EvidenceSource); err != nil {
		t.Fatalf("empty nodes should be a no-op, got %v", err)
	}
	if err := wNil.WriteDNSRecordEdges(t.Context(), nil, "s", "g", EvidenceSource); err != nil {
		t.Fatalf("empty edges should be a no-op, got %v", err)
	}
	if err := wNil.RetractDNSRecordEdges(t.Context(), nil, "g", EvidenceSource); err != nil {
		t.Fatalf("empty scopes retract should be a no-op, got %v", err)
	}
	if err := wNil.WriteDNSRecordNodes(t.Context(), []map[string]any{{"uid": "u"}}, "s", "g", EvidenceSource); err == nil {
		t.Fatal("expected error with nil executor")
	}

	transient := errors.New("connection reset by peer")
	wErr := NewWriter(&spyGroupExecutor{execErr: transient}, 10)
	err := wErr.RetractStaleDNSRecordEdges(t.Context(), "s", "g", EvidenceSource)
	if err == nil || !errors.Is(err, transient) {
		t.Fatalf("expected wrapped transient error, got %v", err)
	}
}
