// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphadapter_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	codeevidencewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	incidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	provenancewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/provenance"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	cyphercypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"
)

// captureExecutor records every statement the adapter's real writers
// execute, so tests assert the evidence sources and anchors the
// production retract Cypher actually binds.
type captureExecutor struct {
	stmts []sourcecypher.Statement
	err   error
}

func (e *captureExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.stmts = append(e.stmts, stmt)
	return e.err
}

func (e *captureExecutor) evidenceSources() []string {
	var out []string
	for _, stmt := range e.stmts {
		if src, ok := stmt.Parameters["evidence_source"].(string); ok {
			out = append(out, src)
		}
		// The rationale retract binds its widened source list.
		switch srcs := stmt.Parameters["evidence_sources"].(type) {
		case []string:
			out = append(out, srcs...)
		case []any:
			for _, src := range srcs {
				if s, ok := src.(string); ok {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

type fakeReader struct {
	rows   []map[string]any
	byQ    map[string][]map[string]any
	errByQ map[string]error
	err    error
	calls  []string
}

func (r *fakeReader) Run(_ context.Context, query string, _ map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, query)
	if r.err != nil {
		return nil, r.err
	}
	if err, ok := r.errByQ[query]; ok {
		return nil, err
	}
	if rows, ok := r.byQ[query]; ok {
		return rows, nil
	}
	return r.rows, nil
}

var _ readport.GraphQuery = (*fakeReader)(nil)

func (r *fakeReader) RunSingle(ctx context.Context, query string, params map[string]any) (map[string]any, error) {
	rows, err := r.Run(ctx, query, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

type fakeSemantic struct {
	writes []semantic.EntityWrite
	err    error
}

func (f *fakeSemantic) WriteSemanticEntities(_ context.Context, write semantic.EntityWrite) (semantic.EntityWriteResult, error) {
	f.writes = append(f.writes, write)
	return semantic.EntityWriteResult{}, f.err
}

type fakeLedger struct {
	uids []string
	err  error
}

func (f fakeLedger) ListNodeUIDsForScopes(context.Context, string, []string) ([]string, error) {
	return f.uids, f.err
}

type fakeCypherExec struct {
	calls int
	err   error
}

func (f *fakeCypherExec) Execute(_ context.Context, _ contractwrite.Statement) error {
	f.calls++
	return f.err
}

func testDeps(exec *captureExecutor) graphadapter.Deps {
	return graphadapter.Deps{
		EdgeWriter:      edgewriter.NewEdgeWriter(exec, 0),
		Executor:        exec,
		SharedEvidence:  "finalization/workloads",
		TaintWriter:     codeevidencewriter.NewCodeTaintEvidenceWriter(exec, 0),
		GenericNode:     generic.NewGenericNodeWriterWithDialect(exec, 0, search.Off),
		GenericEdge:     generic.NewGenericEdgeWriter(exec, 0),
		IncidentRouting: incidentwriter.NewIncidentRoutingEvidenceWriter(exec, 0),
		Provenance:      provenancewriter.NewProvenanceEdgeWriter(exec, 0),
	}
}

func TestSharedProjectionEvidenceSource(t *testing.T) {
	t.Parallel()
	if got := graphadapter.SharedProjectionEvidenceSource(worker.RunnerConfig{}); got != worker.DefaultEvidenceSource {
		t.Fatalf("empty cfg = %q, want %q", got, worker.DefaultEvidenceSource)
	}
	if got := graphadapter.SharedProjectionEvidenceSource(worker.RunnerConfig{EvidenceSource: "custom/source"}); got != "custom/source" {
		t.Fatalf("custom cfg = %q, want custom/source", got)
	}
}

func TestAdapterRetractDomainEvidence(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		reducercontract.DomainRepoDependency: {
			"resolver/cross-repo",
			"projection/code-imports",
			"projection/package-consumption",
			"projection/manifest-dependencies",
			"finalization/workloads",
		},
		reducercontract.DomainWorkloadDependency:       {"finalization/workloads"},
		reducercontract.DomainCodeCalls:                {"parser/code-calls", "reducer/code-call-refresh", "parser/python-metaclass"},
		reducercontract.DomainSQLRelationships:         {"finalization/workloads"},
		reducercontract.DomainShellExec:                {"finalization/workloads"},
		reducercontract.DomainInheritanceEdges:         {"reducer/inheritance"},
		reducercontract.DomainDocumentationEdges:       {"reducer/documentation", "finalization/workloads"},
		reducercontract.DomainRationaleEdges:           {"reducer/rationale", "finalization/workloads"},
		reducercontract.DomainDeployableUnitEdges:      {"reducer/deployable-unit-correlation"},
		reducercontract.DomainHandlesRoute:             {"finalization/workloads"},
		reducercontract.DomainRunsIn:                   {"finalization/workloads"},
		reducercontract.DomainInvokesCloudAction:       {"finalization/workloads"},
		reducercontract.DomainCodeownersOwnershipEdges: {"reducer/codeowners", "finalization/workloads"},
		reducercontract.DomainSubmodulePinEdges:        {"reducer/submodule", "finalization/workloads"},
	}
	for domain, wantSources := range cases {
		exec := &captureExecutor{}
		deps := testDeps(exec)
		adapter := graphadapter.New(deps)
		if err := adapter.RetractDomain(context.Background(), domain, "repo-1", []string{"scope-1"}); err != nil {
			t.Errorf("%s: RetractDomain: %v", domain, err)
			continue
		}
		got := exec.evidenceSources()
		for _, want := range wantSources {
			found := false
			for _, src := range got {
				if src == want {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: evidence sources %v missing %q", domain, got, want)
			}
		}
		if len(exec.stmts) == 0 {
			t.Errorf("%s: no statements executed", domain)
		}
	}
	// Unknown domains and a missing writer fail loud.
	if err := graphadapter.New(testDeps(&captureExecutor{})).RetractDomain(context.Background(), "no_such_domain", "repo-1", nil); err == nil {
		t.Fatal("unknown domain accepted")
	}
	if err := graphadapter.New(graphadapter.Deps{}).RetractDomain(context.Background(), reducercontract.DomainRunsIn, "repo-1", nil); err == nil {
		t.Fatal("unwired edge writer accepted")
	}
	boom := errors.New("bolt closed")
	exec := &captureExecutor{err: boom}
	if err := graphadapter.New(testDeps(exec)).RetractDomain(context.Background(), reducercontract.DomainRunsIn, "repo-1", nil); !errors.Is(err, boom) {
		t.Fatalf("executor error = %v, want wrapped boom", err)
	}
}

func TestAdapterRetractDedicated(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Semantic: retract-all shape carries only the repo id.
	sem := &fakeSemantic{}
	adapter := graphadapter.New(graphadapter.Deps{SemanticWriter: sem})
	if err := adapter.RetractDedicated(ctx, retirementrunner.StepSemanticEntity, "repo-1", nil); err != nil {
		t.Fatalf("semantic retract: %v", err)
	}
	if len(sem.writes) != 1 || fmt.Sprint(sem.writes[0].RepoIDs) != "[repo-1]" || sem.writes[0].Rows != nil || sem.writes[0].SkipRetract {
		t.Fatalf("semantic writes = %+v, want one retract-all for repo-1", sem.writes)
	}
	// Taint: ledger UIDs flow into the writer; either half missing fails
	// loud; ledger errors surface before any graph write.
	exec := &captureExecutor{}
	deps := testDeps(exec)
	if err := graphadapter.New(deps).RetractDedicated(ctx, retirementrunner.StepCodeTaintEvidence, "repo-1", []string{"scope-1"}); err == nil {
		t.Fatal("taint retract without ledger accepted")
	}
	if err := graphadapter.New(graphadapter.Deps{TaintLedger: fakeLedger{uids: []string{"uid-1"}}}).RetractDedicated(ctx, retirementrunner.StepCodeTaintEvidence, "repo-1", []string{"scope-1"}); err == nil {
		t.Fatal("taint retract without writer accepted")
	}
	deps.TaintLedger = fakeLedger{uids: []string{"uid-1"}}
	if err := graphadapter.New(deps).RetractDedicated(ctx, retirementrunner.StepCodeTaintEvidence, "repo-1", []string{"scope-1"}); err != nil {
		t.Fatalf("taint retract: %v", err)
	}
	if len(exec.stmts) == 0 {
		t.Fatal("taint retract executed nothing")
	}
	boom := errors.New("ledger down")
	deps.TaintLedger = fakeLedger{err: boom}
	if err := graphadapter.New(deps).RetractDedicated(ctx, retirementrunner.StepCodeTaintEvidence, "repo-1", []string{"scope-1"}); !errors.Is(err, boom) {
		t.Fatalf("ledger error = %v", err)
	}
	// Runtime declaration, incident routing, provenance: statements run.
	for _, step := range []string{
		retirementrunner.StepRuntimeDeclaration, retirementrunner.StepIncidentRouting,
		retirementrunner.StepProvenanceBuiltFrom,
	} {
		exec := &captureExecutor{}
		if err := graphadapter.New(testDeps(exec)).RetractDedicated(ctx, step, "repo-1", []string{"scope-1"}); err != nil {
			t.Errorf("%s: %v", step, err)
		}
		if len(exec.stmts) == 0 {
			t.Errorf("%s: executed nothing", step)
		}
	}
	// Incident routing binds the incident-routing evidence source.
	exec = &captureExecutor{}
	if err := graphadapter.New(testDeps(exec)).RetractDedicated(ctx, retirementrunner.StepIncidentRouting, "repo-1", []string{"scope-1"}); err != nil {
		t.Fatalf("incident retract: %v", err)
	}
	if got := fmt.Sprint(exec.evidenceSources()); !strings.Contains(got, "reducer/incident-routing") {
		t.Fatalf("incident evidence = %s", got)
	}
	// Provenance runs both BUILT_FROM owners per scope (2 scopes = 4+).
	exec = &captureExecutor{}
	if err := graphadapter.New(testDeps(exec)).RetractDedicated(ctx, retirementrunner.StepProvenanceBuiltFrom, "repo-1", []string{"scope-1", "scope-2"}); err != nil {
		t.Fatalf("provenance retract: %v", err)
	}
	if len(exec.stmts) < 4 {
		t.Fatalf("provenance statements = %d, want both sources per scope", len(exec.stmts))
	}
	// Platform infra goes through the materializer's CypherExecutor.
	platformExec := &fakeCypherExec{}
	adapter = graphadapter.New(graphadapter.Deps{
		Platform: cloud.NewInfrastructurePlatformMaterializer(platformExec),
	})
	if err := adapter.RetractDedicated(ctx, retirementrunner.StepPlatformInfra, "repo-1", nil); err != nil {
		t.Fatalf("platform retract: %v", err)
	}
	if platformExec.calls == 0 {
		t.Fatal("platform retract executed nothing")
	}
	// Unwired and unknown steps fail loud; writer errors keep the cause.
	if err := graphadapter.New(graphadapter.Deps{}).RetractDedicated(ctx, retirementrunner.StepSemanticEntity, "repo-1", nil); err == nil {
		t.Fatal("unwired semantic accepted")
	}
	if err := adapter.RetractDedicated(ctx, "no_such_step", "repo-1", nil); err == nil {
		t.Fatal("unknown dedicated step accepted")
	}
	sem.err = boom
	adapter = graphadapter.New(graphadapter.Deps{SemanticWriter: sem})
	if err := adapter.RetractDedicated(ctx, retirementrunner.StepSemanticEntity, "repo-1", nil); !errors.Is(err, boom) {
		t.Fatalf("semantic error = %v", err)
	}
}

func TestAdapterStatementsExecuteAndCensus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	exec := &captureExecutor{}
	deps := testDeps(exec)
	adapter := graphadapter.New(deps)
	in := retirementrunner.GraphStepInputs{
		RepoID: "repo-1", RetirementID: "rr_1", RepoRoot: "/repo/one",
		NestedRoots: []string{"/repo/one/nested"}, ScopeIDs: []string{"scope-1"},
	}
	for _, step := range []string{
		retirementrunner.StepG5Canonical, retirementrunner.StepG5File, retirementrunner.StepG5Workload,
		retirementrunner.StepG5ScopeNodes, retirementrunner.StepG5Parameter, retirementrunner.StepG5RepoOutgoingEdges, retirementrunner.StepG6Demote,
	} {
		stmts, err := adapter.StatementsFor(step, in)
		if err != nil || len(stmts) == 0 {
			t.Fatalf("%s: stmts=%d err=%v", step, len(stmts), err)
		}
		for _, stmt := range stmts {
			if stmt.Name != step || stmt.Cypher == "" || stmt.Operation != string(sourcecypher.OperationCanonicalRetract) {
				t.Fatalf("%s: converted statement = %+v", step, stmt)
			}
			if err := adapter.Execute(ctx, stmt); err != nil {
				t.Fatalf("%s execute: %v", step, err)
			}
		}
	}
	if _, err := adapter.StatementsFor("no_such_step", in); err == nil {
		t.Fatal("unknown statement step accepted")
	}
	if _, err := adapter.StatementsFor(retirementrunner.StepG5File, retirementrunner.GraphStepInputs{}); err == nil {
		t.Fatal("empty repo id accepted by G5f builder")
	}
	if err := graphadapter.New(graphadapter.Deps{}).Execute(ctx, retirementrunner.GraphStatement{}); err == nil {
		t.Fatal("unwired executor accepted")
	}
	execBoom := errors.New("bolt write failed")
	if err := graphadapter.New(testDeps(&captureExecutor{err: execBoom})).Execute(ctx, retirementrunner.GraphStatement{Name: retirementrunner.StepG5File, Cypher: "MATCH (n) RETURN n"}); !errors.Is(err, execBoom) {
		t.Fatalf("Execute error = %v, want wrapped execBoom", err)
	}
	// Census arms carry names; QueryCount parses integer shapes and
	// refuses anything else.
	arms, err := adapter.CensusArms(in, true)
	if err != nil || len(arms) == 0 {
		t.Fatalf("CensusArms = %d, %v", len(arms), err)
	}
	names := map[string]bool{}
	for _, arm := range arms {
		names[arm.Name] = true
	}
	for _, want := range []string{"file_residue", "parameter_residue", "repository_outgoing_edges"} {
		if !names[want] {
			t.Fatalf("census arms %v missing %s", names, want)
		}
	}
	if _, err := adapter.CensusArms(retirementrunner.GraphStepInputs{}, false); err == nil {
		t.Fatal("empty census inputs accepted")
	}
	reader := &fakeReader{}
	deps.Reader = reader
	adapter = graphadapter.New(deps)
	for raw, want := range map[any]int64{int64(7): 7, int(3): 3, float64(2): 2} {
		reader.rows = []map[string]any{{"count": raw}}
		got, err := adapter.QueryCount(ctx, retirementrunner.GraphStatement{Name: "file_residue"})
		if err != nil || got != want {
			t.Fatalf("QueryCount(%T) = %d, %v; want %d", raw, got, err, want)
		}
	}
	reader.rows = []map[string]any{{"count": "seven"}}
	if _, err := adapter.QueryCount(ctx, retirementrunner.GraphStatement{Name: "x"}); err == nil {
		t.Fatal("string count accepted")
	}
	reader.rows = nil
	if _, err := adapter.QueryCount(ctx, retirementrunner.GraphStatement{Name: "x"}); err == nil {
		t.Fatal("empty count rows accepted")
	}
	if _, err := graphadapter.New(graphadapter.Deps{}).QueryCount(ctx, retirementrunner.GraphStatement{}); err == nil {
		t.Fatal("unwired reader accepted for QueryCount")
	}
	countBoom := errors.New("count read down")
	reader.err = countBoom
	if _, err := adapter.QueryCount(ctx, retirementrunner.GraphStatement{Name: "file_residue"}); !errors.Is(err, countBoom) {
		t.Fatalf("QueryCount read error = %v, want wrapped countBoom", err)
	}
	reader.err = nil
	// RootReads parses shared repo ids and nested paths, skipping junk.
	sharedQ, _ := cyphercypherretirement.RetirementSharedRootQuery("repo-1", "/repo/one")
	nestedQ, _, _ := cyphercypherretirement.RetirementNestedRootsQuery("repo-1", "/repo/one")
	reader.byQ = map[string][]map[string]any{
		sharedQ: {{"repo_id": "repo-live"}, {"repo_id": ""}, {"other": 1}},
		nestedQ: {{"path": "/repo/one/nested"}, {"path": ""}},
	}
	shared, nested, err := adapter.RootReads(ctx, "repo-1", "/repo/one")
	if err != nil || fmt.Sprint(shared) != "[repo-live]" || fmt.Sprint(nested) != "[/repo/one/nested]" {
		t.Fatalf("RootReads = %v %v %v", shared, nested, err)
	}
	if _, _, err := adapter.RootReads(ctx, "repo-1", ""); err == nil {
		t.Fatal("blank root accepted by nested-roots query")
	}
	nestedBoom := errors.New("nested read down")
	reader.errByQ = map[string]error{nestedQ: nestedBoom}
	if _, _, err := adapter.RootReads(ctx, "repo-1", "/repo/one"); !errors.Is(err, nestedBoom) {
		t.Fatalf("nested root read error = %v, want wrapped nestedBoom", err)
	}
	reader.errByQ = nil
	boom := errors.New("read down")
	reader.err = boom
	if _, _, err := adapter.RootReads(ctx, "repo-1", "/repo/one"); !errors.Is(err, boom) {
		t.Fatalf("root read error = %v", err)
	}
	if _, _, err := graphadapter.New(graphadapter.Deps{}).RootReads(ctx, "repo-1", "/repo/one"); err == nil {
		t.Fatal("unwired reader accepted for RootReads")
	}
}

func TestDepsReaderBindsReadportGraphQuery(t *testing.T) {
	t.Parallel()

	fake := &fakeReader{rows: []map[string]any{{"count": int64(4)}}}
	var reader readport.GraphQuery = fake
	adapter := graphadapter.New(graphadapter.Deps{Reader: reader})
	got, err := adapter.QueryCount(context.Background(), retirementrunner.GraphStatement{
		Name:   "file_residue",
		Cypher: "MATCH (f:File) RETURN count(f) AS count",
	})
	if err != nil {
		t.Fatalf("QueryCount() error = %v", err)
	}
	if got != 4 {
		t.Fatalf("QueryCount() = %d, want 4", got)
	}
	if len(fake.calls) != 1 || fake.calls[0] != "MATCH (f:File) RETURN count(f) AS count" {
		t.Fatalf("reader calls = %v, want census Cypher query", fake.calls)
	}
}
