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

// rdsPostureBudgetRelPath is the committed cost budget for the
// rds_posture_materialization scenario. Like the semantic-entity and
// documentation-edges scenarios, this projection has no committed cassette:
// generic.GenericNodePropertyWriter operates over flat map[string]any rows,
// not a CanonicalMaterialization, so the fixture rows live inline in this
// file and the budget records that explicitly instead of pointing at a
// cassette path.
var rdsPostureBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "rds-posture-materialization.cost-budget.json",
)

const rdsPostureCostEvidenceSource = "reducer/rds-posture"

func rdsPostureFixtureRows() []map[string]any {
	row := func(id string) map[string]any {
		return map[string]any{
			"uid":                       "rds-" + id,
			"rds_identifier":            "orders-" + id,
			"rds_engine":                "postgres",
			"rds_publicly_accessible":   false,
			"rds_public_exposure_state": "not_public_endpoint",
			"rds_storage_encrypted":     true,
			"rds_kms_key_id":            "arn:aws:kms:us-east-1:111111111111:key/db",
			"rds_iam_database_authentication_enabled": true,
			"rds_multi_az":                            true,
			"rds_deletion_protection":                 true,
			"rds_backup_retention_period":             int64(7),
			"rds_performance_insights_enabled":        true,
			"rds_performance_insights_retention_days": int64(31),
			"rds_performance_insights_kms_key_id":     "arn:aws:kms:us-east-1:111111111111:key/pi",
			"rds_ca_certificate_identifier":           "rds-ca-rsa2048-g1",
			"rds_parameter_groups":                    "orders-params-" + id,
			"rds_option_groups":                       "orders-options-" + id,
			"rds_security_parameters":                 "rds.force_ssl=1",
		}
	}
	return []map[string]any{row("a"), row("b")}
}

func rdsPostureSpecAndProvenance() (generic.NodePropertyWriteSpec, generic.Provenance) {
	spec := generic.NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties: []string{
			"rds_identifier",
			"rds_engine",
			"rds_publicly_accessible",
			"rds_public_exposure_state",
			"rds_storage_encrypted",
			"rds_kms_key_id",
			"rds_iam_database_authentication_enabled",
			"rds_multi_az",
			"rds_deletion_protection",
			"rds_backup_retention_period",
			"rds_performance_insights_enabled",
			"rds_performance_insights_retention_days",
			"rds_performance_insights_kms_key_id",
			"rds_ca_certificate_identifier",
			"rds_parameter_groups",
			"rds_option_groups",
			"rds_security_parameters",
		},
		ProvenancePrefix: "rds_posture_",
		Phase:            "rds_posture",
	}
	prov := generic.Provenance{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		EvidenceSource:  rdsPostureCostEvidenceSource,
		TruthLevel:      generic.TruthLevelDerived,
		RulePack:        "rds_posture",
		RulePackVersion: "1.0.0",
	}
	return spec, prov
}

func newInstrumentedRDSPostureWriter(t *testing.T) (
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

func TestCostBudget_RDSPostureMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, rdsPostureBudgetRelPath)
	writer, exec, reader := newInstrumentedRDSPostureWriter(t)
	spec, prov := rdsPostureSpecAndProvenance()

	if err := writer.WriteNodeProperties(context.Background(), spec, rdsPostureFixtureRows(), prov); err != nil {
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

func TestCostBudget_RDSPostureMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, rdsPostureBudgetRelPath)
	rows := rdsPostureFixtureRows()
	if len(rows) < 2 {
		t.Fatalf("N+1 control needs >=2 rows to exceed the budget; fixture has %d", len(rows))
	}

	writer, _, reader := newInstrumentedRDSPostureWriter(t)
	spec, prov := rdsPostureSpecAndProvenance()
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
