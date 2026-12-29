// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	finding "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/security/finding"
)

const cloudSecurityFindingBudgetRelPath = "../../../../../testdata/cassettes/replayoffline/cloud-security-finding-materialization.cost-budget.json"

const cloudSecurityFindingCostScope = "aws:000000000001:us-east-1:guardduty"

func cloudSecurityFindingCostRows() []finding.Row {
	titleA := "EC2 instance communicated with disallowed IP"
	titleB := "IAM role credentials used from unusual caller"
	category := "threat"
	lastSeen := "2026-12-08T12:00:00Z"
	return []finding.Row{
		{
			UID:           "cloud_security_finding:cost-f1",
			Provider:      "aws",
			SourceService: "guardduty",
			AccountID:     "000000000001",
			Region:        "us-east-1",
			FindingID:     "gd-cost-1",
			DedupKey:      "dk-cost-1",
			FindingType:   "UnauthorizedAccess:EC2/MaliciousIPCaller",
			SeverityLabel: "HIGH",
			SeverityRank:  secfinding.SeverityRank("HIGH"),
			RecordState:   "ACTIVE",
			Category:      &category,
			Title:         &titleA,
			LastSeenAt:    &lastSeen,
			ScopeID:       cloudSecurityFindingCostScope,
			ScopeIDs:      []string{cloudSecurityFindingCostScope},
			GenerationID:  "gen-cost",
			AffectedResourceEdges: []finding.ResourceEdge{{
				ResourceUID:  "aws:000000000001:us-east-1:aws_ec2_instance:i-cost-1",
				ResourceType: "aws_ec2_instance",
				ResourceARN:  "arn:aws:ec2:us-east-1:000000000001:instance/i-cost-1",
				ResourceID:   "i-cost-1",
			}},
		},
		{
			UID:           "cloud_security_finding:cost-f2",
			Provider:      "aws",
			SourceService: "guardduty",
			AccountID:     "000000000001",
			Region:        "us-east-1",
			FindingID:     "gd-cost-2",
			DedupKey:      "dk-cost-2",
			FindingType:   "PrivilegeEscalation:IAMUser/AnomalousBehavior",
			SeverityLabel: "CRITICAL",
			SeverityRank:  secfinding.SeverityRank("CRITICAL"),
			RecordState:   "ACTIVE",
			Category:      &category,
			Title:         &titleB,
			LastSeenAt:    &lastSeen,
			ScopeID:       cloudSecurityFindingCostScope,
			ScopeIDs:      []string{cloudSecurityFindingCostScope},
			GenerationID:  "gen-cost",
			AffectedResourceEdges: []finding.ResourceEdge{{
				ResourceUID:  "aws:000000000001:global:aws_iam_role:role-cost-2",
				ResourceType: "aws_iam_role",
				ResourceARN:  "arn:aws:iam::000000000001:role/role-cost-2",
				ResourceID:   "role-cost-2",
			}},
		},
	}
}

func newInstrumentedCloudSecurityFindingWriter(t *testing.T) (*finding.GraphWriter, *groupCountingExecutor, *sdkmetric.ManualReader) {
	t.Helper()

	inst, manualReader := newManualReaderInstruments(t)
	exec := &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: exec, Instruments: inst}
	return finding.NewGraphWriter(instrumented, echoAllExistenceReader{}, 500), exec, manualReader
}

// TestCostBudget_CloudSecurityFindingMaterialization verifies the production
// finding.GraphWriter batch dispatch bounds Cypher batch and statement counts
// for cloud_security_finding_materialization.
func TestCostBudget_CloudSecurityFindingMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, cloudSecurityFindingBudgetRelPath)
	writer, exec, reader := newInstrumentedCloudSecurityFindingWriter(t)

	if err := writer.WriteCloudSecurityFindings(
		context.Background(),
		cloudSecurityFindingCostRows(),
		cloudSecurityFindingCostScope,
		"gen-cost",
	); err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches, ok := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
	if !ok {
		t.Fatal("budget missing required key eshu_dp_neo4j_batches_executed_total")
	}
	if batches > maxBatches {
		t.Fatalf(
			"eshu_dp_neo4j_batches_executed_total = %d exceeds budget %d (scenario=%s)",
			batches, maxBatches, budget.Scenario,
		)
	}
	if batches == 0 {
		t.Fatal("eshu_dp_neo4j_batches_executed_total = 0: instrument not recording")
	}

	stmts := exec.totalStatements()
	if maxStmts, ok := budget.Budgets["statements_executed"]; ok {
		if stmts > maxStmts {
			t.Fatalf(
				"statements_executed = %d exceeds budget %d (scenario=%s)",
				stmts, maxStmts, budget.Scenario,
			)
		}
		if stmts == 0 {
			t.Fatal("statements_executed = 0: executor not recording")
		}
	}
}

// TestCostBudget_CloudSecurityFindingMaterialization_N1_ExceedsBudget is the
// mandatory negative control proving per-finding writes exceed the budget.
func TestCostBudget_CloudSecurityFindingMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, cloudSecurityFindingBudgetRelPath)
	rows := cloudSecurityFindingCostRows()
	if len(rows) < 2 {
		t.Fatalf("N+1 control needs >=2 rows, got %d", len(rows))
	}

	writer, _, reader := newInstrumentedCloudSecurityFindingWriter(t)
	for _, row := range rows {
		if err := writer.WriteCloudSecurityFindings(
			context.Background(),
			[]finding.Row{row},
			cloudSecurityFindingCostScope,
			"gen-cost",
		); err != nil {
			t.Fatalf("N+1 WriteCloudSecurityFindings() error = %v", err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches, ok := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
	if !ok {
		t.Fatal("budget has no eshu_dp_neo4j_batches_executed_total entry")
	}
	if batches <= maxBatches {
		t.Fatalf(
			"N+1 negative control: eshu_dp_neo4j_batches_executed_total = %d <= budget %d",
			batches, maxBatches,
		)
	}
}
