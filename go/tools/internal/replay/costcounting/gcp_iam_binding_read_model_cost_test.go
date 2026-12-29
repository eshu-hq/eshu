// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced/fake"
	pggcpiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

// gcpIAMBindingBudgetRelPath is the committed cost budget for the
// gcp_iam_binding_read_model projection (#12262). The store writes the
// gcp_iam_bindings_current Postgres read model, not the graph, so this is a
// Tier-2 Postgres cost scenario: the fixture bindings live inline.
var gcpIAMBindingBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "gcp-iam-binding-read-model.cost-budget.json",
)

const (
	gcpIAMBindingCostScopeID      = "gcp-project:proj-cost"
	gcpIAMBindingCostGenerationID = "gen-gcp-iam-binding-cost"
)

var gcpIAMBindingCostObservedAt = time.Date(2026, time.December, 14, 4, 0, 0, 0, time.UTC)

// gcpIAMBindingCostFixtureBindings returns two bindings on distinct roles of
// one bucket, each with one fingerprinted service-account member.
func gcpIAMBindingCostFixtureBindings() []pggcpiam.Binding {
	binding := func(role, fingerprint string) pggcpiam.Binding {
		const resource = "//storage.googleapis.com/projects/_/buckets/cost"
		const assetType = "storage.googleapis.com/Bucket"
		return pggcpiam.Binding{
			Fence: fenced.Fence{
				GenerationID: gcpIAMBindingCostGenerationID, Token: 1, ObservedAt: gcpIAMBindingCostObservedAt,
			},
			BindingKey:       pggcpiam.KeyFor(resource, assetType, role, ""),
			FactID:           "fact-" + role,
			FullResourceName: resource,
			AssetType:        assetType,
			ProjectID:        "proj-cost",
			Role:             role,
			Members:          []pggcpiam.Member{{MemberClass: "serviceAccount", MemberFingerprint: fingerprint}},
			MemberPrincipals: []string{"serviceAccount:ci@proj-cost.iam.gserviceaccount.com"},
		}
	}
	return []pggcpiam.Binding{
		binding("roles/storage.admin", "fp-admin"),
		binding("roles/storage.objectViewer", "fp-viewer"),
	}
}

// gcpIAMBindingCostWrite builds one complete-snapshot write of bindings.
func gcpIAMBindingCostWrite(bindings []pggcpiam.Binding) pggcpiam.Write {
	return pggcpiam.Write{
		ScopeID:      gcpIAMBindingCostScopeID,
		GenerationID: gcpIAMBindingCostGenerationID,
		Bindings:     bindings,
		Snapshot: &fenced.Fence{
			GenerationID: gcpIAMBindingCostGenerationID, Token: 1, ObservedAt: gcpIAMBindingCostObservedAt,
		},
	}
}

// newInstrumentedGCPIAMBindingStore builds the PRODUCTION store over a
// postgres.InstrumentedDB (StoreName "reducer") wrapping the transactional
// fenced fake, so every statement inside the scope transaction records an
// eshu_dp_postgres_query_duration_seconds write observation.
func newInstrumentedGCPIAMBindingStore(t *testing.T) (*pggcpiam.Store, *fake.DB, *sdkmetric.ManualReader) {
	t.Helper()

	recorder := &fake.DB{}
	inst, reader := newManualReaderInstruments(t)
	database := &postgres.InstrumentedDB{Inner: recorder, Instruments: inst, StoreName: "reducer"}
	return pggcpiam.NewStore(database), recorder, reader
}

// TestCostBudget_GCPIAMBindingReadModel is the positive cost-counting gate
// for the gcp_iam_binding_read_model projection: one complete-snapshot
// Replace of two bindings stays within the committed write budget.
func TestCostBudget_GCPIAMBindingReadModel(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, gcpIAMBindingBudgetRelPath)
	store, recorder, reader := newInstrumentedGCPIAMBindingStore(t)

	result, err := store.Replace(context.Background(), gcpIAMBindingCostWrite(gcpIAMBindingCostFixtureBindings()))
	if err != nil {
		t.Fatalf("Replace() error = %v", err)
	}
	if result.Superseded || result.Upserted != 2 {
		t.Fatalf("Replace() result = %+v, want 2 upserted", result)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	writes := collectAttributedHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds", "operation", "write")
	maxWrites := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")
	if writes > maxWrites {
		t.Fatalf("eshu_dp_postgres_query_duration_seconds write observations = %d exceeds budget %d (scenario=%s): algorithmic regression detected",
			writes, maxWrites, budget.Scenario)
	}
	if writes == 0 {
		t.Fatal("eshu_dp_postgres_query_duration_seconds write observations = 0: instrument not recording (false green guard)")
	}
	execs := int64(len(recorder.Statements))
	if maxExecs, ok := budget.Budgets["statements_executed"]; ok {
		if execs > maxExecs {
			t.Fatalf("statements_executed = %d exceeds budget %d (scenario=%s)", execs, maxExecs, budget.Scenario)
		}
		if execs == 0 {
			t.Fatal("statements_executed = 0: fake not recording (false green guard)")
		}
	}
	t.Logf("scenario=%s eshu_dp_postgres_query_duration_seconds_writes=%d (budget=%d) statements_executed=%d (budget=%d)",
		budget.Scenario, writes, maxWrites, execs, budget.Budgets["statements_executed"])
}

// TestCostBudget_GCPIAMBindingReadModel_N1_ExceedsBudget is the negative
// control through the same production store: one Replace per binding must
// exceed the committed budget.
func TestCostBudget_GCPIAMBindingReadModel_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, gcpIAMBindingBudgetRelPath)
	bindings := gcpIAMBindingCostFixtureBindings()
	store, _, reader := newInstrumentedGCPIAMBindingStore(t)
	for _, binding := range bindings {
		write := gcpIAMBindingCostWrite([]pggcpiam.Binding{binding})
		write.Snapshot = nil
		if _, err := store.Replace(context.Background(), write); err != nil {
			t.Fatalf("N+1 Replace() error = %v", err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	writes := collectAttributedHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds", "operation", "write")
	maxWrites := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")
	if writes <= maxWrites {
		t.Fatalf("N+1 negative control: write observations = %d did NOT exceed budget %d; tighten the budget or increase the fanout",
			writes, maxWrites)
	}
	t.Logf("N+1 negative control passed: write observations = %d > budget %d (N=%d bindings, scenario=%s)",
		writes, maxWrites, len(bindings), budget.Scenario)
}
