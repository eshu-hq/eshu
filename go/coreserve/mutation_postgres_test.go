// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const retiredCounter = "eshu_dp_workflow_unclaimed_retired_total"

// liveConsumer is one database already bootstrapped by core at the pinned
// parent commit, seen the way eshu-api sees it: an admin pool for seeding
// and assertions, and the connection config each role pool derives from.
type liveConsumer struct {
	ctx    context.Context
	admin  *sql.DB
	cfg    *pgx.ConnConfig
	logger *slog.Logger
}

// openLiveConsumer opens the database ESHU_POSTGRES_DSN names. It writes
// rows and roles into it, so it runs only when the disposable opt-in
// variable is "1", and it fails, not skips, when the migration ledger is
// missing. The tests never bootstrap a database themselves:
// scripts/run-coreserve-live-consumer.sh does it with internal/corebootstrap
// at the pinned parent before it runs them.
func openLiveConsumer(t *testing.T) *liveConsumer {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" || os.Getenv("ESHU_POSTGRES_DISPOSABLE") != "1" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to a bootstrapped disposable database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	admin := openDB(t, stdlib.GetConnector(*cfg))
	var ledger sql.NullString
	if err := admin.QueryRowContext(ctx, `SELECT to_regclass('public.eshu_schema_migrations')::text`).Scan(&ledger); err != nil {
		t.Fatalf("look up the migration ledger: %v", err)
	}
	if !ledger.Valid {
		t.Fatal("public.eshu_schema_migrations is missing: bootstrap the database with core at the pinned parent commit first")
	}
	return &liveConsumer{ctx: ctx, admin: admin, cfg: cfg, logger: slog.New(slog.DiscardHandler)}
}

// rolePool creates a role holding grants plus the probe rows, rendered only
// through AdminMutationGrant.Statement, and opens a NewBoundedConnector pool
// that runs as it.
func (c *liveConsumer) rolePool(t *testing.T, grants []coreserve.AdminMutationGrant) *sql.DB {
	t.Helper()
	var withProbe []coreserve.AdminMutationGrant
	if grants != nil {
		withProbe = slices.Concat(grants, coreserve.AdminMutationSchemaProbeGrants())
	}
	return boundedRolePool(c.ctx, t, c.cfg, createGrantRole(c.ctx, t, c.admin, withProbe), c.logger)
}

// auditAppender builds the governance audit appender over its own role's
// pool, from the exported surface only.
func (c *liveConsumer) auditAppender(t *testing.T, instruments *coreserve.Instruments) coreserve.GovernanceAuditAppender {
	t.Helper()
	pool := c.rolePool(t, coreserve.GovernanceAuditAppendGrants())
	audit := coreserve.NewGovernanceAuditAppender(coreserve.NewGovernanceAuditStore(pool, instruments, c.logger))
	if audit == nil {
		t.Fatal("NewGovernanceAuditAppender over a real store = nil; want an appender")
	}
	return audit
}

// meteredInstruments builds core's instruments over a manual reader, so a
// test reads the counters a mounted route records.
func meteredInstruments(t *testing.T) (*coreserve.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := coreserve.NewInstruments(provider)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

// TestAdminMutationConsumerLive builds AdminMutationDeps from the exported
// surface only, the way eshu-api does: least-privilege roles rendered from
// the exported manifests, pools through NewBoundedConnector, the audit
// appender through NewGovernanceAuditStore, and instruments through
// NewInstruments. It probes every exported manifest as its own role, then
// retires two never-claimed rows through the mounted #336 route.
//
// It needs a database already bootstrapped by core at the pinned parent
// commit. It is not readiness-enrolled: the readiness runner executes the
// parent module only.
func TestAdminMutationConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	ops := coreserve.AdminMutationOperations()
	manifests := map[string][]coreserve.AdminMutationGrant{
		"audit":  coreserve.GovernanceAuditAppendGrants(),
		"reader": coreserve.CollectorFailureReadGrants(),
	}
	for _, op := range ops {
		manifests[string(op.ID)] = op.Grants
	}
	pools := make(map[string]*sql.DB, len(manifests))
	for name, grants := range manifests {
		pools[name] = c.rolePool(t, grants)
	}
	barePool := c.rolePool(t, nil)

	t.Run("probe", func(t *testing.T) {
		for name, grants := range manifests {
			t.Run(name, func(t *testing.T) {
				requireVerdict(ctx, t, pools[name], grants, coreserve.AdminMutationSchemaCompatible)
				report := requireVerdict(ctx, t, barePool, grants, coreserve.AdminMutationSchemaIncompatible)
				if !hasFinding(report, coreserve.AdminMutationFindingPrivilegeMissing) {
					t.Fatalf("bare role findings = %+v; want at least one privilege_missing", report.Findings)
				}
			})
		}
		// Role separation through the exported surface: an operation role
		// is not the audit role, and the read-only reader role cannot
		// acknowledge.
		requireVerdict(ctx, t, pools[string(coreserve.AdminMutationWorkflowRetireUnclaimed)],
			coreserve.GovernanceAuditAppendGrants(), coreserve.AdminMutationSchemaIncompatible)
		requireVerdict(ctx, t, pools["reader"], manifests[string(coreserve.AdminMutationCollectorFailuresAcknowledge)],
			coreserve.AdminMutationSchemaIncompatible)
	})

	t.Run("retire", func(t *testing.T) {
		instruments, reader := meteredInstruments(t)
		audit := c.auditAppender(t, instruments)
		mux := retireMux(t, coreserve.AdminMutationDeps{
			DB: pools[string(coreserve.AdminMutationWorkflowRetireUnclaimed)], Audit: audit, Instruments: instruments,
		})

		instance, items := seedRetirable(ctx, t, c.admin)
		auditBefore := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)

		if code, body := postRetireLive(t, mux, false, instance); code != http.StatusServiceUnavailable {
			t.Fatalf("no-context POST = %d %s; want 503", code, body)
		}
		code, body := postRetireLive(t, mux, true, instance)
		if code != http.StatusOK {
			t.Fatalf("shared POST = %d %s; want 200", code, body)
		}
		var resp struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(body, &resp); err != nil || resp.Count != len(items) {
			t.Fatalf("retire response = %s (%v); want count %d", body, err, len(items))
		}
		for _, id := range items {
			var status string
			if err := c.admin.QueryRowContext(ctx, `SELECT status FROM workflow_work_items WHERE work_item_id = $1`, id).Scan(&status); err != nil || status != "failed_terminal" {
				t.Errorf("work item %s status = %q (%v); want failed_terminal", id, status, err)
			}
		}
		if code, body := postRetireLive(t, mux, true, instance+"-unknown"); code != http.StatusNotFound {
			t.Fatalf("unknown instance POST = %d %s; want 404", code, body)
		}
		if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - auditBefore; got != 2 {
			t.Errorf("governance audit events grew by %d; want 2 (accepted retire, refused unknown instance)", got)
		}
		if got := counterSum(t, reader, retiredCounter); got != int64(len(items)) {
			t.Errorf("%s = %d; want %d", retiredCounter, got, len(items))
		}
	})
}

func hasFinding(report coreserve.AdminMutationSchemaReport, kind coreserve.AdminMutationSchemaFindingKind) bool {
	for _, f := range report.Findings {
		if f.Kind == kind {
			return true
		}
	}
	return false
}

// requireVerdict probes db with grants and fails unless the verdict is want.
func requireVerdict(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	grants []coreserve.AdminMutationGrant,
	want coreserve.AdminMutationSchemaVerdict,
) coreserve.AdminMutationSchemaReport {
	t.Helper()
	report, err := coreserve.ProbeAdminMutationSchema(ctx, db, grants)
	if err != nil {
		t.Fatalf("ProbeAdminMutationSchema: %v", err)
	}
	if got := report.Verdict(); got != want {
		t.Fatalf("verdict = %q; want %q (expected %d migrations, findings %+v)", got, want, report.MigrationsExpected, report.Findings)
	}
	return report
}

// createGrantRole makes a NOLOGIN role holding exactly grants, applied only
// as AdminMutationGrant.Statement output. Cleanup drops its privileges, then
// the role.
func createGrantRole(ctx context.Context, t *testing.T, admin *sql.DB, grants []coreserve.AdminMutationGrant) string {
	t.Helper()
	name := "eshu_coreserve_" + randomSuffix(t)
	quoted := `"` + name + `"`
	if _, err := admin.ExecContext(ctx, `CREATE ROLE `+quoted+` NOLOGIN`); err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, stmt := range []string{`DROP OWNED BY ` + quoted, `DROP ROLE ` + quoted} {
			if _, err := admin.ExecContext(cleanupCtx, stmt); err != nil {
				t.Errorf("cleanup %s: %v", stmt, err)
			}
		}
	})
	for _, g := range grants {
		stmt, err := g.Statement(name)
		if err != nil {
			t.Fatalf("render grant %+v: %v", g, err)
		}
		if _, err := admin.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply %q: %v", stmt, err)
		}
	}
	return name
}

// boundedRolePool opens a NewBoundedConnector pool that runs as role and
// proves the session is that role and not a superuser.
func boundedRolePool(ctx context.Context, t *testing.T, cfg *pgx.ConnConfig, role string, logger *slog.Logger) *sql.DB {
	t.Helper()
	roleCfg := cfg.Copy()
	roleCfg.RuntimeParams["role"] = role
	roleCfg.RuntimeParams["search_path"] = "public"
	pool := openDB(t, coreserve.NewBoundedConnector(stdlib.GetConnector(*roleCfg), logger))
	var currentUser, superuser string
	if err := pool.QueryRowContext(ctx, `SELECT current_user, current_setting('is_superuser')`).Scan(&currentUser, &superuser); err != nil {
		t.Fatalf("probe role pool: %v", err)
	}
	if currentUser != role || superuser != "off" {
		t.Fatalf("pool runs as %q superuser=%s; want %q off", currentUser, superuser, role)
	}
	return pool
}

// seedRetirable plants one deconfigured git instance with two pending,
// never-claimed work items, and returns the instance and item ids.
func seedRetirable(ctx context.Context, t *testing.T, admin *sql.DB) (string, []string) {
	t.Helper()
	prefix := "coreserve-" + randomSuffix(t)
	instance, run := prefix+"-git", prefix+"-run"
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at) VALUES ($1, 'schedule', 'collection_pending', $2, $2)`, run, now)
	exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
    configuration, last_observed_at, deactivated_at, created_at, updated_at)
VALUES ($1, 'git', 'scheduled', FALSE, FALSE, FALSE, '{}'::jsonb, $2, $2, $2, $2)`, instance, now)
	items := []string{prefix + "-item-1", prefix + "-item-2"}
	for _, id := range items {
		exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status, attempt_count, created_at, updated_at)
VALUES ($1, $2, 'git', $3, 'git', $4, $4, $4, $4, 'pending', 0, $5, $5)`, id, run, instance, "scope-"+id, now)
	}
	return instance, items
}

func postRetireLive(t *testing.T, mux http.Handler, shared bool, instance string) (int, []byte) {
	t.Helper()
	body := fmt.Sprintf(`{"collector_kind":"git","collector_instance_id":%q,"operator_note":"coreserve consumer proof"}`, instance)
	req := httptest.NewRequest(http.MethodPost, retireUnclaimedRoute, strings.NewReader(body))
	if shared {
		req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func countRows(ctx context.Context, t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// fieldOf reads one text column of the single row query returns for arg,
// as the admin; a missing row reads as "".
func fieldOf(t *testing.T, c *liveConsumer, query string, arg any) string {
	t.Helper()
	var v sql.NullString
	if err := c.admin.QueryRowContext(c.ctx, query, arg).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("read %q: %v", query, err)
	}
	return v.String
}

// countRowsArg runs a count query with one argument as the admin.
func countRowsArg(t *testing.T, c *liveConsumer, query string, arg any) int {
	t.Helper()
	var n int
	if err := c.admin.QueryRowContext(c.ctx, query, arg).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// counterSum collects reader and sums every data point of the int64 counter
// name.
func counterSum(t *testing.T, reader *sdkmetric.ManualReader, name string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == name {
				for _, dp := range sum.DataPoints {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("random suffix: %v", err)
	}
	return hex.EncodeToString(buf)
}
