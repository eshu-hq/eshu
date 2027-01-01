// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	apphandlers "github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	cloudflarecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloudflare"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossscope "github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// edgeAbsentGraphExecutor reports every Repository node present (so the
// pre-write target guard passes and the write runs) but no
// CORRELATES_DEPLOYABLE_UNIT edge: the write "succeeded" and wrote nothing.
type edgeAbsentGraphExecutor struct{}

func (edgeAbsentGraphExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }

func (edgeAbsentGraphExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	return nil
}

func (edgeAbsentGraphExecutor) ExecuteProbe(_ context.Context, stmt sourcecypher.Statement) (bool, error) {
	return !strings.Contains(stmt.Cypher, "CORRELATES_DEPLOYABLE_UNIT"), nil
}

// TestBuildReducerServiceWiresDeployableUnitEdgeVerifier guards the #8283
// verified-success wiring at the production composition root: the
// deployable-unit handler must verify its admitted edges through the shared
// edge writer, so a write that left no edge fails with the counting
// unverified class instead of succeeding (and recording a fingerprint that
// keeps the item closed). Focused handler tests inject their own verifier, so
// only this test detects the wiring being dropped.
func TestBuildReducerServiceWiresDeployableUnitEdgeVerifier(t *testing.T) {
	t.Parallel()

	database := &deployableUnitTargetBoundDB{}
	service, err := buildReducerService(
		context.Background(), database, edgeAbsentGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "deployable-unit-edge-verify-wiring",
		Domain:          reducer.DomainDeployableUnitCorrelation,
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		EntityKeys:      []string{"repo-edge-api"},
		RelatedScopeIDs: []string{"repository:deploy-repo"},
		CycleStartedAt:  now,
		EnqueuedAt:      now,
	})
	if !database.readDeployableUnitInputs {
		t.Fatalf("handler never read its resolved relationships (execErr=%v): the fixture did not reach the edge write", execErr)
	}
	var classed interface{ FailureClass() string }
	if !errors.As(execErr, &classed) || classed.FailureClass() != correlation.DeployableUnitEdgeWriteUnverifiedFailureClass {
		t.Fatalf("execution error = %v, want failure class %q from the wired edge verifier", execErr, correlation.DeployableUnitEdgeWriteUnverifiedFailureClass)
	}
}

// TestBuildReducerServiceWiresDeployableUnitCanonicalQuiescenceFailClosed
// guards the production composition root for the #6184 deployable-unit
// readiness floor. The handler deliberately keeps this gate open when the seam
// is nil, so its focused tests cannot detect removal of this wiring.
func TestBuildReducerServiceWiresDeployableUnitCanonicalQuiescenceFailClosed(t *testing.T) {
	t.Parallel()

	quiescenceErr := errors.New("canonical quiescence unavailable")
	database := &deployableUnitQuiescenceWiringDB{quiescenceErr: quiescenceErr}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "deployable-unit-quiescence-wiring",
		Domain:          reducer.DomainDeployableUnitCorrelation,
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		EntityKeys:      []string{"repo-edge-api"},
		RelatedScopeIDs: []string{"repository:deploy-repo"},
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want fail-closed canonical quiescence error")
	}

	if !errors.Is(execErr, quiescenceErr) {
		t.Fatalf("execution error = %v, want wrapped quiescence error", execErr)
	}
	if !strings.Contains(execErr.Error(), "check canonical repository quiescence") {
		t.Fatalf("execution error = %v, want canonical quiescence context", execErr)
	}
	if !database.probedCanonicalQuiescence {
		t.Fatal("canonical repository quiescence probe never ran: the production gate is not wired")
	}
	if database.resolvedRelationshipReads != 0 {
		t.Fatalf("resolved relationship reads = %d, want 0 after fail-closed quiescence error", database.resolvedRelationshipReads)
	}
}

// deployableUnitQuiescenceWiringDB provides one candidate-bearing generation,
// an active relationship generation, and a non-quiescent canonical graph.
type deployableUnitQuiescenceWiringDB struct {
	fakeReducerDB
	probedCanonicalQuiescence bool
	quiescenceErr             error
	resolvedRelationshipReads int
}

func (f *deployableUnitQuiescenceWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if strings.Contains(query, "graph_projection_phase_state AS phase") {
		f.probedCanonicalQuiescence = true
		return nil, f.quiescenceErr
	}
	if strings.Contains(query, "FROM relationship_generations") && strings.Contains(query, "status = 'active'") {
		return &fakeExistsRows{value: true}, nil
	}
	if strings.Contains(query, "FROM fact_records\n") {
		return &crossScopeReadinessRows{rows: deployableUnitQuiescenceFactRows()}, nil
	}
	if strings.Contains(query, "FROM resolved_relationships") {
		f.resolvedRelationshipReads++
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func deployableUnitQuiescenceFactRows() [][]any {
	repositoryPayload, err := json.Marshal(map[string]any{
		"graph_id": "repo-edge-api",
		"name":     "edge-api",
	})
	if err != nil {
		panic(err)
	}
	filePayload, err := json.Marshal(map[string]any{
		"repo_id":       "repo-edge-api",
		"language":      "dockerfile",
		"relative_path": "Dockerfile",
		"parsed_file_data": map[string]any{
			"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
		},
	})
	if err != nil {
		panic(err)
	}

	now := time.Now().UTC()
	return [][]any{
		deployableUnitQuiescenceFactRow("fact-repository", "repository", "repo-edge-api", repositoryPayload, now),
		deployableUnitQuiescenceFactRow("fact-dockerfile", "file", "repo-edge-api/Dockerfile", filePayload, now),
	}
}

func deployableUnitQuiescenceFactRow(
	factID string,
	factKind string,
	stableKey string,
	payload []byte,
	observedAt time.Time,
) []any {
	return []any{
		factID,
		"repository:test-scope",
		"generation-456",
		factKind,
		stableKey,
		"1.0.0",
		"git",
		int64(1),
		"reported",
		"git",
		stableKey,
		"",
		"",
		observedAt,
		false,
		payload,
	}
}

// TestBuildReducerServiceWiresDeployableUnitBoundExpiryLogger guards the
// production composition root for the #7268 operator signal: when a shared-edge
// target stays absent past the wait bound, the deployable-unit handler's WARN
// must reach the reducer's configured logger (the structured telemetry handler
// main wires), not slog.Default(), which nothing in production configures. The
// handler keeps a nil Logger working for focused tests, so only this test can
// detect the wiring being dropped.
func TestBuildReducerServiceWiresDeployableUnitBoundExpiryLogger(t *testing.T) {
	t.Parallel()

	var buf lockedBuffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	database := &deployableUnitTargetBoundDB{}
	service, err := buildReducerService(
		context.Background(), database, &absentTargetProbeExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	pastBound := time.Now().UTC().Add(-crossscope.ProducerReadinessMaxWait - time.Minute)
	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "deployable-unit-target-bound-wiring",
		Domain:          reducer.DomainDeployableUnitCorrelation,
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		EntityKeys:      []string{"repo-edge-api"},
		RelatedScopeIDs: []string{"repository:deploy-repo"},
		CycleStartedAt:  pastBound,
		EnqueuedAt:      pastBound,
	})
	if execErr == nil {
		t.Fatal("execution error = nil, want the bounded, counting target-absent failure")
	}
	if !database.readDeployableUnitInputs {
		t.Fatalf("handler never read its resolved relationships (execErr=%v): the fixture did not reach the edge write", execErr)
	}
	if !strings.Contains(execErr.Error(), "target still absent") {
		t.Fatalf("execution error = %v, want the bound-expiry error", execErr)
	}

	out := buf.String()
	for _, want := range []string{
		"level=WARN",
		"shared edge target absent past the wait bound",
		"domain=deployable_unit_correlation",
		"scope_id=repository:test-scope",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("reducer logger missing %q: the bound-expiry WARN did not reach the configured logger:\n%s", want, out)
		}
	}
}

// lockedBuffer is a goroutine-safe log sink: buildReducerService wires the same
// logger into background runners.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// absentTargetProbeExecutor is a graph executor whose target-presence probe
// always reports the deployment Repository absent, the state the shared-edge
// writer turns into its non-counting target-not-ready deferral.
type absentTargetProbeExecutor struct{}

func (*absentTargetProbeExecutor) Execute(context.Context, sourcecypher.Statement) error {
	return nil
}

func (*absentTargetProbeExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	return nil
}

func (*absentTargetProbeExecutor) ExecuteProbe(context.Context, sourcecypher.Statement) (bool, error) {
	return false, nil
}

// deployableUnitTargetBoundDB answers every Postgres read the deployable-unit
// handler makes before its edge write: an active own relationship generation, a
// quiescent canonical graph, one candidate-bearing fact set, and a complete
// corpus fence carrying one deploys-from relationship.
type deployableUnitTargetBoundDB struct {
	fakeReducerDB
	readDeployableUnitInputs bool
}

func (f *deployableUnitTargetBoundDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	switch {
	// The restricted fused read (#10877) carries its blocking set in the
	// same statement, so it must match before the global fused read and
	// before the generic generation-status branch: its blocking CTE also
	// queries relationship_generations with an active-status filter.
	case strings.Contains(query, "blocking AS MATERIALIZED"):
		f.readDeployableUnitInputs = true
		row := deployableUnitRestrictedFencedResolvedRow()
		if strings.Contains(query, "input_fingerprint") {
			// The handler reads through the fingerprinted restricted
			// read: the fingerprint follows the verdict-time blocking
			// set, per the scanner's column order.
			row = append([]any{row[0], row[1], "fixture-fingerprint"}, row[2:]...)
		}
		return &resolvedRelationshipRows{rows: [][]any{row}}, nil
	// The fused fence-and-read statement embeds the generation-status
	// predicate, so it must match before the own-generation readiness probe.
	case strings.Contains(query, "WITH fence AS MATERIALIZED"):
		f.readDeployableUnitInputs = true
		row := deployableUnitFencedResolvedRow()
		if strings.Contains(query, "input_fingerprint") {
			// The deployable-unit handler reads through the fingerprinted
			// fused read (#8283): the fingerprint follows the verdict.
			row = append([]any{row[0], "fixture-fingerprint"}, row[1:]...)
		}
		return &resolvedRelationshipRows{rows: [][]any{row}}, nil
	case strings.Contains(query, "graph_projection_phase_state AS phase"):
		return &fakeExistsRows{value: false}, nil
	case strings.Contains(query, "FROM relationship_generations") && strings.Contains(query, "status = 'active'"):
		return &fakeExistsRows{value: true}, nil
	case strings.Contains(query, "FROM fact_records\n"):
		return &crossScopeReadinessRows{rows: deployableUnitQuiescenceFactRows()}, nil
	case strings.Contains(query, "FROM resolved_relationships"):
		return &resolvedRelationshipRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// deployableUnitRestrictedFencedResolvedRow is the restricted corpus-fenced
// by-repos row shape (#10877): complete verdict, verdict-time blocking set,
// then the same ten resolved columns the global row carries. The fake
// answers with no blocking scopes, so the corpus reads complete.
func deployableUnitRestrictedFencedResolvedRow() []any {
	return append([]any{true, array.StringArray{}}, deployableUnitFencedResolvedColumns()...)
}

// deployableUnitFencedResolvedRow is the corpus-fenced by-repos row shape:
// complete verdict, source/target repo and entity keys, relationship type,
// confidence, evidence count, rationale, resolution source, details.
func deployableUnitFencedResolvedRow() []any {
	return append([]any{true}, deployableUnitFencedResolvedColumns()...)
}

// deployableUnitFencedResolvedColumns are the ten resolved columns both
// fenced row shapes carry after their verdict prefix.
func deployableUnitFencedResolvedColumns() []any {
	details, err := json.Marshal(map[string]any{
		"evidence_kinds": []string{"ARGOCD_APPLICATION_SOURCE"},
	})
	if err != nil {
		panic(err)
	}
	return []any{
		sql.NullString{String: "repo-deployments", Valid: true},
		sql.NullString{String: "repo-edge-api", Valid: true},
		sql.NullString{String: "repo-deployments", Valid: true},
		sql.NullString{String: "repo-edge-api", Valid: true},
		sql.NullString{String: "DEPLOYS_FROM", Valid: true},
		0.94,
		int64(1),
		"argocd application source",
		"inferred",
		details,
	}
}

// resolvedRelationshipRows is a db.Rows over resolved_relationships fixture
// rows, supporting the nullable and float scan targets the store uses.
type resolvedRelationshipRows struct {
	rows  [][]any
	index int
}

func (r *resolvedRelationshipRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *resolvedRelationshipRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count %d does not match fixture width %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *bool:
			*target = row[i].(bool)
		case *array.StringArray:
			*target = row[i].(array.StringArray)
		case *sql.NullString:
			*target = row[i].(sql.NullString)
		case *string:
			*target = row[i].(string)
		case *float64:
			*target = row[i].(float64)
		case *int:
			*target = int(row[i].(int64))
		case *int64:
			*target = row[i].(int64)
		case *[]byte:
			*target = row[i].([]byte)
		default:
			return errors.New("unsupported scan target")
		}
	}
	return nil
}

func (r *resolvedRelationshipRows) Err() error   { return nil }
func (r *resolvedRelationshipRows) Close() error { return nil }

// countingRunner reports a node-delete counter the way appgraph.Neo4jSessionRunner does
// after a committed statement, and can fail first to exercise the retry seam.
type countingRunner struct {
	errs    []error
	deleted int64
	calls   int
}

func (r *countingRunner) RunCypher(ctx context.Context, cypher string, params map[string]any) error {
	i := r.calls
	r.calls++
	if i < len(r.errs) && r.errs[i] != nil {
		return r.errs[i]
	}
	sourcecypher.ReportWriteCounts(ctx, cypher, params, sourcecypher.WriteCounters{NodesDeleted: r.deleted, RelationshipsDeleted: 9})
	return nil
}

func (r *countingRunner) RunCypherGroup(context.Context, []sourcecypher.Statement) error {
	return errors.New("not used")
}

func TestReducerCypherExecutorCountsNodeDeletesAndForwardsToAnOuterCollector(t *testing.T) {
	t.Parallel()
	runner := &countingRunner{deleted: 3}
	executor := appgraph.NewReducerCypherExecutor(runner, nil)

	outer := sourcecypher.NewWriteCountsCollector()
	ctx := sourcecypher.WithWriteCountsCollector(context.Background(), outer)
	got, err := executor.ExecuteCypherCountingNodeDeletes(ctx, "MATCH (w:Workload) WHERE w.id IN $ids DETACH DELETE w", map[string]any{"ids": []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != 3 {
		t.Fatalf("deleted = %d, want the node counter (3), not the relationship counter", got)
	}
	if len(outer.Entries()) != 1 {
		t.Fatalf("outer collector entries = %d, want 1 forwarded entry", len(outer.Entries()))
	}
}

func TestReducerCypherExecutorCountingNodeDeletesRetriesATransientErrorOnce(t *testing.T) {
	t.Parallel()
	transient := &neo4jdriver.Neo4jError{Code: "Neo.TransientError.Transaction.DeadlockDetected", Msg: "deadlock"}
	runner := &countingRunner{errs: []error{transient}, deleted: 1}
	executor := appgraph.NewReducerCypherExecutor(runner, nil)

	got, err := executor.ExecuteCypherCountingNodeDeletes(context.Background(), "MATCH (w:Workload) WHERE w.id IN $ids DETACH DELETE w", map[string]any{"ids": []string{"a"}})
	if err != nil || got != 1 || runner.calls != 2 {
		t.Fatalf("deleted=%d err=%v calls=%d, want 1 delete after one retried deadlock", got, err, runner.calls)
	}
}

type stubRetirementExecutor struct{ deleted int64 }

func (stubRetirementExecutor) Execute(_ context.Context, _ contractwrite.Statement) error {
	return nil
}

func (e stubRetirementExecutor) ExecuteCypherCountingNodeDeletes(context.Context, string, map[string]any) (int64, error) {
	return e.deleted, nil
}

// emptyGraph reads as a clean graph: no legacy candidates.
type emptyGraph struct{}

func (emptyGraph) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func postLegacyRetirement(t *testing.T, backend runtimecfg.GraphBackend, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler, err := legacyWorkloadRetirementHandler(stubRetirementExecutor{}, nil, emptyQuery{}, backend, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	handler.Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/retire-legacy-workloads", strings.NewReader(body)))
	return rec
}

// emptyQuery satisfies query.GraphQuery for the decorated-reader fallback.
type emptyQuery struct{ emptyGraph }

func (emptyQuery) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

// TestLegacyWorkloadRetirementIsNeo4jOnly pins the backend gate: Neo4j serves
// dry runs and execute; any other backend answers 501 to both, because the
// detection and the delete were tested on Neo4j only.
func TestLegacyWorkloadRetirementIsNeo4jOnly(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{"dry_run": true}`, `{"dry_run": false, "reason": "r"}`} {
		if rec := postLegacyRetirement(t, runtimecfg.GraphBackendNeo4j, body); rec.Code != http.StatusOK {
			t.Errorf("neo4j %s status = %d body = %s", body, rec.Code, rec.Body)
		}
		if rec := postLegacyRetirement(t, runtimecfg.GraphBackend("other"), body); rec.Code != http.StatusNotImplemented {
			t.Errorf("non-neo4j %s status = %d, want 501", body, rec.Code)
		}
	}
}

// workloadProbeSQLError mimics the SQLState() accessor pgconn.PgError exposes.
type workloadProbeSQLError struct{}

func (workloadProbeSQLError) Error() string    { return "ERROR: syntax error (SQLSTATE 42601)" }
func (workloadProbeSQLError) SQLState() string { return "42601" }

// workloadProbeWiringDB fails the candidate-precondition probe statement and
// serves every other query from the shared reducer fake.
type workloadProbeWiringDB struct {
	fakeReducerDB
	probed bool
}

func (f *workloadProbeWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if strings.Contains(query, "jsonb_to_record") && strings.Contains(query, "$6::text[]") {
		f.probed = true
		return nil, workloadProbeSQLError{}
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// TestBuildReducerServiceWiresWorkloadCandidateProbeSignals guards the
// Instruments and Logger fields on the production WorkloadProjectionInputLoader
// in buildReducerService (#9986).
//
// The probe fails open by design, so deleting those two fields leaves every
// unit test green while the only operator signal for a probe that always errors
// (the #9700 syntax error) disappears. This drives the real buildReducerService,
// executes a workload_materialization intent, makes the probe statement fail,
// and asserts the counter and the structured log both come out.
func TestBuildReducerServiceWiresWorkloadCandidateProbeSignals(t *testing.T) {
	// Not parallel: the probe error log limiter is process-wide, so a repeated
	// run (-count=2) would see its log suppressed without the reset below.
	correlation.ResetWorkloadCandidateProbeErrorLogForTesting()

	database := &workloadProbeWiringDB{}
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	logged := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logged, nil))
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, instruments, logger, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	_, _ = service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:     "workload-probe-wiring",
		Domain:       reducer.DomainWorkloadMaterialization,
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		SourceSystem: "git",
		EntityKeys:   []string{"repo-123"},
		EnqueuedAt:   now,
		AvailableAt:  now,
	})
	if !database.probed {
		t.Fatal("the candidate probe statement never ran: the loader's FactLoader is not the production fact store")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if got := probeErrorCounterTotal(rm); got != 1 {
		t.Fatalf("eshu_dp_reducer_workload_candidate_probe_total{outcome=error,cause_class=sql_invalid} = %d, want 1: Instruments is not wired", got)
	}
	if !strings.Contains(logged.String(), "workload candidate probe failed") {
		t.Fatalf("probe failure log missing: Logger is not wired; got:\n%s", logged.String())
	}
}

func probeErrorCounterTotal(rm metricdata.ResourceMetrics) int64 {
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_reducer_workload_candidate_probe_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				outcome, _ := point.Attributes.Value("outcome")
				cause, _ := point.Attributes.Value("cause_class")
				if outcome.AsString() == telemetry.WorkloadCandidateProbeOutcomeError &&
					cause.AsString() == telemetry.WorkloadCandidateProbeCauseSQLInvalid {
					total += point.Value
				}
			}
		}
	}
	return total
}

func TestCloudInventoryAdmissionWiringEnablesTerraformOriginAndStateLookup(t *testing.T) {
	t.Parallel()

	evidenceLoader, _, _, _, _, _ := apphandlers.CloudInventoryAdmissionWiring(nil, nil, nil)
	if !evidenceLoader.IncludeTerraformStateEvidence {
		t.Fatal("IncludeTerraformStateEvidence = false, want true")
	}
	if evidenceLoader.ConfigResolver == nil {
		t.Fatal("ConfigResolver = nil, want non-nil resolver")
	}
	if evidenceLoader.OverlaidConfig == nil {
		t.Fatal("OverlaidConfig = nil, want non-nil overlaid config loader")
	}

	handlers, stateLookup := apphandlers.BuildCloudInventoryHandlers(nil, nil, nil)
	if handlers.CloudInventoryEvidenceLoader == nil || stateLookup == nil {
		t.Fatal("expected non-nil CloudInventoryEvidenceLoader and StateARNLookup")
	}

	writers := appgraph.NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.AppliedAsEdge == nil || writers.AppliedCrossStackEdge == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().AppliedAsEdge / appliedCrossStackEdge = nil, want non-nil")
	}
	if writers.DNSRecord == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().DNSRecord = nil, want non-nil")
	}
	if writers.Cloudflare == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().Cloudflare = nil, want non-nil")
	}
	if writers.IncidentFinding == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().incidentFinding = nil, want non-nil")
	}
	if got := apphandlers.NewIncidentFindingProjector(nil, writers, nil, nil); got != nil {
		t.Fatalf("handlers.NewIncidentFindingProjector with nil graphReader = %#v, want nil", got)
	}
	wiredBridge := apphandlers.NewIncidentFindingProjector(nil, writers, stubCypherReader{}, &telemetry.Instruments{})
	if wiredBridge == nil || wiredBridge.Keys == nil || wiredBridge.Findings == nil || wiredBridge.Writer != writers.IncidentFinding {
		t.Fatalf("handlers.NewIncidentFindingProjector wired = %#v, want non-nil Keys/Findings/Writer", wiredBridge)
	}

	wiredInst := &telemetry.Instruments{}
	wiredLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	crossStackLookup, ok := apphandlers.TerraformStateCrossStackLookupFor(nil, wiredInst, wiredLogger).(pgtfstate.CrossStackStore)
	if !ok {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor() did not return pgtfstate.CrossStackStore")
	}
	if crossStackLookup.DriftLoader.OverlaidConfig == nil {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor().DriftLoader.OverlaidConfig = nil, want wired delta overlay")
	}
	if crossStackLookup.Instruments != wiredInst || crossStackLookup.Logger != wiredLogger {
		t.Fatal("apphandlers.TerraformStateCrossStackLookupFor() did not wire Instruments and Logger onto CrossStackStore")
	}

	reg, err := registry.NewDefaultRegistry(registry.DefaultHandlers{
		FactLoader:                                 factstore.NewFactStore(nil),
		AppliedAsEdgeWriter:                        writers.AppliedAsEdge,
		TerraformStateCloudARNLookup:               stateLookup,
		TerraformStateNodeExistence:                tfstatecloud.GraphStateNodeExistenceLookup{Graph: stubCypherReader{}},
		TerraformStateCrossStackLookup:             pgtfstate.NewCrossStackStore(nil),
		TerraformStateCrossStackEdgeWriter:         writers.AppliedCrossStackEdge,
		DNSRecordStore:                             clouddns.NewStore(nil),
		DNSRecordGraphWriter:                       writers.DNSRecord,
		IndirectExposureWriter:                     writers.IndirectExposure,
		ToxicCombinationWriter:                     appgraph.ToxicCombinationReducerAdapter{Writer: writers.ToxicCombination},
		IAMBroadGrantWriter:                        writers.IAMBroadGrant,
		CloudResourceNodeWriter:                    writers.CloudResourceNode,
		CloudflareOriginLookup:                     pgcloudflare.NewOriginCandidateStore(nil),
		CloudflareGraphWriter:                      writers.Cloudflare,
		CloudSecurityFindingResourceLookup:         cloudsecurityfinding.GraphResourceLookup{Graph: stubCypherReader{}},
		CloudSecurityFindingGraphWriter:            writers.CloudSecurityFinding,
		CloudSecurityFindingDelegatedAdminAccounts: map[string]struct{}{"111111111111": {}},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry: %v", err)
	}
	if writers.IndirectExposure == nil {
		t.Fatal("writers.IndirectExposure = nil, want non-nil IndirectExposureLockedWriter")
	}
	if writers.ToxicCombination == nil {
		t.Fatal("writers.ToxicCombination = nil, want non-nil ToxicCombinationWriter")
	}
	if writers.IAMBroadGrant == nil {
		t.Fatal("writers.IAMBroadGrant = nil, want non-nil WildcardScopeWriter")
	}
	def, ok := reg.Definition(reducer.DomainTerraformStateCloudMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainTerraformStateCloudMaterialization)
	}
	h, ok := def.Handler.(tfstatecloud.Handler)
	if !ok {
		t.Fatalf("handler type = %T, want tfstatecloud.Handler", def.Handler)
	}
	if h.CrossStackLookup == nil || h.CrossStackEdgeWriter == nil || h.TargetNodeExistence == nil {
		t.Fatal("expected Phase 2 CrossStackLookup, CrossStackEdgeWriter, and TargetNodeExistence wired")
	}
	if h.StateNodeExistence == nil {
		t.Fatal("tfstatecloud.Handler.StateNodeExistence = nil, want non-nil GraphStateNodeExistenceLookup")
	}
	if _, err := h.StateNodeExistence.ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-1"}); err != nil {
		t.Fatalf("ExistingTerraformStateResourceUIDs() error = %v", err)
	}
	dnsDef, ok := reg.Definition(reducer.DomainDNSRecordMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainDNSRecordMaterialization)
	}
	if _, ok := dnsDef.Handler.(dnscloud.Handler); !ok {
		t.Fatalf("handler type = %T, want dnscloud.Handler", dnsDef.Handler)
	}
	cfDef, ok := reg.Definition(reducer.DomainCloudflareResourceMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainCloudflareResourceMaterialization)
	}
	if _, ok := cfDef.Handler.(cloudflarecloud.Handler); !ok {
		t.Fatalf("handler type = %T, want cloudflarecloud.Handler", cfDef.Handler)
	}
	if writers.CloudSecurityFinding == nil {
		t.Fatal("writers.CloudSecurityFinding = nil, want non-nil cypher GraphWriter")
	}
	sfDef, ok := reg.Definition(reducer.DomainCloudSecurityFindingMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainCloudSecurityFindingMaterialization)
	}
	sfHandler, ok := sfDef.Handler.(cloudsecurityfinding.Handler)
	if !ok || sfHandler.GraphWriter == nil || sfHandler.ResourceLookup == nil {
		t.Fatalf("handler = %#v, want wired cloudsecurityfinding.Handler", sfDef.Handler)
	}
	if _, ok := sfHandler.DelegatedAdminAccounts["111111111111"]; !ok || len(sfHandler.DelegatedAdminAccounts) != 1 {
		t.Fatalf("sfHandler.DelegatedAdminAccounts = %v, want {111111111111}", sfHandler.DelegatedAdminAccounts)
	}

	probeDB := &retractWiringDB{refuseBegin: true}
	_, lockGate := appgraph.NewOwnerGates(probeDB, nil)
	lockedWriters := appgraph.NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), lockGate, search.On)
	if err := lockedWriters.Cloudflare.WriteCloudflareNodeProperties(
		context.Background(),
		[]map[string]any{{"uid": "cloudflare:cf1:global:cloudflare_zone:z1"}},
		"cloudflare:cf1:global",
		"gen-1",
		"reducer/cloudflare-resource",
	); err == nil || !containsAny(err.Error(), "refuse retract transaction begin", "begin lock-only transaction") {
		t.Fatalf("WriteCloudflareNodeProperties() through LockOnlyGate error = %v, want lock-only begin failure", err)
	}
	if err := lockedWriters.CloudSecurityFinding.WriteGuardDutyDetectorArchivedSummaries(
		context.Background(),
		[]secfinding.DetectorArchivedSummary{{
			DetectorUID:          "aws:123456789012:us-east-1:aws_guardduty_detector:det-1",
			GenerationID:         "gen-1",
			ArchivedFindingCount: 4,
		}},
	); err == nil || !containsAny(err.Error(), "refuse retract transaction begin", "begin lock-only transaction") {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() through LockOnlyGate error = %v, want lock-only begin failure", err)
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}

// TestBuildReducerServiceWiresCloudSecurityFindingGraphReader pins the
// production composition root: buildReducerService must pass a non-nil
// PostureExistenceReader to cypherfinding.NewGraphWriter so cross-scope
// coalescing and contributing-scope retraction downgrade surviving nodes rather
// than falling back to the no-reader DETACH DELETE path.
func TestBuildReducerServiceWiresCloudSecurityFindingGraphReader(t *testing.T) {
	t.Parallel()

	database := &fakeReducerDB{}
	graph := &recordingEdgeGraphReader{}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, graph,
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == repositoryRetirementRunnerEnabledEnv {
				return "false"
			}
			return ""
		}), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	const scopeID = "aws:111111111111:us-east-1:guardduty"
	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "cloud-security-finding-reader-wiring",
		Domain:          reducer.DomainCloudSecurityFindingMaterialization,
		ScopeID:         scopeID,
		GenerationID:    "generation-456",
		SourceSystem:    "aws",
		Cause:           "facts projected",
		AttemptCount:    2,
		RelatedScopeIDs: []string{scopeID},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducer.IntentStatusPending,
	})
	if execErr != nil && !strings.Contains(execErr.Error(), "cloudposture store requires a transactional database") {
		t.Fatalf("Executor.Execute() error = %v, want nil or non-tx cloudposture stub error", execErr)
	}

	var sawScopeLookup, sawAccountLookup, sawContributingScopeLookup bool
	graph.mu.Lock()
	for _, call := range graph.calls {
		if strings.Contains(call.cypher, "f.scope_id IN $scope_ids") {
			sawScopeLookup = true
		}
		if strings.Contains(call.cypher, "f.account_id IN $account_ids") {
			sawAccountLookup = true
		}
		if strings.Contains(call.cypher, "any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)") {
			sawContributingScopeLookup = true
		}
	}
	graph.mu.Unlock()
	if !sawScopeLookup || !sawAccountLookup || !sawContributingScopeLookup {
		t.Fatalf("cloud security finding GraphWriter reader probes missing: scope=%v account=%v contributing=%v\n%s",
			sawScopeLookup, sawAccountLookup, sawContributingScopeLookup, graph.describe())
	}
}

// TestBuildReducerServiceWiresCloudRetractSeams guards against the #6892 P0:
// the production reducer.DefaultHandlers{...} literal in buildReducerService
// omitted PriorGeneration, CloudResourceNodeRetracter, and
// EC2InstanceNodeRetracter, so both cloud handlers' nil guards tripped on
// every generation and the #6887 generation-diff retract never executed in
// production while unit tests (which wire the seams manually) stayed green.
//
// The test drives the AWS and EC2 materialization domains through the actual
// production buildReducerService wiring (not a hand-populated
// DefaultHandlers literal). The fake serves one prior generation holding one
// predecessor-only fact per slice and refuses the retract transaction begin
// with a probe error, so execution reaches the production graphowner
// retracter if and only if all three seams are wired: the returned error must
// be the retracter's begin failure wrapped by the generation-diff helper. An
// omitted seam skips the retract silently and the intent fails later with a
// different error (or succeeds), failing this assertion.
//
// Coverage boundary: the probe trips at Begin, so this test proves the three
// DefaultHandlers seams reach the gate — it does not prove the gate's inner
// store wiring, which retract_test.go covers with fakes.
func TestBuildReducerServiceWiresCloudRetractSeams(t *testing.T) {
	t.Parallel()

	database := &retractWiringDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	// Arm the begin probe only after startup: construction must succeed with
	// a beginner-capable database exactly as it does in production, and the
	// probe must trip only when the retract critical section opens.
	database.refuseBegin = true

	for _, tc := range []struct {
		domain  reducercontract.Domain
		wantErr string
	}{
		{domain: reducer.DomainAWSResourceMaterialization, wantErr: "retract dead cloud resource nodes"},
		{domain: reducer.DomainEC2InstanceNodeMaterialization, wantErr: "retract dead ec2 instance nodes"},
		// Azure and GCP ride the shared cloud-resource diff: the same
		// wantErr proves their registry plumbing carries NodeRetracter
		// and PriorGeneration on the production path too.
		{domain: reducer.DomainAzureResourceMaterialization, wantErr: "retract dead cloud resource nodes"},
		{domain: reducer.DomainGCPResourceMaterialization, wantErr: "retract dead cloud resource nodes"},
		{domain: reducercontract.DomainCloudflareResourceMaterialization, wantErr: "retract dead cloud resource nodes"},
	} {
		t.Run(string(tc.domain), func(t *testing.T) {
			intent := reducercontract.Intent{
				IntentID:        "intent-retract-wiring-" + string(tc.domain),
				ScopeID:         "scope-123",
				GenerationID:    "generation-456",
				SourceSystem:    "git",
				Domain:          tc.domain,
				Cause:           "wiring probe",
				EntityKeys:      []string{"scope-123"},
				RelatedScopeIDs: []string{"scope-123"},
				EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
				AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
			}
			_, execErr := service.Executor.Execute(context.Background(), intent)
			if execErr == nil || !strings.Contains(execErr.Error(), tc.wantErr) {
				t.Fatalf("Executor.Execute() error = %v, want error containing %q (retract seam not reached through production wiring)", execErr, tc.wantErr)
			}
		})
	}
}

// retractWiringDB serves the #6887 wiring probe: the generation-456 current
// generation stays empty (delegated to the embedded fake), while the
// generation-123 prior generation carries one predecessor-only fact per cloud
// slice. Begin refuses once armed so the production retracter's transaction
// open fails with a recognizable probe error instead of touching a real
// backend.
type retractWiringDB struct {
	fakeReducerDB
	refuseBegin bool
}

func (f *retractWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "fact_records") && strings.Contains(query, "gcp_cloud_resource") {
		return &fakeEmptyRows{}, nil
	}
	if strings.Contains(query, "SELECT generation_id") && strings.Contains(query, "FROM scope_generations") {
		return &retractWiringStringRows{value: "generation-123"}, nil
	}
	if strings.Contains(query, "FROM fact_records") && len(args) > 2 {
		if gen, ok := args[1].(string); ok && gen == "generation-123" {
			if kinds, ok := args[2].([]string); ok && len(kinds) > 0 {
				switch kinds[0] {
				case cloud.AWSResourceFactKind:
					return retractWiringEnvelopeRows(cloud.AWSResourceFactKind, map[string]any{
						"account_id":    "111122223333",
						"region":        "us-east-1",
						"resource_type": "aws_ec2_vpc",
						"resource_id":   "vpc-deleted",
					})
				case cloud.AzureCloudResourceFactKind:
					return retractWiringEnvelopeRows(cloud.AzureCloudResourceFactKind, map[string]any{
						"arm_resource_id":        "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/deleted",
						"normalized_resource_id": "/subscriptions/sub-1/resourcegroups/rg/providers/microsoft.compute/virtualmachines/deleted",
						"subscription_id":        "sub-1",
						"resource_type":          "microsoft.compute/virtualmachines",
						"resource_name":          "deleted",
						"location":               "eastus",
						"kind":                   "linux",
					})
				case cloud.GCPCloudResourceFactKind:
					return retractWiringEnvelopeRows(cloud.GCPCloudResourceFactKind, map[string]any{
						"full_resource_name": "//compute.googleapis.com/projects/demo-proj/zones/us-central1-a/instances/deleted",
						"asset_type":         "compute.googleapis.com/Instance",
						"project_id":         "demo-proj",
						"location":           "us-central1-a",
						"asset_type_family":  "compute",
						"display_name":       "deleted",
						"state":              "RUNNING",
					})
				case cloud.EC2InstancePostureFactKind:
					return retractWiringEnvelopeRows(cloud.EC2InstancePostureFactKind, map[string]any{
						"account_id":                  "111122223333",
						"region":                      "us-east-1",
						"service_kind":                "ec2",
						"resource_type":               "aws_ec2_instance",
						"arn":                         "arn:aws:ec2:us-east-1:111122223333:instance/i-deleted",
						"instance_id":                 "i-deleted",
						"state":                       "running",
						"imds_v2_required":            true,
						"imds_http_endpoint":          "enabled",
						"imds_http_put_hop_limit":     float64(1),
						"user_data_present":           false,
						"detailed_monitoring_enabled": false,
						"ebs_optimized":               true,
						"public_ip_associated":        false,
						"instance_profile_arn":        "arn:aws:iam::111122223333:instance-profile/app",
						"tenancy":                     "default",
						"nitro_enclave_enabled":       false,
						"correlation_anchors":         []any{"i-deleted"},
					})
				case cloud.CloudflareZoneFactKind:
					return retractWiringEnvelopeRows(cloud.CloudflareZoneFactKind, map[string]any{
						"account_id": "cf-acct-deleted",
						"zone_id":    "zone-deleted",
						"zone_name":  "deleted.example.com",
						"status":     "active",
					})
				}
			}
		}
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func (f *retractWiringDB) Begin(context.Context) (db.Transaction, error) {
	if f.refuseBegin {
		return nil, errors.New("cloud retract wiring probe: refuse retract transaction begin")
	}
	return nil, nil
}

// retractWiringStringRows returns a single one-column string row, modeling
// the prior-generation lookup.
type retractWiringStringRows struct {
	value    string
	consumed bool
}

func (r *retractWiringStringRows) Next() bool {
	if r.consumed {
		return false
	}
	r.consumed = true
	return true
}

func (r *retractWiringStringRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return errors.New("scan: got wrong dest count, want 1")
	}
	s, ok := dest[0].(*string)
	if !ok {
		return errors.New("scan: dest is not *string")
	}
	*s = r.value
	return nil
}

func (r *retractWiringStringRows) Err() error   { return nil }
func (r *retractWiringStringRows) Close() error { return nil }

// retractWiringEnvelopeRows returns one fact_records row in the exact column
// order scanFactEnvelope scans: twelve strings, one int64, one timestamp,
// one bool, and the JSON payload bytes.
func retractWiringEnvelopeRows(factKind string, payload map[string]any) (db.Rows, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &retractWiringSingleEnvelopeRows{
		columns: []any{
			"fact-retract-wiring", "scope-123", "generation-123", factKind,
			"stable-retract-wiring", "1.0.0", "wiring-probe",
			int64(0),
			"source-confidence-probe", "wiring-probe", "fact-key-probe",
			"source-uri-probe", "record-id-probe",
			time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC), false, raw,
		},
	}, nil
}

type retractWiringSingleEnvelopeRows struct {
	columns  []any
	consumed bool
}

func (r *retractWiringSingleEnvelopeRows) Next() bool {
	if r.consumed {
		return false
	}
	r.consumed = true
	return true
}

func (r *retractWiringSingleEnvelopeRows) Scan(dest ...any) error {
	if len(dest) != len(r.columns) {
		return errors.New("scan: got wrong dest count for fact envelope")
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			s, ok := r.columns[i].(string)
			if !ok {
				return errors.New("scan: column is not a string")
			}
			*d = s
		case *int64:
			n, ok := r.columns[i].(int64)
			if !ok {
				return errors.New("scan: column is not an int64")
			}
			*d = n
		case *time.Time:
			ts, ok := r.columns[i].(time.Time)
			if !ok {
				return errors.New("scan: column is not a timestamp")
			}
			*d = ts
		case *bool:
			b, ok := r.columns[i].(bool)
			if !ok {
				return errors.New("scan: column is not a bool")
			}
			*d = b
		case *[]byte:
			raw, ok := r.columns[i].([]byte)
			if !ok {
				return errors.New("scan: column is not bytes")
			}
			*d = raw
		default:
			return errors.New("scan: unsupported dest type")
		}
	}
	return nil
}

func (r *retractWiringSingleEnvelopeRows) Err() error   { return nil }
func (r *retractWiringSingleEnvelopeRows) Close() error { return nil }

func TestBuildReducerServiceRegistersTerraformCatalogProjectionDomain(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	intentStore := intentsstore.NewSharedIntentStore(database)
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}
	_, err = service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-tf-cat-1",
		ScopeID:         "git:repo:tf-cat-wiring",
		GenerationID:    "gen-1",
		Domain:          reducer.DomainTerraformCatalogProjection,
		EntityKeys:      []string{"terraform_catalog:git:repo:tf-cat-wiring"},
		SourceSystem:    "git",
		RelatedScopeIDs: []string{"git:repo:tf-cat-wiring"},
	})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unregistered") {
		t.Fatalf("DomainTerraformCatalogProjection is unregistered: %v", err)
	}
}
