// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu-sdk/factschema"
	runtimedeclarationv1 "github.com/eshu-hq/eshu-sdk/factschema/runtimedeclaration/v1"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

var runtimeDeclarationBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "runtime-declaration-projection.cost-budget.json",
)

type costCountingSnapshotReader struct{ envs []facts.Envelope }

func (r costCountingSnapshotReader) WithSnapshot(_ context.Context, read func(rulepack.FactReader) error) error {
	return read(r)
}

func (r costCountingSnapshotReader) ListFactsByKind(_ context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if e.ScopeID == scopeID && e.GenerationID == generationID && slices.Contains(factKinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r costCountingSnapshotReader) ListActiveFactsByKinds(_ context.Context, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if slices.Contains(factKinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

type noopCostAdmissionWriter struct{}

func (noopCostAdmissionWriter) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

func loadBundledCostPack(t *testing.T, domain reducercontract.Domain) rulepack.CompiledPack {
	t.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	for _, p := range packs {
		if p.Domain == domain {
			return p
		}
	}
	t.Fatalf("bundled pack for domain %q not found", domain)
	return rulepack.CompiledPack{}
}

func runtimeDeclarationCostFacts(t *testing.T) []facts.Envelope {
	t.Helper()
	out := []facts.Envelope{{
		FactID: "repo-1-fact", ScopeID: "scope-1", GenerationID: "gen-1",
		FactKind: "repository", SourceConfidence: facts.SourceConfidenceObserved,
		Payload: map[string]any{"repo_id": "repo-1"},
	}}
	for i, v := range []runtimedeclarationv1.Version{
		{RelativePath: ".tool-versions", OrderIndex: 0, Runtime: "node", RawSpec: "20.11.1", SourceKind: "tool_versions"},
		{RelativePath: ".tool-versions", OrderIndex: 1, Runtime: "node", RawSpec: "18.19.0", SourceKind: "tool_versions"},
		{RelativePath: ".python-version", OrderIndex: 0, Runtime: "python", RawSpec: "3.12.1", SourceKind: "python_version"},
	} {
		v.RepoID, v.ScopeDir, v.LineNumber, v.SpecKind = "repo-1", ".", 1, runtimedeclarationv1.SpecKindExact
		payload, err := factschema.EncodeRuntimeDeclarationVersion(v)
		if err != nil {
			t.Fatalf("encode runtime declaration: %v", err)
		}
		out = append(out, facts.Envelope{
			FactID:           fmt.Sprintf("rd-cost-%d", i),
			ScopeID:          "scope-1",
			GenerationID:     "gen-1",
			FactKind:         facts.RuntimeDeclarationVersionFactKind,
			SchemaVersion:    facts.RuntimeDeclarationSchemaVersionV1,
			SourceConfidence: facts.SourceConfidenceObserved,
			Payload:          payload,
		})
	}
	return out
}

type countedGroupCountingExecutor struct {
	*groupCountingExecutor
}

func (e *countedGroupCountingExecutor) ExecuteCountedWrite(ctx context.Context, stmt cypher.Statement) (int64, error) {
	if err := e.Execute(ctx, stmt); err != nil {
		return 0, err
	}
	if rows, ok := stmt.Parameters["rows"].([]map[string]any); ok {
		return int64(len(rows)), nil
	}
	return 1, nil
}

func (e *countedGroupCountingExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []cypher.Statement) ([]int64, error) {
	if err := e.ExecuteGroup(ctx, stmts); err != nil {
		return nil, err
	}
	counts := make([]int64, len(stmts))
	for i, stmt := range stmts {
		if rows, ok := stmt.Parameters["rows"].([]map[string]any); ok {
			counts[i] = int64(len(rows))
		} else {
			counts[i] = 1
		}
	}
	return counts, nil
}

func newInstrumentedRulePackWriters(t *testing.T) (*generic.GenericNodeWriter, *generic.GenericEdgeWriter, *groupCountingExecutor, *sdkmetric.ManualReader) {
	t.Helper()
	inst, reader := newManualReaderInstruments(t)
	exec := &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: &countedGroupCountingExecutor{groupCountingExecutor: exec}, Instruments: inst}
	return generic.NewGenericNodeWriter(instrumented, 500), generic.NewGenericEdgeWriter(instrumented, 500), exec, reader
}

func TestCostBudget_RuntimeDeclarationProjection(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, runtimeDeclarationBudgetRelPath)
	nodes, edges, exec, reader := newInstrumentedRulePackWriters(t)
	cp := loadBundledCostPack(t, reducercontract.DomainRuntimeDeclarationProjection)
	handler := rulepack.Handler{
		Pack:                 cp,
		Reader:               costCountingSnapshotReader{envs: runtimeDeclarationCostFacts(t)},
		Nodes:                nodes,
		Edges:                edges,
		AdmissionWriter:      noopCostAdmissionWriter{},
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-1", ScopeID: "scope-1", GenerationID: "gen-1",
		Domain: reducercontract.DomainRuntimeDeclarationProjection, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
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

func TestCostBudget_RuntimeDeclarationProjection_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, runtimeDeclarationBudgetRelPath)
	allFacts := runtimeDeclarationCostFacts(t)
	nodes, edges, _, reader := newInstrumentedRulePackWriters(t)
	cp := loadBundledCostPack(t, reducercontract.DomainRuntimeDeclarationProjection)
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
			IntentID: "intent-n1", ScopeID: "scope-1", GenerationID: "gen-1",
			Domain: reducercontract.DomainRuntimeDeclarationProjection, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("N+1 Handle() error = %v", err)
		}
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if batches, maxBatches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total"), budget.Budgets["eshu_dp_neo4j_batches_executed_total"]; batches <= maxBatches {
		t.Fatalf("N+1 negative control: batches = %d did NOT exceed budget %d", batches, maxBatches)
	}
}
