// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// liveScenario binds one registry operation to its mount and to the live
// test that proves its manifest.
type liveScenario struct {
	mount func(*http.ServeMux, mutation.Deps) error
	proof func(*testing.T)
}

// liveScenarios is keyed by OperationID. Every Operations() row needs one,
// and no row may exist for an operation the registry does not list.
var liveScenarios = map[mutation.OperationID]liveScenario{
	mutation.WorkflowRetireUnclaimed: {
		mount: mutation.MountWorkflowRetireUnclaimed,
		proof: TestWorkflowRetireUnclaimedLeastPrivilegeLive,
	},
	mutation.CollectorFailuresAcknowledge: {
		mount: mutation.MountCollectorFailuresAcknowledge,
		proof: TestCollectorFailuresAcknowledgeLeastPrivilegeLive,
	},
	mutation.Replay: {mount: mutation.MountReplay, proof: TestReplayLeastPrivilegeLive},
	mutation.Reopen: {mount: mutation.MountReopen, proof: TestReopenLeastPrivilegeLive},
}

// scenarioCoverageGaps returns the registry ids with no scenario (missing)
// and the scenario ids with no registry row (extra), both sorted.
func scenarioCoverageGaps(ops []mutation.Operation, scenarios map[mutation.OperationID]liveScenario) (missing, extra []mutation.OperationID) {
	listed := map[mutation.OperationID]bool{}
	for _, op := range ops {
		listed[op.ID] = true
		if _, ok := scenarios[op.ID]; !ok {
			missing = append(missing, op.ID)
		}
	}
	for id := range scenarios {
		if !listed[id] {
			extra = append(extra, id)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	return missing, extra
}

// planModes are the plan_cache_mode values a sufficiency proof runs under.
// Minimality runs under force_generic_plan only: a generic plan keeps every
// subquery a trigger expression names, so it checks every privilege a custom
// plan might fold away.
var planModes = []string{"force_generic_plan", "force_custom_plan", "auto"}

const (
	minimalityMode         = "force_generic_plan"
	sqlStateDenied         = "42501"
	sqlStateUndefinedTable = "42P01"
	liveSkip               = "set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE to run the admin mutation least-privilege proofs"
)

// liveDatabase is one disposable, bootstrapped database with PUBLIC's
// schema rights revoked, so a role sees only what its manifest grants.
type liveDatabase struct {
	t     *testing.T
	ctx   context.Context
	admin *sql.DB
	dsn   string
}

func openLiveDatabase(t *testing.T) *liveDatabase {
	t.Helper()
	adminDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if adminDSN == "" {
		t.Skip(liveSkip)
	}
	ctx, admin := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		})
	var name string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read disposable database name: %v", err)
	}
	dsn, err := postgresproof.WithDatabase(adminDSN, name)
	if err != nil {
		t.Fatalf("derive disposable DSN: %v", err)
	}
	db := &liveDatabase{t: t, ctx: ctx, admin: admin, dsn: dsn}
	db.exec(`REVOKE ALL ON SCHEMA public FROM PUBLIC`)
	return db
}

func (db *liveDatabase) exec(query string, args ...any) {
	db.t.Helper()
	if _, err := db.admin.ExecContext(db.ctx, query, args...); err != nil {
		db.t.Fatalf("admin exec %q: %v", firstLine(query), err)
	}
}

// createRole makes a NOLOGIN role holding exactly grants, applied only as
// Grant.Statement output. Cleanup drops its privileges, then the role.
func (db *liveDatabase) createRole(t *testing.T, grants []mutation.Grant) string {
	t.Helper()
	name := "eshu_mut_" + randomHex(t, 6)
	quoted := `"` + name + `"`
	db.exec(`CREATE ROLE ` + quoted + ` NOLOGIN`)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, stmt := range []string{`DROP OWNED BY ` + quoted, `DROP ROLE ` + quoted} {
			if _, err := db.admin.ExecContext(ctx, stmt); err != nil {
				t.Errorf("cleanup %s: %v", stmt, err)
			}
		}
	})
	for _, g := range grants {
		stmt, err := g.Statement(name)
		if err != nil {
			t.Fatalf("render grant %+v: %v", g, err)
		}
		db.exec(stmt)
	}
	return name
}

// rolePool opens a pool on the disposable database that runs as role with
// the given plan_cache_mode, and proves it is not a superuser session.
func (db *liveDatabase) rolePool(t *testing.T, role, mode string) *sql.DB {
	t.Helper()
	return db.tracedRolePool(t, role, mode, nil)
}

// tracedRolePool is rolePool with a pgx query tracer on every connection,
// so a proof can see the SQLSTATE of a statement whose error the handler
// keeps behind a fixed 500 body. A nil tracer traces nothing.
func (db *liveDatabase) tracedRolePool(t *testing.T, role, mode string, tracer pgx.QueryTracer) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(db.dsn)
	if err != nil {
		t.Fatalf("parse disposable DSN: %v", err)
	}
	cfg.Tracer = tracer
	cfg.RuntimeParams["role"] = role
	cfg.RuntimeParams["plan_cache_mode"] = mode
	cfg.RuntimeParams["search_path"] = "public"
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = pool.Close() })
	var currentUser, superuser, planMode string
	if err := pool.QueryRowContext(db.ctx,
		`SELECT current_user, current_setting('is_superuser'), current_setting('plan_cache_mode')`,
	).Scan(&currentUser, &superuser, &planMode); err != nil {
		t.Fatalf("probe role pool: %v", err)
	}
	if currentUser != role || superuser != "off" || planMode != mode {
		t.Fatalf("role pool runs as %q superuser=%s plan_cache_mode=%s, want %q off %s", currentUser, superuser, planMode, role, mode)
	}
	return pool
}

// sqlStateRecorder is a pgx query tracer that records the SQLSTATE of every
// failed statement on its pool.
type sqlStateRecorder struct {
	mu     sync.Mutex
	states []string
}

func (r *sqlStateRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (r *sqlStateRecorder) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if state := sqlState(data.Err); state != "" {
		r.mu.Lock()
		r.states = append(r.states, state)
		r.mu.Unlock()
	}
}

// seen reports whether any recorded statement failed with one of states.
func (r *sqlStateRecorder) seen(states ...string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.ContainsFunc(r.states, func(s string) bool { return slices.Contains(states, s) })
}

// sqlState returns the SQLSTATE of a PostgreSQL error anywhere in err's
// chain, or "" when there is none.
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// embeddedMigration returns the embedded definition whose file name is file.
// A name that is not embedded fails the test, so a RetiredBy typo never reads
// as "not applied".
func embeddedMigration(t *testing.T, file string) storagepostgres.Definition {
	t.Helper()
	for _, def := range storagepostgres.BootstrapDefinitions() {
		if path.Base(def.Path) == file {
			return def
		}
	}
	t.Fatalf("migration %s is not embedded", file)
	return storagepostgres.Definition{}
}

// migrationApplied reports whether the disposable database's migration
// ledger records the embedded migration file as applied.
func (db *liveDatabase) migrationApplied(t *testing.T, file string) bool {
	t.Helper()
	var applied bool
	if err := db.admin.QueryRowContext(db.ctx,
		`SELECT EXISTS (SELECT 1 FROM eshu_schema_migrations WHERE path = $1)`, embeddedMigration(t, file).Path,
	).Scan(&applied); err != nil {
		t.Fatalf("read migration ledger for %s: %v", file, err)
	}
	return applied
}

// grantUnit is one removable unit of a manifest: a column of a table row, or
// a whole schema row (column empty).
type grantUnit struct {
	row    int
	column string
}

func (u grantUnit) label(grants []mutation.Grant) string {
	g := grants[u.row]
	if g.Kind == mutation.ObjectSchema {
		return fmt.Sprintf("%s schema %s", g.Privilege, g.Schema)
	}
	return fmt.Sprintf("%s %s.%s(%s)", g.Privilege, g.Schema, g.Table, u.column)
}

func columnUnits(grants []mutation.Grant) []grantUnit {
	var units []grantUnit
	for i, g := range grants {
		if g.Kind == mutation.ObjectSchema {
			units = append(units, grantUnit{row: i})
			continue
		}
		for _, c := range g.Columns {
			units = append(units, grantUnit{row: i, column: c})
		}
	}
	return units
}

// withoutUnit returns a deep copy of grants minus one unit. A row left with
// no columns is dropped, never widened to a whole-table grant.
func withoutUnit(grants []mutation.Grant, u grantUnit) []mutation.Grant {
	out := make([]mutation.Grant, 0, len(grants))
	for i, g := range grants {
		g.Columns = slices.Clone(g.Columns)
		if i == u.row {
			if g.Kind == mutation.ObjectSchema {
				continue
			}
			g.Columns = slices.DeleteFunc(g.Columns, func(c string) bool { return c == u.column })
			if len(g.Columns) == 0 {
				continue
			}
		}
		out = append(out, g)
	}
	return out
}

// findUnit locates the unit for one table column privilege.
func findUnit(t *testing.T, grants []mutation.Grant, table string, privilege mutation.Privilege, column string) grantUnit {
	t.Helper()
	for i, g := range grants {
		if g.Table == table && g.Privilege == privilege && slices.Contains(g.Columns, column) {
			return grantUnit{row: i, column: column}
		}
	}
	t.Fatalf("manifest has no %s %s(%s)", privilege, table, column)
	return grantUnit{}
}

func operationGrants(t *testing.T, id mutation.OperationID) []mutation.Grant {
	t.Helper()
	for _, op := range mutation.Operations() {
		if op.ID == id {
			return op.Grants
		}
	}
	t.Fatalf("operation %q is not in the registry", id)
	return nil
}

// retireSeed names the rows one retirement fixture planted.
type retireSeed struct {
	gitInstance, scanInstance, liveInstance string
	gitRetirable, scanRetirable, liveRows   []string
	gitClaimed, gitRetried                  string
}

// seedRetire plants, under a unique prefix: a deconfigured git instance with
// 8 never-claimed pending rows plus a claimed row and an already-attempted
// row that must survive; a deconfigured scanner_worker instance with 2
// never-claimed rows, each with a scanner image attempt chain; and an active
// git instance with 2 pending rows.
func (db *liveDatabase) seedRetire(t *testing.T, prefix string) retireSeed {
	t.Helper()
	now := time.Now().UTC()
	s := retireSeed{
		gitInstance:  prefix + "-git",
		scanInstance: prefix + "-scan",
		liveInstance: prefix + "-live",
		gitClaimed:   prefix + "-git-claimed",
		gitRetried:   prefix + "-git-retried",
	}
	run := prefix + "-run"
	db.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at) VALUES ($1, 'schedule', 'collection_pending', $2, $2)`, run, now)
	for _, inst := range []struct {
		id, kind string
		active   bool
	}{{s.gitInstance, "git", false}, {s.scanInstance, "scanner_worker", false}, {s.liveInstance, "git", true}} {
		var deactivated any
		if !inst.active {
			deactivated = now
		}
		db.exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
    configuration, last_observed_at, deactivated_at, created_at, updated_at)
VALUES ($1, $2, 'scheduled', $3, FALSE, FALSE, '{}'::jsonb, $4, $5, $4, $4)`, inst.id, inst.kind, inst.active, now, deactivated)
	}
	item := func(id, kind, instance, status string, attempts int, claim any) {
		db.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status, attempt_count, current_claim_id, current_owner_id,
    created_at, updated_at)
VALUES ($1, $2, $3, $4, $3, $5, $5, $5, $5, $6, $7, $8, $8, $9, $9)`,
			id, run, kind, instance, "scope-"+id, status, attempts, claim, now)
	}
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("%s-git-%d", prefix, i)
		item(id, "git", s.gitInstance, "pending", 0, nil)
		s.gitRetirable = append(s.gitRetirable, id)
	}
	item(s.gitClaimed, "git", s.gitInstance, "claimed", 1, "claim-"+prefix)
	item(s.gitRetried, "git", s.gitInstance, "pending", 1, nil)
	for i := 1; i <= 2; i++ {
		id := fmt.Sprintf("%s-scan-%d", prefix, i)
		item(id, "scanner_worker", s.scanInstance, "pending", 0, nil)
		db.seedScannerAttempt(id, s.scanInstance, now)
		s.scanRetirable = append(s.scanRetirable, id)
		live := fmt.Sprintf("%s-live-%d", prefix, i)
		item(live, "git", s.liveInstance, "pending", 0, nil)
		s.liveRows = append(s.liveRows, live)
	}
	db.exec(`ANALYZE workflow_work_items, collector_instances, scanner_image_target_attempts, scanner_advisory_public_registrations`)
	return s
}

// seedScannerAttempt plants the scanner_image_targets, sources and attempts
// chain the workflow_scanner_image_attempt_state trigger updates.
func (db *liveDatabase) seedScannerAttempt(workItemID, scanner string, now time.Time) {
	scope, binding := "target-"+workItemID, "binding-"+workItemID
	db.exec(`INSERT INTO scanner_image_targets (scan_scope_id, authorization_namespace, authorization_domain, manifest_digest)
VALUES ($1, 'local', 'local', $2)`, scope, "sha256:"+workItemID)
	db.exec(`INSERT INTO scanner_image_target_sources (binding_id, scan_scope_id, source_fact_id, source_collector_instance_id,
    source_scope_id, source_generation_id, source_payload_sha256, scanner_collector_instance_id, registry, repository,
    runtime_digest, runtime_digest_kind, runtime_image_reference, registry_domain_config_sha256, validated_at)
VALUES ($1, $2, 'fact', 'source', 'source-scope', 'gen', 'sha', $3, 'registry.example', 'repo', 'sha256:00', 'manifest', 'ref', 'sha', $4)`,
		binding, scope, scanner, now)
	db.exec(`INSERT INTO scanner_image_target_attempts (work_item_id, scan_scope_id, binding_id, status, created_at)
VALUES ($1, $2, $3, 'pending', $4)`, workItemID, scope, binding, now)
}

// itemStatuses reads the status of each work item as the admin.
func (db *liveDatabase) itemStatuses(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT work_item_id, status FROM workflow_work_items WHERE work_item_id = ANY($1)`, ids)
}

// attemptStates reads each scanner attempt as "status/finished" where
// finished is whether finished_at is set.
func (db *liveDatabase) attemptStates(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT work_item_id, status || '/' || (finished_at IS NOT NULL)::text
FROM scanner_image_target_attempts WHERE work_item_id = ANY($1)`, ids)
}

func (db *liveDatabase) statusMap(t *testing.T, query string, ids []string) map[string]string {
	t.Helper()
	rows, err := db.admin.QueryContext(db.ctx, query, ids)
	if err != nil {
		t.Fatalf("read states: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			t.Fatalf("scan state: %v", err)
		}
		out[id] = state
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read states: %v", err)
	}
	return out
}

// requireStates fails unless every id has the wanted state.
func requireStates(t *testing.T, what string, got map[string]string, ids []string, want string) {
	t.Helper()
	for _, id := range ids {
		if got[id] != want {
			t.Fatalf("%s %s = %q, want %q", what, id, got[id], want)
		}
	}
}

// auditReasons counts governance audit rows by reason code.
func (db *liveDatabase) auditReasons(t *testing.T) map[string]int {
	t.Helper()
	rows, err := db.admin.QueryContext(db.ctx, `SELECT reason_code, count(*) FROM governance_audit_events GROUP BY reason_code`)
	if err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var reason string
		var n int
		if err := rows.Scan(&reason, &n); err != nil {
			t.Fatalf("scan audit count: %v", err)
		}
		out[reason] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return out
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("random name: %v", err)
	}
	return hex.EncodeToString(buf)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
