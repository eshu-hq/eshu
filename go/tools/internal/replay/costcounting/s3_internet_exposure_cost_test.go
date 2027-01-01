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

// s3InternetExposureBudgetRelPath is the committed cost budget for the
// s3_internet_exposure_materialization scenario. Like the semantic-entity
// and documentation-edges scenarios, this projection has no committed
// cassette: generic.GenericNodePropertyWriter operates over flat
// map[string]any rows, not a CanonicalMaterialization, so the fixture rows
// live inline in this file and the budget records that explicitly instead of
// pointing at a cassette path.
var s3InternetExposureBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "s3-internet-exposure-materialization.cost-budget.json",
)

const s3InternetExposureCostEvidenceSource = "reducer/s3-internet-exposure"

func s3InternetExposureFixtureRows() []map[string]any {
	row := func(id string) map[string]any {
		return map[string]any{
			"uid":                         "cloud-resource-" + id,
			"s3_internet_exposure_state":  "exposed",
			"s3_internet_exposed":         true,
			"s3_internet_exposure_reason": "policy_public_grant",
		}
	}
	return []map[string]any{row("a"), row("b")}
}

func s3InternetExposureSpecAndProvenance() (generic.NodePropertyWriteSpec, generic.Provenance) {
	spec := generic.NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties: []string{
			"s3_internet_exposure_state",
			"s3_internet_exposed",
			"s3_internet_exposure_reason",
		},
		ProvenancePrefix: "s3_internet_exposure_",
		Phase:            "s3_internet_exposure",
	}
	prov := generic.Provenance{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		EvidenceSource:  s3InternetExposureCostEvidenceSource,
		TruthLevel:      generic.TruthLevelDerived,
		RulePack:        "s3_internet_exposure",
		RulePackVersion: "1.0.0",
	}
	return spec, prov
}

func newInstrumentedS3InternetExposureWriter(t *testing.T) (
	writer *generic.GenericNodePropertyWriter,
	exec *groupCountingExecutor,
	reader *sdkmetric.ManualReader,
) {
	t.Helper()

	inst, manualReader := newManualReaderInstruments(t)
	exec = &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: exec, Instruments: inst}
	return generic.NewGenericNodePropertyWriter(instrumented, 500), exec, manualReader
}

func TestCostBudget_S3InternetExposureMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, s3InternetExposureBudgetRelPath)
	writer, exec, reader := newInstrumentedS3InternetExposureWriter(t)
	spec, prov := s3InternetExposureSpecAndProvenance()

	if err := writer.WriteNodeProperties(context.Background(), spec, s3InternetExposureFixtureRows(), prov); err != nil {
		t.Fatalf("WriteNodeProperties() error = %v", err)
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

func TestCostBudget_S3InternetExposureMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, s3InternetExposureBudgetRelPath)
	rows := s3InternetExposureFixtureRows()
	if len(rows) < 2 {
		t.Fatalf("N+1 control needs >=2 rows to exceed the budget; fixture has %d", len(rows))
	}

	writer, _, reader := newInstrumentedS3InternetExposureWriter(t)
	spec, prov := s3InternetExposureSpecAndProvenance()
	for _, row := range rows {
		if err := writer.WriteNodeProperties(context.Background(), spec, []map[string]any{row}, prov); err != nil {
			t.Fatalf("N+1 WriteNodeProperties() error = %v", err)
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
