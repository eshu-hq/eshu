// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logs

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	calls      []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
	errAtCall  error
}

func (r *recordingExecutor) Execute(_ context.Context, statement sourcecypher.Statement) error {
	r.calls = append(r.calls, statement)
	if r.errAtCall != nil {
		return r.errAtCall
	}
	return nil
}

func (r *recordingExecutor) ExecuteGroup(_ context.Context, statements []sourcecypher.Statement) error {
	r.groupCalls = append(r.groupCalls, statements)
	return nil
}

func unifiedSampleRows() []map[string]any {
	return []map[string]any{{
		"source_uid":          "aws_elbv2_load_balancer:111122223333:us-east-1:app-lb",
		"target_uid":          "aws_s3_bucket:111122223333:us-east-1:arn:aws:s3:::alb-logs",
		"relationship_type":   "LOGS_TO",
		"log_source_type":     "alb_access_logs",
		"log_source_types":    []string{"alb_access_logs"},
		"target_service_type": "aws_s3_bucket",
		"resolution_mode":     "name",
		"source_fact_ids":     []string{"fact-alb-1"},
	}}
}

func TestUnifiedLogsToWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewUnifiedLogsToWriter(executor, 0)

	if err := writer.WriteUnifiedLogsToEdges(context.Background(), nil, "scope-1", "gen-1", "reducer/unified-logs-to"); err != nil {
		t.Fatalf("WriteUnifiedLogsToEdges error = %v", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0", len(executor.calls))
	}
}

func TestUnifiedLogsToWriterUsesStaticMergeAndRequiredProperties(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewUnifiedLogsToWriter(executor, 0)

	if err := writer.WriteUnifiedLogsToEdges(context.Background(), unifiedSampleRows(), "scope-1", "gen-1", "reducer/unified-logs-to"); err != nil {
		t.Fatalf("WriteUnifiedLogsToEdges error = %v", err)
	}
	if len(executor.groupCalls) != 1 || len(executor.groupCalls[0]) != 1 {
		t.Fatalf("len(groupCalls) = %d, want 1 batch group", len(executor.groupCalls))
	}
	cypher := executor.groupCalls[0][0].Cypher
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:CloudResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:LOGS_TO]->(target)",
		"rel.log_source_type = row.log_source_type",
		"rel.log_source_types = row.log_source_types",
		"rel.target_service_type = row.target_service_type",
		"rel.resolution_mode = row.resolution_mode",
		"rel.source_fact_ids = row.source_fact_ids",
		"rel.scope_id = row.scope_id",
		"rel.generation_id = row.generation_id",
		"rel.evidence_source = row.evidence_source",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "MERGE (source)-[rel:LOGS_TO {") {
		t.Fatalf("MERGE must not carry a property map:\n%s", cypher)
	}
}

func TestUnifiedLogsToWriterRejectsInvalidResolutionMode(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewUnifiedLogsToWriter(executor, 0)
	rows := unifiedSampleRows()
	rows[0]["resolution_mode"] = "guess"

	if err := writer.WriteUnifiedLogsToEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/unified-logs-to"); err == nil {
		t.Fatal("expected error for unsupported resolution_mode")
	}
}

func TestUnifiedLogsToWriterAcceptsCanonicalCloudWatchLogGroupType(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewUnifiedLogsToWriter(executor, 0)
	rows := []map[string]any{{
		"source_uid":          "aws_wafv2_web_acl:111122223333:us-east-1:acl-1",
		"target_uid":          "aws_cloudwatch_logs_log_group:111122223333:us-east-1:/aws/waf/1",
		"relationship_type":   "LOGS_TO",
		"log_source_type":     "waf_logs",
		"log_source_types":    []string{"waf_logs"},
		"target_service_type": "aws_cloudwatch_logs_log_group",
		"resolution_mode":     "arn_exact",
		"source_fact_ids":     []string{"fact-waf-1"},
	}}
	if err := writer.WriteUnifiedLogsToEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/unified-logs-to"); err != nil {
		t.Fatalf("WriteUnifiedLogsToEdges(canonical aws_cloudwatch_logs_log_group) error = %v", err)
	}
	legacy := []map[string]any{{
		"source_uid":          "aws_wafv2_web_acl:111122223333:us-east-1:acl-1",
		"target_uid":          "aws_cloudwatch_logs_log_group:111122223333:us-east-1:/aws/waf/1",
		"relationship_type":   "LOGS_TO",
		"log_source_type":     "waf_logs",
		"log_source_types":    []string{"waf_logs"},
		"target_service_type": "aws_cloudwatch_log_group",
		"resolution_mode":     "arn_exact",
		"source_fact_ids":     []string{"fact-waf-1"},
	}}
	if err := writer.WriteUnifiedLogsToEdges(context.Background(), legacy, "scope-1", "gen-1", "reducer/unified-logs-to"); err == nil {
		t.Fatal("expected error for non-canonical aws_cloudwatch_log_group")
	}
}

func TestUnifiedLogsToWriterRetractExecutesSequentiallyPerScope(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewUnifiedLogsToWriter(executor, 0)

	if err := writer.RetractUnifiedLogsToEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/unified-logs-to"); err != nil {
		t.Fatalf("RetractUnifiedLogsToEdges error = %v", err)
	}
	if len(executor.groupCalls) != 0 {
		t.Fatalf("len(groupCalls) = %d, want 0 (retract must use sequential Execute)", len(executor.groupCalls))
	}
	if len(executor.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.calls))
	}
	cypher := executor.calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (:CloudResource)-[rel:LOGS_TO]->(:CloudResource)") ||
		!strings.Contains(cypher, "rel.evidence_source = $evidence_source") {
		t.Fatalf("unexpected retract cypher:\n%s", cypher)
	}
}
