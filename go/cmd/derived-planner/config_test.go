// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedreach "github.com/eshu-hq/eshu/go/internal/workflow/planner/reachability"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerability"
	coordvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerabilityintel"
)

func TestLoadPlannerConfig(t *testing.T) {
	t.Parallel()

	envMap := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	t.Run("valid minimal config uses default 30s interval", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadPlannerConfig(envMap(map[string]string{
			"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://127.0.0.1:8090/",
		}))
		if err != nil {
			t.Fatalf("loadPlannerConfig() error = %v", err)
		}
		if cfg.ClaimPlaneURL != "http://127.0.0.1:8090" {
			t.Fatalf("ClaimPlaneURL = %q, want http://127.0.0.1:8090", cfg.ClaimPlaneURL)
		}
		if cfg.ReconcileInterval != 30*time.Second {
			t.Fatalf("ReconcileInterval = %s, want 30s", cfg.ReconcileInterval)
		}
	})

	t.Run("custom reconcile interval and retention cutoff parsed", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadPlannerConfig(envMap(map[string]string{
			"ESHU_WORKFLOW_CLAIM_PLANE_URL":                "https://workflow.internal:8443",
			"ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "45s",
			"ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE": "72h",
		}))
		if err != nil {
			t.Fatalf("loadPlannerConfig() error = %v", err)
		}
		if cfg.ReconcileInterval != 45*time.Second {
			t.Fatalf("ReconcileInterval = %s, want 45s", cfg.ReconcileInterval)
		}
		if cfg.GenerationRetentionSoftCutoff != 72*time.Hour {
			t.Fatalf("GenerationRetentionSoftCutoff = %s, want 72h", cfg.GenerationRetentionSoftCutoff)
		}
		// Blank retention cutoff uses the default positive cutoff.
		defaultCutoff, err := parseGenerationRetentionSoftCutoff(envMap(map[string]string{}))
		if err != nil || defaultCutoff <= 0 {
			t.Fatalf("parseGenerationRetentionSoftCutoff(empty) = %s, %v; want positive default", defaultCutoff, err)
		}
		// Set-but-invalid or non-positive retention cutoff fails closed.
		for _, bad := range []string{"0s", "-5h", "bad"} {
			if _, err := loadPlannerConfig(envMap(map[string]string{
				"ESHU_WORKFLOW_CLAIM_PLANE_URL":                "http://localhost:8090",
				"ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE": bad,
			})); err == nil {
				t.Fatalf("loadPlannerConfig(retention=%q) succeeded, want fail-closed error", bad)
			}
		}
	})

	for _, tc := range []struct {
		name   string
		env    map[string]string
		secret string
	}{
		{name: "missing URL", env: map[string]string{}},
		{name: "credentials rejected without echoing secret", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://user:supersecret@localhost:8090"}, secret: "supersecret"},
		{name: "path rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090/v1"}},
		{name: "query rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090?a=1"}},
		{name: "fragment rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090#frag"}},
		{name: "non-http scheme rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "ftp://localhost:8090"}},
		{name: "non-positive interval rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "0s"}},
		{name: "bad duration rejected", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL": "not-a-duration"}},
		{name: "hosted tenant boundary fails closed without echoing value", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON": `{"tenant_id":"secret-tenant"}`}, secret: "secret-tenant"},
		{name: "hosted collector egress policy fails closed without echoing value", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON": `{"allow":"secret-egress"}`}, secret: "secret-egress"},
		{name: "hosted extension egress policy fails closed without echoing value", env: map[string]string{"ESHU_WORKFLOW_CLAIM_PLANE_URL": "http://localhost:8090", "ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON": `{"allow":"secret-ext"}`}, secret: "secret-ext"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := loadPlannerConfig(envMap(tc.env))
			if err == nil {
				t.Fatalf("loadPlannerConfig(%s) succeeded, want error", tc.name)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("error echoed secret %q: %v", tc.secret, err)
			}
		})
	}
}

func TestBuildVulnerabilityAdaptersAndObserver(t *testing.T) {
	t.Parallel()

	p := &derivedvuln.Planner{}
	buildVulnerabilityAdapters(nil, p)
	if p.OwnedPackageTargetReader == nil ||
		p.SlotProgressAdvancer == nil ||
		p.OSPackageAdvisoryTargetReader == nil ||
		p.SBOMComponentAdvisoryTargetReader == nil ||
		p.FindingCVEIDReader == nil ||
		p.NVDWindowCursorReader == nil ||
		p.GHSAWindowCursorReader == nil ||
		p.TargetRefreshProgressStore == nil ||
		p.OSVDeltaChangedNameReader == nil ||
		p.OSVDeltaStoredNameReader == nil ||
		p.OSVDeltaOwnedNameResolver == nil ||
		p.OSVDeltaReplanStore == nil ||
		p.NVDBaselineCheckpointReader == nil ||
		p.NVDBaselinePlanStore == nil ||
		p.NVDBaselineControlReader == nil ||
		p.NVDBaselineTripLatchStore == nil ||
		p.NVDBaselineTripSampler == nil ||
		p.NVDBaselineDrainStore == nil ||
		p.NVDBaselineTickMemory == nil {
		t.Fatal("buildVulnerabilityAdapters left one or more required ports nil")
	}

	if obs := claimPlaneRequestObserver(nil); obs != nil {
		t.Fatal("claimPlaneRequestObserver(nil) != nil")
	}
	inst, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	obs := claimPlaneRequestObserver(inst)
	if obs == nil {
		t.Fatal("claimPlaneRequestObserver(valid) == nil")
	}
	obs(context.Background(), "ListRuns", claimplane.ClaimPlaneOutcomeOK, 5*time.Millisecond)
}

type adapterProbeRows struct {
	namedStatus     sql.NullString
	effectiveID     sql.NullString
	effectiveStatus sql.NullString
	projectorFailed bool
	reducerFailed   bool
	reducerOpen     bool
	since           sql.NullTime
	drainedAt       sql.NullTime
	done            bool
}

func (r *adapterProbeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *adapterProbeRows) Scan(dest ...any) error {
	if len(dest) != 14 {
		return fmt.Errorf("expected 14 core-only drain columns, got %d", len(dest))
	}
	*dest[0].(*sql.NullString) = r.namedStatus
	*dest[1].(*sql.NullString) = r.effectiveID
	*dest[2].(*sql.NullString) = r.effectiveStatus
	*dest[3].(*bool) = r.projectorFailed
	*dest[4].(*bool) = r.reducerFailed
	*dest[5].(*bool) = r.reducerOpen
	*dest[6].(*sql.NullTime) = r.since
	*dest[7].(*sql.NullTime) = sql.NullTime{}
	*dest[8].(*sql.NullString) = sql.NullString{}
	*dest[9].(*sql.NullString) = sql.NullString{}
	*dest[10].(*sql.NullString) = sql.NullString{}
	*dest[11].(*sql.NullTime) = sql.NullTime{}
	*dest[12].(*bool) = false
	*dest[13].(*sql.NullTime) = r.drainedAt
	return nil
}

func (r *adapterProbeRows) Err() error   { return nil }
func (r *adapterProbeRows) Close() error { return nil }

type recordingAdapterTx struct {
	queries  []string
	rows     *adapterProbeRows
	queryErr error
}

func (t *recordingAdapterTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	t.queries = append(t.queries, query)
	return nil, nil
}

func (t *recordingAdapterTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	t.queries = append(t.queries, query)
	if strings.Contains(query, "set_config") {
		return &adapterProbeRows{done: true}, nil
	}
	if t.queryErr != nil {
		return nil, t.queryErr
	}
	return t.rows, nil
}

func (t *recordingAdapterTx) Commit() error   { return nil }
func (t *recordingAdapterTx) Rollback() error { return nil }

type recordingAdapterBeginner struct {
	tx *recordingAdapterTx
}

func (b recordingAdapterBeginner) Begin(context.Context) (db.Transaction, error) {
	return b.tx, nil
}

func TestNVDBaselineDrainStoreAdapterNeverQueriesWorkflowWorkItems(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	key := coordvuln.NVDBaselineDrainKey{
		ScopeID:      "vuln-intel://nvd/_baseline/nvdb-1/2002/0",
		GenerationID: "gen-1",
	}

	cases := []struct {
		name string
		rows adapterProbeRows
		want coordvuln.NVDBaselineDrainPhase
	}{
		{
			name: "projecting",
			rows: adapterProbeRows{
				namedStatus:     sql.NullString{String: "pending", Valid: true},
				effectiveID:     sql.NullString{String: "gen-1", Valid: true},
				effectiveStatus: sql.NullString{String: "pending", Valid: true},
				since:           sql.NullTime{Time: now.Add(-5 * time.Minute), Valid: true},
			},
			want: coordvuln.NVDBaselineDrainProjecting,
		},
		{
			name: "reducing",
			rows: adapterProbeRows{
				namedStatus:     sql.NullString{String: "active", Valid: true},
				effectiveID:     sql.NullString{String: "gen-1", Valid: true},
				effectiveStatus: sql.NullString{String: "active", Valid: true},
				reducerOpen:     true,
				since:           sql.NullTime{Time: now.Add(-5 * time.Minute), Valid: true},
			},
			want: coordvuln.NVDBaselineDrainReducing,
		},
		{
			name: "failed",
			rows: adapterProbeRows{
				namedStatus:     sql.NullString{String: "active", Valid: true},
				effectiveID:     sql.NullString{String: "gen-1", Valid: true},
				effectiveStatus: sql.NullString{String: "active", Valid: true},
				reducerFailed:   true,
				since:           sql.NullTime{Time: now.Add(-5 * time.Minute), Valid: true},
			},
			want: coordvuln.NVDBaselineDrainFailed,
		},
		{
			name: "drained",
			rows: adapterProbeRows{
				namedStatus:     sql.NullString{String: "active", Valid: true},
				effectiveID:     sql.NullString{String: "gen-1", Valid: true},
				effectiveStatus: sql.NullString{String: "active", Valid: true},
				drainedAt:       sql.NullTime{Time: now, Valid: true},
			},
			want: coordvuln.NVDBaselineDrainDrained,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rowsCopy := tc.rows
			tx := &recordingAdapterTx{rows: &rowsCopy}
			store := nvdBaselineDrainStore{beginner: recordingAdapterBeginner{tx: tx}}
			got, err := store.ReadNVDBaselineDrain(context.Background(), key)
			if err != nil {
				t.Fatalf("ReadNVDBaselineDrain() error = %v", err)
			}
			if got.Phase != tc.want {
				t.Fatalf("Phase = %q, want %q", got.Phase, tc.want)
			}
			for _, q := range tx.queries {
				if strings.Contains(strings.ToLower(q), "workflow_work_items") {
					t.Fatalf("derived-planner drain probe executed SQL referencing workflow_work_items (ADR-0001 violation): %s", q)
				}
			}
		})
	}

	t.Run("wraps timeout as NVDBaselineDrainTimeoutError", func(t *testing.T) {
		t.Parallel()
		tx := &recordingAdapterTx{queryErr: &pgconn.PgError{Code: "57014", Message: "statement timeout"}}
		store := nvdBaselineDrainStore{beginner: recordingAdapterBeginner{tx: tx}}
		_, err := store.ReadNVDBaselineDrain(context.Background(), key)
		var timeoutErr *coordvuln.NVDBaselineDrainTimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("err = %v, want *coordvuln.NVDBaselineDrainTimeoutError", err)
		}
	})
}

func TestBuildPlannerRegistryRegistersVulnerabilityAndReachability(t *testing.T) {
	t.Parallel()

	registry, tickReconcilers, err := buildPlannerRegistry(nil, plannerConfig{
		ClaimPlaneURL:                 "http://127.0.0.1:8090",
		ReconcileInterval:             30 * time.Second,
		GenerationRetentionSoftCutoff: 168 * time.Hour,
	}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildPlannerRegistry() error = %v", err)
	}
	if len(tickReconcilers) != 1 {
		t.Fatalf("tickReconcilers = %d, want 1", len(tickReconcilers))
	}
	for _, kind := range []scope.CollectorKind{
		scope.CollectorVulnerabilityIntelligence,
		scope.CollectorScannerWorker,
	} {
		planner, ok := registry.Lookup(kind)
		if !ok || planner == nil {
			t.Fatalf("registry missing %q (kinds=%v)", kind, registry.Kinds())
		}
	}
	reachPlanner := &derivedreach.Planner{}
	buildReachabilityAdapters(nil, reachPlanner, nil, nil)
	if reachPlanner.GoModuleRepositoryReader == nil {
		t.Fatal("buildReachabilityAdapters left GoModuleRepositoryReader nil")
	}
}

type recordingReachQueryer struct {
	queries []string
}

func (q *recordingReachQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &emptyReachRows{}, nil
}

type emptyReachRows struct{}

func (*emptyReachRows) Next() bool        { return false }
func (*emptyReachRows) Scan(...any) error { return nil }
func (*emptyReachRows) Err() error        { return nil }
func (*emptyReachRows) Close() error      { return nil }

func TestCoreOnlyGoModuleRepositoryReaderNeverQueriesWorkflowRuns(t *testing.T) {
	t.Parallel()

	queryer := &recordingReachQueryer{}
	adapter := coreOnlyGoModuleRepositoryReader{store: gomodules.NewStore(queryer)}
	_, err := adapter.ListGoModuleRepositories(context.Background(), scannercomponent.GoModuleRepositoryFilter{
		RunID:          "scanner_worker:inst:schedule:derived:go-modules-20261225T000000Z",
		RotationBucket: 0,
		PageSize:       scannercomponent.GoModulePageSize,
	})
	if err != nil {
		t.Fatalf("ListGoModuleRepositories() error = %v", err)
	}
	if len(queryer.queries) == 0 {
		t.Fatal("expected pageQuery to run")
	}
	for _, q := range queryer.queries {
		lower := strings.ToLower(q)
		for _, forbidden := range []string{"workflow_runs", "workflow_work_items", "workflow_claims"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("coreOnlyGoModuleRepositoryReader executed forbidden %s query: %s", forbidden, q)
			}
		}
	}
}
