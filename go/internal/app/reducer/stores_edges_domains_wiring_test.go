// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/security/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	searchembedruntime "github.com/eshu-hq/eshu/go/internal/search/engine"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	awslateral "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/lateral"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	collectorstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	pgsearch "github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// snapshotReducerDB adds the repeatable-read snapshot seam the rule-pack fact
// reader needs, so a rule-pack handler runs past its fact load. Every query
// still routes to fakeReducerDB, which reports no facts.
type snapshotReducerDB struct{ fakeReducerTransactionalDB }

func (f *snapshotReducerDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return snapshotReducerTx{f}, nil
}

type snapshotReducerTx struct{ *snapshotReducerDB }

func (snapshotReducerTx) Commit() error   { return nil }
func (snapshotReducerTx) Rollback() error { return nil }

// TestBuildReducerServiceWiresCodeownersOwnershipRulePack runs the bundled
// codeowners_ownership pack through the assembled service. AttemptCount 2 forces
// the retract, which goes through both graph writers, so a nil node or edge
// writer fails here instead of on the first production intent.
func TestBuildReducerServiceWiresCodeownersOwnershipRulePack(t *testing.T) {
	t.Parallel()

	database := &snapshotReducerDB{}
	graph := &recordingLateralAndLogsCypherExecutor{}
	service, err := buildReducerService(context.Background(), database, graph, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	result, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:     "codeowners-wiring",
		Domain:       reducer.DomainCodeownersOwnership,
		ScopeID:      "scope-123",
		GenerationID: "generation-456",
		AttemptCount: 2,
	})
	if err != nil {
		t.Fatalf("codeowners ownership execution error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("codeowners ownership status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	graph.mu.Lock()
	defer graph.mu.Unlock()
	for writer, pattern := range map[string]string{
		"node": "(n:CodeownerTeam)",
		"edge": ":DECLARES_CODEOWNER]",
	} {
		if !slices.ContainsFunc(graph.stmts, func(stmt sourcecypher.Statement) bool {
			return stmt.Parameters["evidence_source"] == "reducer/codeowners" && strings.Contains(stmt.Cypher, pattern)
		}) {
			t.Errorf("no codeowners retract reached the graph through the %s writer (want a statement with %q)", writer, pattern)
		}
	}
}

func TestBuildDefaultHandlersWiresValueFlowCodeCallAndLedgerStores(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	factStore := factstore.NewFactStore(db)
	ledger := valueflow.NewProjectedSourceEdgeStore(db)
	handlers := buildDefaultHandlers(defaultHandlersInput{
		database:                 db,
		factStore:                factStore,
		projectedSourceEdgeStore: ledger,
		getenv:                   func(string) string { return "" },
	})
	if handlers.CodeCallIntentWriter == nil {
		t.Fatal("CodeCallIntentWriter = nil, want non-nil valueflow.CodeCallIntentWriter")
	}
	if _, ok := handlers.ProjectedSourceLedger.(valueflow.ProjectedSourceEdgeStore); !ok {
		t.Fatalf("ProjectedSourceLedger = %T, want valueflow.ProjectedSourceEdgeStore", handlers.ProjectedSourceLedger)
	}
	workloadLoader, ok := handlers.WorkloadProjectionInputLoader.(reducercorr.CorrelatedWorkloadProjectionInputLoader)
	if !ok {
		t.Fatalf("WorkloadProjectionInputLoader = %T, want reducercorr.CorrelatedWorkloadProjectionInputLoader", handlers.WorkloadProjectionInputLoader)
	}
	if _, ok := workloadLoader.ScopeResolver.(freshness.RepoScopeResolver); !ok {
		t.Fatalf("WorkloadProjectionInputLoader.ScopeResolver = %T, want freshness.RepoScopeResolver", workloadLoader.ScopeResolver)
	}
	runner := newRepoDependencyProjectionRunner(
		intentsstore.NewSharedIntentStore(db),
		db,
		nil,
		reducerqueue.ReducerQueue{},
		nil,
		nil,
		nil,
		dependency.RepoDependencyProjectionRunnerConfig{},
		nil,
		nil,
		nil,
	)
	if _, ok := runner.AcceptanceUnitGate.(*freshness.RepoDependencyAcceptanceUnitGate); !ok {
		t.Fatalf("runner.AcceptanceUnitGate = %T, want *freshness.RepoDependencyAcceptanceUnitGate", runner.AcceptanceUnitGate)
	}
}

func TestLoadContentSearchIndexFinalizeConfig(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		env     map[string]string
		want    maintenance.ContentSearchIndexFinalizeConfig
		wantErr string
	}{
		{"defaults on", nil, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 30 * time.Second}, ""},
		{"disabled", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED": "false"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: false, PollInterval: 30 * time.Second}, ""},
		{"poll", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "2s"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 2 * time.Second}, ""},
		{"defer flag does not subordinate", map[string]string{"ESHU_DEFER_CONTENT_SEARCH_INDEXES": "false"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 30 * time.Second}, ""},
		{"bad bool", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED": "maybe"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED"},
		{"bad duration", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "soon"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL"},
		{"too short", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "100ms"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL"},
	}
	for _, tc := range cases {
		got, err := maintenance.LoadContentSearchIndexFinalizeConfig(func(key string) string { return tc.env[key] })
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want one naming %s", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

func TestLoadMaintenanceStartupConfigsCarriesContentSearchIndexFinalize(t *testing.T) {
	t.Parallel()

	cfg, err := loadMaintenanceStartupConfigs(func(key string) string {
		if key == "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED" {
			return "false"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadMaintenanceStartupConfigs() error = %v", err)
	}
	if cfg.finalizeConfig.Enabled {
		t.Fatal("finalizeConfig.Enabled = true, want the env override to reach the startup config")
	}
	if _, err := loadMaintenanceStartupConfigs(func(key string) string {
		if key == "ESHU_IAC_REACHABILITY_REFRESH_INTERVAL" {
			return "banana"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "ESHU_IAC_REACHABILITY_REFRESH_INTERVAL") {
		t.Fatalf("loadMaintenanceStartupConfigs invalid iac interval error = %v, want error naming ESHU_IAC_REACHABILITY_REFRESH_INTERVAL", err)
	}
}

func TestStartContentSearchIndexFinalizeRunsUntilShutdown(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	wait := maintenance.StartContentSearchIndexFinalize(ctx, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true}, runner, slog.New(slog.DiscardHandler))
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("finalizer runner did not start")
	}
	cancel()
	waited := make(chan struct{})
	go func() { wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return after shutdown")
	}
}

func TestStartContentSearchIndexFinalizeDisabledRunsNothing(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	var logs strings.Builder
	wait := maintenance.StartContentSearchIndexFinalize(context.Background(), maintenance.ContentSearchIndexFinalizeConfig{Enabled: false}, runner,
		slog.New(slog.NewTextHandler(&logs, nil)))
	wait()
	select {
	case <-runner.started:
		t.Fatal("disabled finalizer runner started")
	default:
	}
	if !strings.Contains(logs.String(), "content_search_index_finalize.disabled") {
		t.Fatalf("disabled log = %q, want event content_search_index_finalize.disabled", logs.String())
	}
}

// TestRunWiresTheContentSearchIndexFinalizeIntoTheShutdownOrder pins the
// wiring the helper tests cannot reach (#9964): run must start the finalizer,
// and the shutdown defer that begins with stop() must wait for it, so it stops
// before the deferred database close (registered earlier, so run later).
func TestRunWiresTheContentSearchIndexFinalizeIntoTheShutdownOrder(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := extractFuncBody(string(source), "func Run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	startAt := strings.Index(body, "maintenance.StartContentSearchIndexFinalize(")
	if startAt == -1 {
		t.Fatal("run does not call maintenance.StartContentSearchIndexFinalize(: the content search index finalizer is never started")
	}
	if dbClose := strings.Index(body, "defer func() { _ = db.Close() }()"); dbClose == -1 || dbClose > startAt {
		t.Fatal("the database close defer must be registered before the finalizer starts, so it runs after the finalizer stops")
	}
	const deferHead = "defer func() {\n\t\tstop()\n"
	start := strings.Index(body, deferHead)
	if start == -1 {
		t.Fatalf("run has no shutdown defer that begins with stop():\n%s", deferHead)
	}
	block := body[start:]
	if end := strings.Index(block, "\n\t}()"); end != -1 {
		block = block[:end]
	}
	if !strings.Contains(block, "waitContentSearchIndexFinalize()") {
		t.Fatalf("the shutdown defer does not call waitContentSearchIndexFinalize() after stop():\n%s", block)
	}
}

func TestLoadDelegatedAdminAccounts(t *testing.T) {
	t.Parallel()

	t.Run("nil getenv returns nil without error", func(t *testing.T) {
		t.Parallel()
		got, err := loadDelegatedAdminAccounts(nil)
		if err != nil {
			t.Fatalf("loadDelegatedAdminAccounts(nil) error = %v, want nil", err)
		}
		if got != nil {
			t.Fatalf("loadDelegatedAdminAccounts(nil) = %v, want nil", got)
		}
	})

	for _, tc := range []struct {
		name string
		raw  string
		want map[string]struct{}
	}{
		{"unset returns nil", "", nil},
		{"whitespace-only returns nil", "  \t\n ", nil},
		{"single canonical account", "111111111111", map[string]struct{}{"111111111111": {}}},
		{"leading-zero canonical account", "000000000001", map[string]struct{}{"000000000001": {}}},
		{"all-nines boundary account", "999999999999", map[string]struct{}{"999999999999": {}}},
		{
			"comma-separated with spaces and duplicates",
			" 111111111111 , 222222222222 , 111111111111 , 000000000009 ",
			map[string]struct{}{
				"111111111111": {},
				"222222222222": {},
				"000000000009": {},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadDelegatedAdminAccounts(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return tc.raw
				}
				return ""
			})
			if err != nil {
				t.Fatalf("loadDelegatedAdminAccounts(%q) error = %v, want nil", tc.raw, err)
			}
			if !maps.Equal(got, tc.want) {
				t.Fatalf("loadDelegatedAdminAccounts(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		raw     string
		badPart string
	}{
		{"short 5 digits", "12345", "12345"},
		{"short 11 digits", "12345678901", "12345678901"},
		{"long 13 digits", "1234567890123", "1234567890123"},
		{"all zeros", "000000000000", "000000000000"},
		{"alpha first char", "a11111111111", "a11111111111"},
		{"alpha last char", "11111111111a", "11111111111a"},
		{"slash below zero ascii", "111111/11111", "111111/11111"},
		{"colon above nine ascii", "111111:11111", "111111:11111"},
		{"plus sign", "+11111111111", "+11111111111"},
		{"empty middle segment", "111111111111,,222222222222", ""},
		{"whitespace middle segment", "111111111111,   ,222222222222", "   "},
		{"trailing comma", "111111111111,", ""},
		{"leading comma", ",111111111111", ""},
		{"lone comma", ",", ""},
		{"valid then invalid", "111111111111,not-an-account", "not-an-account"},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadDelegatedAdminAccounts(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return tc.raw
				}
				return ""
			})
			if err == nil {
				t.Fatalf("loadDelegatedAdminAccounts(%q) = %v, want error", tc.raw, got)
			}
			if !strings.Contains(err.Error(), delegatedAdminAccountsEnv) {
				t.Fatalf("error %q does not name %s", err.Error(), delegatedAdminAccountsEnv)
			}
			if tc.badPart != "" && !strings.Contains(err.Error(), tc.badPart) {
				t.Fatalf("error %q does not name offending segment %q", err.Error(), tc.badPart)
			}
		})
	}
}

type delegatedAdminFindingWiringDB struct {
	fakeReducerDB
	scopeID      string
	generationID string
	findingAcct  string
}

func (f *delegatedAdminFindingWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if strings.Contains(query, "FROM fact_records") {
		payload, err := json.Marshal(map[string]any{
			"provider":       "aws",
			"source_service": "guardduty",
			"account_id":     f.findingAcct,
			"region":         "us-east-1",
			"finding_id":     "gd-delegated-wiring",
			"dedup_key":      "dk-delegated-wiring",
			"finding_type":   "Recon:EC2/Portscan",
			"severity_label": "HIGH",
			"record_state":   "ACTIVE",
		})
		if err != nil {
			return nil, err
		}
		return &crossScopeReadinessRows{rows: [][]any{{
			"fact-delegated-1",
			f.scopeID,
			f.generationID,
			cloud.SecurityFindingFactKind,
			"aws/guardduty/gd-delegated-wiring",
			"",
			"cloud_security_finding",
			int64(1),
			facts.SourceConfidenceReported,
			"aws",
			"aws/guardduty/gd-delegated-wiring",
			"",
			"",
			time.Now().UTC(),
			false,
			payload,
		}}}, nil
	}
	if strings.Contains(query, "FROM incident_finding_keys") {
		return &fakeEmptyRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

type recordingDelegatedGraphExecutor struct {
	mu    sync.Mutex
	stmts []sourcecypher.Statement
}

func (e *recordingDelegatedGraphExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stmts = append(e.stmts, stmt)
	return nil
}

func (e *recordingDelegatedGraphExecutor) wroteFindingMerge() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, stmt := range e.stmts {
		if strings.Contains(stmt.Cypher, "MERGE (f:CloudSecurityFinding") {
			return true
		}
	}
	return false
}

// TestBuildReducerServiceWiresDelegatedAdminAccounts pins the startup seam:
// ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS reaches the cloud security finding handler
// in the registry (admitting foreign findings only for listed admin accounts),
// defaults to deny when unset, and fails startup on invalid values.
func TestBuildReducerServiceWiresDelegatedAdminAccounts(t *testing.T) {
	t.Parallel()

	const (
		adminAcct  = "111111111111"
		memberAcct = "222222222222"
		adminScope = "aws:111111111111:us-east-1:guardduty"
		// fakeReducerDB reports "generation-456" as the active generation.
		genID = "generation-456"
	)

	t.Run("invalid env fails startup", func(t *testing.T) {
		t.Parallel()
		database := &fakeReducerTransactionalDB{}
		_, err := buildReducerService(
			context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(database), stubCypherReader{}, &recordingEdgeGraphReader{},
			obligationConsumerDisabledGetenv(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return adminAcct + ",bad"
				}
				return ""
			}),
			nil, nil, nil, nil,
		)
		if err == nil || !strings.Contains(err.Error(), delegatedAdminAccountsEnv) {
			t.Fatalf("buildReducerService() error = %v, want error naming %s", err, delegatedAdminAccountsEnv)
		}
	})

	runIntent := func(t *testing.T, envVal string) (reducercontract.Result, *recordingDelegatedGraphExecutor, error) {
		t.Helper()
		database := &delegatedAdminFindingWiringDB{
			scopeID:      adminScope,
			generationID: genID,
			findingAcct:  memberAcct,
		}
		graphExec := &recordingDelegatedGraphExecutor{}
		service, err := buildReducerService(
			context.Background(), database, graphExec, stubCypherExecutor{},
			intentsstore.NewSharedIntentStore(database), stubCypherReader{}, &recordingEdgeGraphReader{},
			obligationConsumerDisabledGetenv(func(key string) string {
				if key == delegatedAdminAccountsEnv {
					return envVal
				}
				return ""
			}),
			nil, nil, nil, nil,
		)
		if err != nil {
			t.Fatalf("buildReducerService(%q) error = %v, want nil", envVal, err)
		}
		now := time.Now().UTC()
		res, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
			IntentID:        "delegated-admin-wiring",
			Domain:          reducer.DomainCloudSecurityFindingMaterialization,
			ScopeID:         adminScope,
			GenerationID:    genID,
			SourceSystem:    "aws",
			Cause:           "facts projected",
			AttemptCount:    2,
			RelatedScopeIDs: []string{adminScope},
			EnqueuedAt:      now,
			AvailableAt:     now,
			Status:          reducer.IntentStatusPending,
		})
		return res, graphExec, execErr
	}

	t.Run("unset allowlist quarantines foreign finding", func(t *testing.T) {
		t.Parallel()
		res, graphExec, err := runIntent(t, "")
		if err != nil {
			t.Fatalf("Execute() error = %v, want nil (quarantined foreign finding skips cloudposture write)", err)
		}
		if got := res.SubSignals["input_invalid_facts"]; got != 1 {
			t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
		}
		if res.CanonicalWrites != 0 {
			t.Fatalf("CanonicalWrites = %d, want 0", res.CanonicalWrites)
		}
		if graphExec.wroteFindingMerge() {
			t.Fatal("unexpected CloudSecurityFinding MERGE write when ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS is unset")
		}
	})

	t.Run("allowlisted admin account admits foreign finding", func(t *testing.T) {
		t.Parallel()
		_, graphExec, err := runIntent(t, adminAcct)
		if err != nil && !strings.Contains(err.Error(), "cloudposture store requires a transactional database") {
			t.Fatalf("Execute() error = %v, want nil or non-tx cloudposture stub error", err)
		}
		if !graphExec.wroteFindingMerge() {
			t.Fatal("expected CloudSecurityFinding MERGE write for allowlisted delegated-admin account")
		}
	})
}

// TestBuildReducerServiceWiresCodeownersAndSubmodulePinEdgeWriters guards
// against codex P1 finding on #5420/#5419: the production
// reducer.DefaultHandlers{...} literal in buildReducerService omitted
// CodeownersOwnershipEdgeWriter and SubmodulePinEdgeWriter, so both domain
// handlers' EdgeWriter nil guard tripped on every generation and dead-lettered
// every codeowners/submodule intent. That guard runs before the handler ever
// touches FactLoader, so exercising it through the actual production
// buildReducerService wiring (not a hand-populated DefaultHandlers literal)
// and asserting the returned error is not the nil-EdgeWriter sentinel proves
// the field is wired, without requiring the fake DB below to stub the
// fact_records query shape the handler would reach next.
func TestBuildReducerServiceWiresCodeownersAndSubmodulePinEdgeWriters(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), db, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(db), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	for _, tc := range []struct {
		domain          reducercontract.Domain
		nilWriterErrMsg string
	}{
		{domain: reducer.DomainCodeownersOwnership, nilWriterErrMsg: "codeowners ownership materialization edge writer is required"},
		{domain: reducer.DomainSubmodulePin, nilWriterErrMsg: "submodule pin materialization edge writer is required"},
	} {
		t.Run(string(tc.domain), func(t *testing.T) {
			intent := reducercontract.Intent{
				IntentID:        "intent-" + string(tc.domain),
				ScopeID:         "scope-123",
				GenerationID:    "generation-456",
				SourceSystem:    "git",
				Domain:          tc.domain,
				Cause:           "shared follow-up",
				EntityKeys:      []string{"repo-a"},
				RelatedScopeIDs: []string{"scope-123"},
				EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
				AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
				Status:          reducer.IntentStatusPending,
			}

			_, execErr := service.Executor.Execute(context.Background(), intent)
			if execErr != nil && strings.Contains(execErr.Error(), tc.nilWriterErrMsg) {
				t.Fatalf("Executor.Execute() error = %v, want an error other than the nil-EdgeWriter sentinel %q", execErr, tc.nilWriterErrMsg)
			}
		})
	}
}

// TestNewReducerFactStoreCarriesInstrumentsAndLogger is the #9991 F1
// regression: the reducer FactStore was built without a logger, so the
// manifest delta-union WARN for a refused base or a scope mismatch never
// reached an operator. Both the plain and the identity-cache stores must carry
// the process instruments and logger.
func TestNewReducerFactStoreCarriesInstrumentsAndLogger(t *testing.T) {
	t.Parallel()

	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	cache, err := liveness.NewIdentityEpochCache(instruments, 0)
	if err != nil {
		t.Fatalf("NewIdentityEpochCache: %v", err)
	}
	for name, cache := range map[string]*liveness.IdentityEpochCache{
		"plain":          nil,
		"identity cache": cache,
	} {
		store := newReducerFactStore(postgres.SQLDB{}, cache, instruments, logger)
		if store.Instruments() != instruments {
			t.Fatalf("%s store instruments = %p, want the process instruments", name, store.Instruments())
		}
		if store.Logger() != logger {
			t.Fatalf("%s store logger = %p, want the process logger", name, store.Logger())
		}
	}
}

type recordingLateralAndLogsCypherExecutor struct {
	mu    sync.Mutex
	stmts []sourcecypher.Statement
}

func (r *recordingLateralAndLogsCypherExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stmts = append(r.stmts, stmt)
	return nil
}

func (r *recordingLateralAndLogsCypherExecutor) hasStatement(cypher, evidenceSource string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, stmt := range r.stmts {
		if stmt.Cypher == cypher && stmt.Parameters["evidence_source"] == evidenceSource {
			return true
		}
	}
	return false
}

type readyLateralAndLogsWiringDB struct {
	fakeReducerDB
}

func (f *readyLateralAndLogsWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "FROM graph_projection_phase_state") {
		return &fakeExistsRows{value: true}, nil
	}
	if strings.Contains(query, "FROM projected_source_edge") {
		return &fakeEmptyRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

func TestBuildReducerServiceWiresLateralAndBundledRulePackWriters(t *testing.T) {
	t.Parallel()

	// Structural check: canonicalGraphWriters constructs the Phase 2 lateral
	// writer and the generic rule-pack writers, and NewDefaultRegistry attaches
	// them onto the wired handlers.
	writers := appgraph.NewCanonicalWritersWithGates(stubGraphExecutor{}, stubCypherReader{}, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.VPCLateralReachability == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates().VPCLateralReachability = nil, want non-nil")
	}
	if writers.GenericNode == nil || writers.GenericEdge == nil || writers.GenericNodeProperty == nil {
		t.Fatal("appgraph.NewCanonicalWritersWithGates() generic rule-pack writers must be non-nil")
	}

	reg, err := registry.NewDefaultRegistry(registry.DefaultHandlers{
		FactLoader:                      factstore.NewFactStore(nil),
		SecurityGroupReachabilityWriter: writers.SecurityGroupReachability,
		VPCLateralReachabilityWriter:    writers.VPCLateralReachability,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	sgDef, ok := reg.Definition(reducer.DomainSecurityGroupReachabilityMaterialization)
	if !ok {
		t.Fatalf("missing domain %s", reducer.DomainSecurityGroupReachabilityMaterialization)
	}
	sgHandler, ok := sgDef.Handler.(group.SecurityGroupReachabilityMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want secgroup.SecurityGroupReachabilityMaterializationHandler", sgDef.Handler)
	}
	if sgHandler.LateralWriter == nil {
		t.Fatal("SecurityGroupReachabilityMaterializationHandler.LateralWriter = nil, want non-nil")
	}

	// Production wiring proof: buildReducerService loads the embedded AWS pilot
	// rule packs and wires them onto rulepack.Handler backed by Generic* writers,
	// and drives LateralWriter retract on SecurityGroupReachabilityMaterializationHandler.
	database := &readyLateralAndLogsWiringDB{}
	recorder := &recordingLateralAndLogsCypherExecutor{}
	service, err := buildReducerService(
		context.Background(),
		database,
		recorder,
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	packs, err := loadRulePacks(func(string) string { return "" })
	if err != nil {
		t.Fatalf("loadRulePacks() error = %v", err)
	}
	defaultH := buildDefaultHandlers(defaultHandlersInput{
		database:                 database,
		factStore:                factstore.NewFactStore(database),
		graphWriters:             writers,
		projectedSourceEdgeStore: valueflow.NewProjectedSourceEdgeStore(database),
		rulePacks:                packs,
		getenv:                   func(string) string { return "" },
	})
	fullReg, err := registry.NewDefaultRegistry(defaultH)
	if err != nil {
		t.Fatalf("NewDefaultRegistry(with bundled rule packs) error = %v", err)
	}
	for _, domain := range []reducercontract.Domain{
		reducer.DomainEC2UsesProfileMaterialization,
		reducer.DomainIAMInstanceProfileRoleMaterialization,
		reducer.DomainS3ExternalPrincipalGrantMaterialization,
		reducer.DomainS3LogsToMaterialization,
		reducer.DomainEC2BlockDeviceKMSPostureMaterialization,
	} {
		def, ok := fullReg.Definition(domain)
		if !ok {
			t.Fatalf("bundled rule-pack domain %s not registered", domain)
		}
		if _, ok := def.Handler.(rulepack.Handler); !ok {
			t.Fatalf("domain %s handler type = %T, want rulepack.Handler", domain, def.Handler)
		}
	}

	now := time.Date(2026, time.December, 7, 21, 0, 0, 0, time.UTC)
	intent := reducercontract.Intent{
		IntentID:        "intent-wiring-" + string(reducer.DomainSecurityGroupReachabilityMaterialization),
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "aws_cloud",
		Domain:          reducer.DomainSecurityGroupReachabilityMaterialization,
		Cause:           "wiring verification",
		EntityKeys:      []string{"scope-123"},
		RelatedScopeIDs: []string{"scope-123"},
		AttemptCount:    2,
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducer.IntentStatusPending,
	}
	if _, execErr := service.Executor.Execute(context.Background(), intent); execErr != nil {
		t.Fatalf("service.Executor.Execute(%s) error = %v", intent.Domain, execErr)
	}

	if !recorder.hasStatement(awslateral.RetractVPCLateralReachabilityEdgesCypher, "reducer/vpc-lateral-reachability") {
		t.Fatal("production buildReducerService wiring did not invoke LateralWriter retract on SecurityGroupReachabilityMaterializationHandler")
	}
}

// TestBuildReducerServiceWiresRepositoryEdgeReader pins the production
// composition root for the #7285 stale-edge guard. The workload materialization
// handler keeps a nil RepositoryEdgeReader working (it falls back to the
// unguarded keep-list DELETE, which is correct but pays NornicDB#296 on every
// run), so no handler-level test notices buildReducerService dropping the
// RepositoryEdgeReader line. This drives a full-generation
// workload_materialization intent through the service buildReducerService
// returns and requires the graph reader it was given to serve the guard's
// DEFINES and EXPOSES_ENDPOINT reads for the retracting repository.
func TestBuildReducerServiceWiresRepositoryEdgeReader(t *testing.T) {
	t.Parallel()

	database := &repositoryEdgeReaderWiringDB{}
	graph := &recordingEdgeGraphReader{}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, graph,
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	_, execErr := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "repository-edge-reader-wiring",
		Domain:          reducer.DomainWorkloadMaterialization,
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-edge-api"},
		RelatedScopeIDs: []string{"repository:test-scope"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducer.IntentStatusPending,
	})
	if execErr != nil {
		t.Fatalf("Executor.Execute() error = %v, want nil", execErr)
	}

	for _, shape := range []string{":DEFINES]", ":EXPOSES_ENDPOINT]"} {
		if !graph.readForRepository(shape, "repo-edge-api") {
			t.Fatalf("no %s guard read for repo-edge-api reached the production graph reader: "+
				"buildReducerService dropped RepositoryEdgeReader, so #7285 retracts run the unguarded DELETE\n%s",
				shape, graph.describe())
		}
	}
}

// recordingEdgeGraphReader is a graph reader that records every read so the
// wiring test can tell which handler used it.
type recordingEdgeGraphReader struct {
	stubCypherReader
	mu    sync.Mutex
	calls []recordedEdgeRead
}

type recordedEdgeRead struct {
	cypher string
	params map[string]any
}

func (r *recordingEdgeGraphReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordedEdgeRead{cypher: cypher, params: params})
	return nil, nil
}

// readForRepository reports whether a recorded read matches shape and named
// repoID in its repo_ids parameter.
func (r *recordingEdgeGraphReader) readForRepository(shape, repoID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.calls {
		ids, _ := call.params["repo_ids"].([]string)
		if !strings.Contains(call.cypher, shape) {
			continue
		}
		for _, id := range ids {
			if id == repoID {
				return true
			}
		}
	}
	return false
}

func (r *recordingEdgeGraphReader) describe() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, call := range r.calls {
		b.WriteString("read: " + strings.Join(strings.Fields(call.cypher), " ") + "\n")
	}
	return b.String()
}

// repositoryEdgeReaderWiringDB serves one full-generation repository fact and
// nothing else, so workload materialization takes its zero-candidate path and
// retracts every stale repository edge for that repository.
type repositoryEdgeReaderWiringDB struct {
	fakeReducerDB
}

func (f *repositoryEdgeReaderWiringDB) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	if strings.Contains(query, "FROM fact_records\n") {
		payload, err := json.Marshal(map[string]any{"graph_id": "repo-edge-api", "name": "edge-api"})
		if err != nil {
			panic(err)
		}
		return &crossScopeReadinessRows{rows: [][]any{
			deployableUnitQuiescenceFactRow("fact-repository", "repository", "repo-edge-api", payload, time.Now().UTC()),
		}}, nil
	}
	if strings.Contains(query, "FROM resolved_relationships") {
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// TestBuildReducerServiceKeepsScopeWorkloadsForForeignKeyedIntent pins the
// production composition root for the #7285 scope-wide keep-list (arbiter
// option B). A workload_materialization intent whose entity keys name a
// repository outside its scope (a repo_dependency or deployment_mapping
// replay) writes nothing for the scope's repository, but it still retracts
// for every full-generation repository in the scope. Its keep-list must be
// the scope generation's admitted workloads, so the production service must
// read the guard and issue no DELETE for the current DEFINES edge. A
// composition root that wires an input loader without scope truth skips the
// retract instead, which this test also catches: no guard read happens.
func TestBuildReducerServiceKeepsScopeWorkloadsForForeignKeyedIntent(t *testing.T) {
	t.Parallel()

	workloadID := workloadid.NewWorkloadID("repo-edge-api", "edge-api").String()
	graph := &scopeKeepEdgeGraphReader{definesTarget: workloadID}
	executor := &scopeKeepRecordingExecutor{}
	service, err := buildReducerService(
		context.Background(), &scopeKeepWiringDB{}, stubGraphExecutor{}, executor,
		intentsstore.NewSharedIntentStore(&scopeKeepWiringDB{}), stubCypherReader{}, graph,
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	now := time.Now().UTC()
	if _, err := service.Executor.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "scope-keep-wiring",
		Domain:          reducer.DomainWorkloadMaterialization,
		ScopeID:         "repository:test-scope",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Cause:           "repo dependency replay",
		EntityKeys:      []string{"repo:repo-somewhere-else"},
		RelatedScopeIDs: []string{"repository:test-scope"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducer.IntentStatusPending,
	}); err != nil {
		t.Fatalf("Executor.Execute() error = %v, want nil", err)
	}

	if !graph.readDefines() {
		t.Fatal("no DEFINES guard read reached the production graph reader: the production input " +
			"loader supplied no scope truth, so the #7285 retract was skipped")
	}
	if deletes := executor.definesDeletes(); len(deletes) > 0 {
		t.Fatalf("foreign-keyed intent deleted the scope's current DEFINES edge to %s: %d DELETE statement(s)\n%s",
			workloadID, len(deletes), strings.Join(deletes, "\n"))
	}
}

// scopeKeepEdgeGraphReader answers the retract guard's DEFINES read with one
// current edge from repo-edge-api to definesTarget.
type scopeKeepEdgeGraphReader struct {
	stubCypherReader
	definesTarget string
	mu            sync.Mutex
	defines       bool
}

func (r *scopeKeepEdgeGraphReader) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if !strings.Contains(cypher, ":DEFINES]") {
		return nil, nil
	}
	r.mu.Lock()
	r.defines = true
	r.mu.Unlock()
	return []map[string]any{{"repo_id": "repo-edge-api", "target_id": r.definesTarget}}, nil
}

func (r *scopeKeepEdgeGraphReader) readDefines() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.defines
}

// scopeKeepRecordingExecutor records every DEFINES delete the workload
// materializer sends.
type scopeKeepRecordingExecutor struct {
	mu      sync.Mutex
	deletes []string
}

func (e *scopeKeepRecordingExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	cypher := stmt.Cypher
	if strings.Contains(cypher, ":DEFINES]") && strings.Contains(cypher, "DELETE rel") {
		e.mu.Lock()
		e.deletes = append(e.deletes, strings.Join(strings.Fields(cypher), " "))
		e.mu.Unlock()
	}
	return nil
}

func (e *scopeKeepRecordingExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	for _, statement := range statements {
		if err := e.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (e *scopeKeepRecordingExecutor) definesDeletes() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.deletes...)
}

// scopeKeepWiringDB serves one full-generation repository with an admitted
// workload candidate: an ArgoCD Application declaring a Deployment.
type scopeKeepWiringDB struct {
	fakeReducerDB
}

func (f *scopeKeepWiringDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "FROM fact_records\n") {
		now := time.Now().UTC()
		return &crossScopeReadinessRows{rows: [][]any{
			deployableUnitQuiescenceFactRow("fact-repository", "repository", "repo-edge-api",
				scopeKeepJSON(map[string]any{"graph_id": "repo-edge-api", "name": "edge-api"}), now),
			deployableUnitQuiescenceFactRow("fact-application", "file", "repo-edge-api/deploy/application.yaml",
				scopeKeepJSON(map[string]any{
					"repo_id": "repo-edge-api", "relative_path": "deploy/application.yaml",
					"artifact_type": "argocd", "language": "yaml",
					"parsed_file_data": map[string]any{"k8s_resources": []any{
						map[string]any{"kind": "Deployment", "namespace": "prod"},
					}},
				}), now),
		}}, nil
	}
	// The restricted fused read (#10877) must match before the generic
	// generation-status branch: its blocking CTE also queries
	// relationship_generations with an active-status filter.
	if strings.Contains(query, "blocking AS MATERIALIZED") {
		return &scopeKeepFenceRows{}, nil
	}
	if strings.Contains(query, "WITH fence AS MATERIALIZED") {
		return &scopeKeepFenceRows{}, nil
	}
	if strings.Contains(query, "FROM relationship_generations") && strings.Contains(query, "status = 'active'") {
		return &fakeExistsRows{value: true}, nil
	}
	if strings.Contains(query, "FROM resolved_relationships") {
		return &crossScopeReadinessRows{}, nil
	}
	return f.fakeReducerDB.QueryContext(ctx, query, args...)
}

// scopeKeepFenceRows is the fused corpus-fence read for a complete corpus
// with no resolved relationship: one LEFT JOIN filler row, complete = true.
// On the restricted read (#10877) the verdict is followed by the
// verdict-time blocking set and, on the fingerprinted statement, the input
// fingerprint; the fixture answers with no blocking scopes and an empty
// fingerprint.
type scopeKeepFenceRows struct{ read bool }

func (r *scopeKeepFenceRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *scopeKeepFenceRows) Scan(dest ...any) error {
	// The fixture serves exactly the three fused shapes the store scans:
	// the global read (verdict + 10 resolved columns) and the restricted
	// read without (verdict + blocking + 10) and with (verdict + blocking
	// + fingerprint + 10) the fingerprint. Any other width is a shape
	// drift the fixture must surface, not absorb.
	switch len(dest) {
	case 11, 12, 13:
	default:
		return fmt.Errorf("scan: destination count %d, want a fused fence width (11, 12, or 13)", len(dest))
	}
	complete, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("scan: fence verdict dest %T, want *bool", dest[0])
	}
	*complete = true
	// The filler row carries no resolved relationship, so every column
	// dest takes its zero value; the store discards the row on the NULL
	// relationship_type.
	for _, d := range dest[1:] {
		switch target := d.(type) {
		case *array.StringArray:
			*target = array.StringArray{}
		case *string:
			*target = ""
		case *sql.NullString:
			*target = sql.NullString{}
		case *float64:
			*target = 0
		case *int:
			*target = 0
		case *[]byte:
			*target = nil
		default:
			return fmt.Errorf("scan: fence column dest %T is not a resolved column the fixture serves", d)
		}
	}
	return nil
}

func (r *scopeKeepFenceRows) Err() error   { return nil }
func (r *scopeKeepFenceRows) Close() error { return nil }

func scopeKeepJSON(value map[string]any) []byte {
	payload, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return payload
}

func TestSearchLeafStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	_ = pgsearch.NewEshuSearchDocumentStore(database)
	_ = pgsearch.NewEshuSearchDocumentPendingStore(database)
}

func TestBuildReducerServiceWiresSearchVectorBuildRunnerWhenLocalHashConfigured(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == searchembedruntime.EnvLocalEmbedder {
				return "hash"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	runner := service.SearchVectorBuildRunner
	if runner == nil {
		t.Fatal("buildReducerService() search vector build runner = nil, want local hash vector builder")
	}
	if got, want := runner.Config.ProviderProfileID, searchembedruntime.LocalProviderProfileID; got != want {
		t.Fatalf("ProviderProfileID = %q, want %q", got, want)
	}
	if got, want := runner.Config.EmbeddingModelID, searchembedruntime.LocalEmbeddingModelID; got != want {
		t.Fatalf("EmbeddingModelID = %q, want %q", got, want)
	}
	if runner.ReadyPublisher == nil {
		t.Fatal("buildReducerService() search vector build runner ReadyPublisher = nil, want the search_vector_ready watermark publisher (#4673)")
	}
}

func TestBuildReducerServiceWiresSearchVectorBuildRunnerWhenProviderProfileConfigured(t *testing.T) {
	t.Parallel()

	raw := `{"profiles":[{"profile_id":"semantic-search-default","provider_kind":"openai_compatible","credential_source":{"kind":"cloud_workload_identity"},"model_id":"search-embed-v1","embedding_dimensions":3,"endpoint_profile_id":"https://provider.example","source_classes":["search_documents"],"source_policy_configured":true}]}`
	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			switch key {
			case "ESHU_SEMANTIC_PROVIDER_PROFILES_JSON":
				return raw
			case "ESHU_SEMANTIC_EXTRACTION_POLICY_JSON":
				return `{"policy_id":"semantic-search","enabled":true,"egress":{"mode":"restricted","semantic_providers":[{"provider_profile_id":"semantic-search-default","source_classes":["search_documents"],"decision":"allow"}]},"rules":[{"rule_id":"search-default","provider_profile_id":"semantic-search-default","source_classes":["search_documents"],"scopes":[{"kind":"repository","id":"local"}],"source_allowlist":[{"kind":"all","value":"*"}],"settings":{"limits":{"max_chunk_bytes":8192,"max_tokens_per_chunk":2048,"max_daily_tokens":100000},"redaction":{"mode":"strict","policy_ref":"search-redaction-v1"},"retention":{"posture":"metadata_only","prompt":"none","response":"hash_only"}}}]}`
			default:
				return ""
			}
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	runner := service.SearchVectorBuildRunner
	if runner == nil {
		t.Fatal("buildReducerService() search vector build runner = nil, want provider vector builder")
	}
	if got, want := runner.Config.ProviderProfileID, "semantic-search-default"; got != want {
		t.Fatalf("ProviderProfileID = %q, want %q", got, want)
	}
	if got, want := runner.Config.EmbeddingModelID, "search-embed-v1"; got != want {
		t.Fatalf("EmbeddingModelID = %q, want %q", got, want)
	}
}

func TestLoadSecretLinesRepairConfig(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		env     map[string]string
		want    secretLinesRepairConfig
		wantErr string
	}{
		{"defaults on", nil, secretLinesRepairConfig{Enabled: true, PollInterval: 30 * time.Second}, ""},
		{"disabled", map[string]string{"ESHU_SECRET_LINES_REPAIR_ENABLED": "false"}, secretLinesRepairConfig{Enabled: false, PollInterval: 30 * time.Second}, ""},
		{"poll", map[string]string{"ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL": "5s"}, secretLinesRepairConfig{Enabled: true, PollInterval: 5 * time.Second}, ""},
		{"bad bool", map[string]string{"ESHU_SECRET_LINES_REPAIR_ENABLED": "maybe"}, secretLinesRepairConfig{}, "ESHU_SECRET_LINES_REPAIR_ENABLED"},
		{"bad duration", map[string]string{"ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL": "soon"}, secretLinesRepairConfig{}, "ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL"},
		{"too short", map[string]string{"ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL": "100ms"}, secretLinesRepairConfig{}, "ESHU_SECRET_LINES_REPAIR_POLL_INTERVAL"},
	}
	for _, tc := range cases {
		got, err := loadSecretLinesRepairConfig(func(key string) string { return tc.env[key] })
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want one naming %s", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

// fakeRepairRunner records that Run started and blocks until its context ends.
type fakeRepairRunner struct{ started chan struct{} }

func (f fakeRepairRunner) Run(ctx context.Context) error {
	close(f.started)
	<-ctx.Done()
	return nil
}

func TestStartSecretLinesRepairRunsUntilShutdown(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	wait := startSecretLinesRepair(ctx, secretLinesRepairConfig{Enabled: true}, runner, slog.New(slog.DiscardHandler))
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("repair runner did not start")
	}
	cancel()
	waited := make(chan struct{})
	go func() { wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return after shutdown")
	}
}

func TestStartSecretLinesRepairDisabledRunsNothing(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	var logs strings.Builder
	wait := startSecretLinesRepair(context.Background(), secretLinesRepairConfig{Enabled: false}, runner,
		slog.New(slog.NewTextHandler(&logs, nil)))
	wait()
	select {
	case <-runner.started:
		t.Fatal("disabled repair runner started")
	default:
	}
	if !strings.Contains(logs.String(), "legacy scan") {
		t.Fatalf("disabled log = %q, want it to say reads stay on the legacy scan", logs.String())
	}
}

// TestRunWiresTheSecretLinesRepairIntoTheShutdownOrder pins the wiring that the
// helper-level tests cannot reach (#8833 PR2b review F3): run must start the
// repair, and its shutdown defer must, after stop(), wait for the repair
// before closing the dedicated lock pool, and only then reach the waits and
// the database close that follow. A repair that outlives the pool it pins a
// connection from, or that is never started, fails here.
func TestRunWiresTheSecretLinesRepairIntoTheShutdownOrder(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := extractFuncBody(string(source), "func Run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	if !strings.Contains(body, "startSecretLinesRepair(") {
		t.Fatal("run does not call startSecretLinesRepair(: the secret-lines repair is never started")
	}
	const deferHead = "defer func() {\n\t\tstop()\n"
	start := strings.Index(body, deferHead)
	if start == -1 {
		t.Fatalf("run has no shutdown defer that begins with stop():\n%s", deferHead)
	}
	block := body[start:]
	if end := strings.Index(block, "\n\t}()"); end != -1 {
		block = block[:end]
	}
	wait := strings.Index(block, "waitSecretLinesRepair()")
	closePool := strings.Index(block, "closeSecretLinesLockPool(")
	if wait == -1 {
		t.Fatalf("the shutdown defer does not call waitSecretLinesRepair() after stop():\n%s", block)
	}
	if closePool == -1 || closePool < wait {
		t.Fatalf("the shutdown defer must close the dedicated lock pool (closeSecretLinesLockPool) after waitSecretLinesRepair():\n%s", block)
	}
}

// repairerCall matches the lines.NewRepairer( call in run and captures its
// first two arguments: the shared database and the lock Conner.
var repairerCall = regexp.MustCompile(`lines\.NewRepairer\(\s*([^,]+(?:\{[^}]*\})?),\s*([A-Za-z_][A-Za-z0-9_.]*)\s*,`)

// TestRunGivesTheRepairerItsDedicatedLockPool pins the Conner argument that the
// secret/lines pool-of-one test cannot reach (#8833 PR2b review F9): run must
// build the Repairer with the pool opened by openSecretLinesLockPool, never the
// shared db. With the shared pool the lock pins the only connection of a
// ESHU_POSTGRES_MAX_OPEN_CONNS=1 reducer and Finalize waits on it forever.
func TestRunGivesTheRepairerItsDedicatedLockPool(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := extractFuncBody(string(source), "func Run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	match := repairerCall.FindStringSubmatch(body)
	if match == nil {
		t.Fatal("run has no lines.NewRepairer(<database>, <lock pool>, ...) call")
	}
	lockArg := match[2]
	if lockArg == "db" || strings.Contains(match[1], lockArg) {
		t.Fatalf("lines.NewRepairer's lock Conner is %q, the shared pool: the lock would pin the only connection of a pool of one", lockArg)
	}
	definition := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(lockArg) + `,\s*err\s*:?=\s*openSecretLinesLockPool\(`)
	if !definition.MatchString(body) {
		t.Fatalf("the Repairer's lock Conner %q is not the result of openSecretLinesLockPool(", lockArg)
	}
}

func TestNewReducerProjectionStoresWiresRelationshipStore(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	stores := newReducerProjectionStores(db, nil, nil, clock.NowFunc(time.Now), nil, nil)
	if _, ok := any(stores.relationshipStore).(*pgrel.RelationshipStore); !ok || stores.relationshipStore == nil {
		t.Fatalf("relationshipStore = %T (%v), want non-nil *relationship.RelationshipStore", stores.relationshipStore, stores.relationshipStore)
	}
	coreHandlers := buildCoreDefaultHandlers(defaultHandlersInput{
		database:                  db,
		getenv:                    func(string) string { return "" },
		relationshipStore:         stores.relationshipStore,
		factStore:                 stores.factStore,
		graphProjectionStateStore: stores.graphProjectionStateStore,
	})
	duc, ok := coreHandlers.DeployableUnitCorrelationHandler.(reducercorr.DeployableUnitCorrelationHandler)
	if !ok {
		t.Fatalf("DeployableUnitCorrelationHandler = %T, want DeployableUnitCorrelationHandler", coreHandlers.DeployableUnitCorrelationHandler)
	}
	if _, ok := duc.ResolvedLoader.(*pgrel.RelationshipStore); !ok {
		t.Fatalf("ResolvedLoader = %T, want *relationship.RelationshipStore", duc.ResolvedLoader)
	}
}

func TestBuildReducerServiceWiresCollectorEvidenceSummaryStore(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	maintainer := service.CollectorEvidenceSummaryMaintainer
	if maintainer == nil {
		t.Fatal("CollectorEvidenceSummaryMaintainer = nil, want non-nil")
	}
	for name, seam := range map[string]any{
		"Rebuilder":     maintainer.Rebuilder,
		"Refresher":     maintainer.Refresher,
		"Freshness":     maintainer.Freshness,
		"FullFreshness": maintainer.FullFreshness,
	} {
		store, ok := seam.(collectorstore.CollectorEvidenceSummaryStore)
		if !ok {
			t.Fatalf("CollectorEvidenceSummaryMaintainer.%s = %T, want collector.CollectorEvidenceSummaryStore", name, seam)
		}
		if store.DB != database {
			t.Fatalf("CollectorEvidenceSummaryMaintainer.%s.DB = %v, want %v", name, store.DB, database)
		}
	}
}

func TestBuildDefaultHandlersWiresServiceEvidenceStores(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	stores := newReducerProjectionStores(database, nil, nil, clock.NowFunc(time.Now), nil, nil)
	h := buildDefaultHandlers(defaultHandlersInput{
		database:                  database,
		getenv:                    func(string) string { return "" },
		relationshipStore:         stores.relationshipStore,
		factStore:                 stores.factStore,
		graphProjectionStateStore: stores.graphProjectionStateStore,
	})
	if _, ok := h.ECSBindingDeclarationCensus.(serviceevidence.ECSBindingDeclarationCensusStore); !ok {
		t.Fatalf("ECSBindingDeclarationCensus = %T, want serviceevidence.ECSBindingDeclarationCensusStore", h.ECSBindingDeclarationCensus)
	}
	if _, ok := h.ServiceVulnerabilityAdvisoryLoader.(serviceevidence.ServiceVulnerabilityAdvisoryLoader); !ok {
		t.Fatalf("ServiceVulnerabilityAdvisoryLoader = %T, want serviceevidence.ServiceVulnerabilityAdvisoryLoader", h.ServiceVulnerabilityAdvisoryLoader)
	}
}
