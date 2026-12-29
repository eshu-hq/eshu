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
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// workItemBudgetRelPath is the committed cost budget for the
// work_item_read_model projection (#12262). The store writes the
// work_items_current Postgres read model, not the graph, so this is a Tier-2
// Postgres cost scenario: the fixture items live inline.
var workItemBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "work-item-read-model.cost-budget.json",
)

const (
	workItemCostScopeID      = "jira:site-cost"
	workItemCostGenerationID = "gen-work-item-cost"
)

var workItemCostObservedAt = time.Date(2026, time.December, 14, 5, 0, 0, 0, time.UTC)

// workItemCostFixtureItems returns two Jira issues of one project, one with
// an external link to a repository.
func workItemCostFixtureItems() []pgworkitem.WorkItem {
	item := func(id, key string) pgworkitem.WorkItem {
		return pgworkitem.WorkItem{
			Fence: fenced.Fence{
				GenerationID: workItemCostGenerationID, Token: 1, ObservedAt: workItemCostObservedAt,
			},
			Key:         pgworkitem.Key{Provider: "jira", ProviderWorkItemID: id},
			WorkItemKey: key,
			FactID:      "fact-" + id,
			ProjectKey:  "COST",
			IssueType:   "Bug",
			Status:      "In Progress",
			Summary:     "Cost fixture " + key,
		}
	}
	linked := item("20001", "COST-1")
	linked.ExternalLinks = []pgworkitem.ExternalLink{{Relationship: "mentioned in", LinkedRepositoryID: "repo-cost"}}
	linked.LinkedRepositoryIDs = []string{"repo-cost"}
	return []pgworkitem.WorkItem{linked, item("20002", "COST-2")}
}

// workItemCostWrite builds one incremental write of items.
func workItemCostWrite(items []pgworkitem.WorkItem) pgworkitem.Write {
	return pgworkitem.Write{ScopeID: workItemCostScopeID, GenerationID: workItemCostGenerationID, Items: items}
}

// newInstrumentedWorkItemStore builds the PRODUCTION store over a
// postgres.InstrumentedDB (StoreName "reducer") wrapping the transactional
// fenced fake, so every statement inside the scope transaction records an
// eshu_dp_postgres_query_duration_seconds write observation.
func newInstrumentedWorkItemStore(t *testing.T) (*pgworkitem.Store, *fake.DB, *sdkmetric.ManualReader) {
	t.Helper()

	recorder := &fake.DB{}
	inst, reader := newManualReaderInstruments(t)
	database := &postgres.InstrumentedDB{Inner: recorder, Instruments: inst, StoreName: "reducer"}
	return pgworkitem.NewStore(database), recorder, reader
}

// TestCostBudget_WorkItemReadModel is the positive cost-counting gate for the
// work_item_read_model projection: one Upsert of two items stays within the
// committed write budget.
func TestCostBudget_WorkItemReadModel(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, workItemBudgetRelPath)
	store, recorder, reader := newInstrumentedWorkItemStore(t)

	result, err := store.Upsert(context.Background(), workItemCostWrite(workItemCostFixtureItems()))
	if err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}
	if result.Superseded || result.Upserted != 2 {
		t.Fatalf("Upsert() result = %+v, want 2 upserted", result)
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

// TestCostBudget_WorkItemReadModel_N1_ExceedsBudget is the negative control
// through the same production store: one Upsert per item must exceed the
// committed budget.
func TestCostBudget_WorkItemReadModel_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, workItemBudgetRelPath)
	items := workItemCostFixtureItems()
	store, _, reader := newInstrumentedWorkItemStore(t)
	for _, item := range items {
		if _, err := store.Upsert(context.Background(), workItemCostWrite([]pgworkitem.WorkItem{item})); err != nil {
			t.Fatalf("N+1 Upsert() error = %v", err)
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
	t.Logf("N+1 negative control passed: write observations = %d > budget %d (N=%d items, scenario=%s)",
		writes, maxWrites, len(items), budget.Scenario)
}
