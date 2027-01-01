// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"path/filepath"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

var s3ExternalPrincipalGrantBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "s3-external-principal-grant-materialization.cost-budget.json",
)

const s3ExternalPrincipalGrantCostEvidenceSource = "reducer/s3-external-principal-grant"

type grantFixture struct {
	nodeRows []map[string]any
	edgeRows []map[string]any
}

func s3ExternalPrincipalGrantFixtureRows() grantFixture {
	nodeRow := func(id string) map[string]any {
		return map[string]any{
			"uid":                  "principal-" + id,
			"id":                   "principal-" + id,
			"principal_kind":       "aws_account",
			"principal_value":      "999988887770",
			"principal_account_id": "999988887770",
			"principal_partition":  "aws",
		}
	}
	edgeRow := func(id string) map[string]any {
		return map[string]any{
			"source_uid":           "bucket-" + id,
			"target_uid":           "principal-" + id,
			"grant_outcome":        "cross_account",
			"is_public":            "false",
			"is_cross_account":     "true",
			"is_service_principal": "false",
			"resolution_mode":      "bucket_name",
		}
	}
	return grantFixture{
		nodeRows: []map[string]any{nodeRow("a"), nodeRow("b")},
		edgeRows: []map[string]any{edgeRow("a"), edgeRow("b")},
	}
}

func s3ExternalPrincipalGrantSpecs() (generic.NodeWriteSpec, generic.EdgeWriteSpec, generic.Provenance) {
	nodeSpec := generic.NodeWriteSpec{
		Label:                "ExternalPrincipal",
		IdentityKeys:         []string{"uid"},
		Properties:           []string{"id", "principal_account_id", "principal_kind", "principal_partition", "principal_service", "principal_value"},
		PreserveForeignOwner: true,
	}
	edgeSpec := generic.EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "ExternalPrincipal",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           "GRANTS_ACCESS_TO",
		Properties:         []string{"grant_outcome", "is_cross_account", "is_public", "is_service_principal", "resolution_mode"},
	}
	prov := generic.Provenance{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		EvidenceSource:  s3ExternalPrincipalGrantCostEvidenceSource,
		TruthLevel:      generic.TruthLevelDerived,
		RulePack:        "s3_external_principal_grant",
		RulePackVersion: "1.0.0",
	}
	return nodeSpec, edgeSpec, prov
}

func newInstrumentedS3ExternalPrincipalGrantWriters(t *testing.T) (
	nodes *generic.GenericNodeWriter,
	edges *generic.GenericEdgeWriter,
	exec *groupCountingExecutor,
	reader *sdkmetric.ManualReader,
) {
	t.Helper()

	inst, manualReader := newManualReaderInstruments(t)
	exec = &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: exec, Instruments: inst}
	return generic.NewGenericNodeWriter(instrumented, 500), generic.NewGenericEdgeWriter(instrumented, 500), exec, manualReader
}

func TestCostBudget_S3ExternalPrincipalGrantMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, s3ExternalPrincipalGrantBudgetRelPath)
	nodes, edges, exec, reader := newInstrumentedS3ExternalPrincipalGrantWriters(t)
	fixture := s3ExternalPrincipalGrantFixtureRows()
	nodeSpec, edgeSpec, prov := s3ExternalPrincipalGrantSpecs()

	if err := nodes.WriteNodes(context.Background(), nodeSpec, fixture.nodeRows, prov); err != nil {
		t.Fatalf("WriteNodes() error = %v", err)
	}
	if err := edges.WriteEdges(context.Background(), edgeSpec, fixture.edgeRows, prov); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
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
		t.Fatalf("eshu_dp_neo4j_batches_executed_total = %d exceeds budget %d (scenario=%s)", batches, maxBatches, budget.Scenario)
	}
	if batches == 0 {
		t.Fatal("eshu_dp_neo4j_batches_executed_total = 0: instrument not recording")
	}

	stmts := exec.totalStatements()
	if maxStmts, ok := budget.Budgets["statements_executed"]; ok {
		if stmts > maxStmts {
			t.Fatalf("statements_executed = %d exceeds budget %d (scenario=%s)", stmts, maxStmts, budget.Scenario)
		}
		if stmts == 0 {
			t.Fatal("statements_executed = 0: executor not recording")
		}
	}
}

func TestCostBudget_S3ExternalPrincipalGrantMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, s3ExternalPrincipalGrantBudgetRelPath)
	fixture := s3ExternalPrincipalGrantFixtureRows()
	nodeSpec, edgeSpec, prov := s3ExternalPrincipalGrantSpecs()
	nodes, edges, _, reader := newInstrumentedS3ExternalPrincipalGrantWriters(t)

	for i := range fixture.nodeRows {
		if err := nodes.WriteNodes(context.Background(), nodeSpec, []map[string]any{fixture.nodeRows[i]}, prov); err != nil {
			t.Fatalf("N+1 WriteNodes() error = %v", err)
		}
		if err := edges.WriteEdges(context.Background(), edgeSpec, []map[string]any{fixture.edgeRows[i]}, prov); err != nil {
			t.Fatalf("N+1 WriteEdges() error = %v", err)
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
		t.Fatalf("N+1 negative control: eshu_dp_neo4j_batches_executed_total = %d did NOT exceed budget %d", batches, maxBatches)
	}
}
