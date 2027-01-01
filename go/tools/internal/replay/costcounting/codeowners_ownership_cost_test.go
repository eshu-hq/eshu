// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"path/filepath"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

var codeownersOwnershipBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "codeowners-ownership.cost-budget.json",
)

func codeownersOwnershipCostFacts() []facts.Envelope {
	return []facts.Envelope{
		{
			FactID: "repo-1-fact", ScopeID: "scope-1", GenerationID: "gen-1",
			FactKind: "repository", SourceConfidence: facts.SourceConfidenceObserved,
			Payload: map[string]any{"repo_id": "repo-1"},
		},
		{
			FactID: "co-cost-0", ScopeID: "scope-1", GenerationID: "gen-1",
			FactKind: "codeowners.ownership", SourceConfidence: facts.SourceConfidenceObserved,
			Payload: map[string]any{
				"repo_id": "repo-1", "source_path": ".github/CODEOWNERS",
				"pattern": "*.go", "order_index": 0, "owners": []any{"@eshu-hq/platform"},
			},
		},
		{
			FactID: "co-cost-1", ScopeID: "scope-1", GenerationID: "gen-1",
			FactKind: "codeowners.ownership", SourceConfidence: facts.SourceConfidenceObserved,
			Payload: map[string]any{
				"repo_id": "repo-1", "source_path": ".github/CODEOWNERS",
				"pattern": "/docs/", "order_index": 1, "owners": []any{"@eshu-hq/docs"},
			},
		},
	}
}

func TestCostBudget_CodeownersOwnership(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, codeownersOwnershipBudgetRelPath)
	nodes, edges, exec, reader := newInstrumentedRulePackWriters(t)
	cp := loadBundledCostPack(t, reducercontract.DomainCodeownersOwnership)
	handler := rulepack.Handler{
		Pack:                 cp,
		Reader:               costCountingSnapshotReader{envs: codeownersOwnershipCostFacts()},
		Nodes:                nodes,
		Edges:                edges,
		AdmissionWriter:      noopCostAdmissionWriter{},
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-co-1", ScopeID: "scope-1", GenerationID: "gen-1",
		Domain: reducercontract.DomainCodeownersOwnership, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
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
	if batches == 0 {
		t.Fatal("eshu_dp_neo4j_batches_executed_total = 0: instrument not recording (false green guard)")
	}
	if batches > maxBatches {
		t.Fatalf("eshu_dp_neo4j_batches_executed_total = %d exceeds budget %d (scenario=%s)", batches, maxBatches, budget.Scenario)
	}
	if stmts, maxStmts := exec.totalStatements(), budget.Budgets["statements_executed"]; stmts == 0 || stmts > maxStmts {
		t.Fatalf("statements_executed = %d, want 1..%d (scenario=%s)", stmts, maxStmts, budget.Scenario)
	}
}

func TestCostBudget_CodeownersOwnership_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, codeownersOwnershipBudgetRelPath)
	allFacts := codeownersOwnershipCostFacts()
	nodes, edges, _, reader := newInstrumentedRulePackWriters(t)
	cp := loadBundledCostPack(t, reducercontract.DomainCodeownersOwnership)
	for _, fact := range allFacts[1:] {
		handler := rulepack.Handler{
			Pack:                 cp,
			Reader:               costCountingSnapshotReader{envs: []facts.Envelope{allFacts[0], fact}},
			Nodes:                nodes,
			Edges:                edges,
			AdmissionWriter:      noopCostAdmissionWriter{},
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-co-n1", ScopeID: "scope-1", GenerationID: "gen-1",
			Domain: reducercontract.DomainCodeownersOwnership, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("N+1 Handle() error = %v", err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
	if batches <= maxBatches {
		t.Fatalf("N+1 negative control: batches = %d did NOT exceed budget %d", batches, maxBatches)
	}
}
