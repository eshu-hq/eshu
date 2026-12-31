// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11800 disposable PostgreSQL 18 proof that migration 372 scopes the SECURITY INVOKER scanner_public_advisory_completion_guard with a WHEN clause: a column-granted retire role with no grant on scanner_advisory_public_registrations retires never-claimed rows under force_generic_plan and after ANALYZE, the 260 unscoped trigger fails that retire with 42501, and the guard outcome over every status transition is unchanged; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/scope"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// completionGuardTrigger260SQL and completionGuardTriggerWhen372SQL are
// the frozen pre-squash 260 (unscoped) and 372 (WHEN-scoped) trigger
// statements. The baseline ships only the 372 form; the proof applies
// each verbatim to compare their behavior (Wave 2A).
const completionGuardTrigger260SQL = `CREATE OR REPLACE TRIGGER scanner_public_advisory_completion_guard
BEFORE UPDATE OF status ON public.workflow_work_items
FOR EACH ROW EXECUTE FUNCTION
    eshu_security.guard_public_advisory_completion_v1();
`

const completionGuardTriggerWhen372SQL = `CREATE OR REPLACE TRIGGER scanner_public_advisory_completion_guard
BEFORE UPDATE OF status ON public.workflow_work_items
FOR EACH ROW
WHEN ((NEW.status <> 'completed'
       OR OLD.status = 'completed'
       OR OLD.collector_kind <> 'vulnerability_intelligence') IS NOT TRUE)
EXECUTE FUNCTION eshu_security.guard_public_advisory_completion_v1();
`

const (
	completionGuardBaseMigration = "260_scanner_public_advisory_completion_guard.sql"
	completionGuardWhenMigration = "372_scanner_public_advisory_completion_guard_when.sql"
	completionGuardTriggerHead   = "CREATE OR REPLACE TRIGGER scanner_public_advisory_completion_guard\n"
	completionGuardOwnedScope    = "vuln-intel://osv/npm"
	completionGuardRunID         = "completion-guard-run"
)

// completionGuardFunctionBody extracts the guard function body from the
// 002 public-only baseline (the shipped 260/372 function body, unchanged by
// the squash; neither trigger migration touched the function).
func completionGuardFunctionBody(t *testing.T) string {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "/002_baseline_public_only.sql") {
			continue
		}
		fnStart := strings.Index(def.SQL, "FUNCTION eshu_security.guard_public_advisory_completion_v1()")
		if fnStart < 0 {
			t.Fatal("guard function missing from 002 baseline")
		}
		bodyStart := strings.Index(def.SQL[fnStart:], "AS $$") + len("AS $$")
		bodyStart += fnStart
		end := strings.Index(def.SQL[bodyStart:], "$$;")
		if end < 0 {
			t.Fatal("guard function body unterminated in 002 baseline")
		}
		return def.SQL[bodyStart : bodyStart+end]
	}
	t.Fatal("002 baseline missing from BootstrapDefinitions()")
	return ""
}

// completionGuardTriggerStatement returns the frozen trigger statement for
// the named pre-squash migration: the 260 unscoped trigger or the 372
// WHEN-scoped one.
func completionGuardTriggerStatement(t *testing.T, filename string) string {
	t.Helper()
	var text string
	switch filename {
	case completionGuardBaseMigration:
		text = completionGuardTrigger260SQL
	case completionGuardWhenMigration:
		text = completionGuardTriggerWhen372SQL
	default:
		t.Fatalf("unknown completion guard migration %s", filename)
	}
	if !strings.HasPrefix(text, completionGuardTriggerHead) {
		t.Fatalf("%s has no %q statement", filename, strings.TrimSpace(completionGuardTriggerHead))
	}
	return text
}

func completionGuardApply(t *testing.T, f publicAdvisoryProjectionFixture, filename string) {
	t.Helper()
	if _, err := f.admin.ExecContext(f.ctx, completionGuardTriggerStatement(t, filename)); err != nil {
		t.Fatalf("apply the %s trigger statement: %v", filename, err)
	}
}

// newCompletionGuardFixture bootstraps a database whose osv-owned instance
// holds an active public advisory registration written by the production
// definer, plus the run the seeded work items hang off.
func newCompletionGuardFixture(t *testing.T) publicAdvisoryProjectionFixture {
	t.Helper()
	f := newPublicAdvisoryProjectionFixture(t)
	owned := publicAdvisoryOwnedInstance(t, publicAdvisoryOwnedConfiguration)
	f.reconcileAdvisories(t, 0, 1, owned)
	if err := f.store.ReconcileCollectorInstances(f.ctx, time.Now().UTC(), []workflow.DesiredCollectorInstance{owned}); err != nil {
		t.Fatalf("ReconcileCollectorInstances: %v", err)
	}
	if got := completionGuardActiveRegistrations(t, f); got != 1 {
		t.Fatalf("active registrations for osv-owned = %d, want 1", got)
	}
	seedRetireUnclaimedRun(t, f.ctx, f.admin, completionGuardRunID, "collection_active")
	return f
}

func completionGuardActiveRegistrations(t *testing.T, f publicAdvisoryProjectionFixture) int {
	t.Helper()
	var active int
	if err := f.admin.QueryRowContext(f.ctx, `SELECT count(*) FROM scanner_advisory_public_registrations
		WHERE collector_instance_id='osv-owned' AND advisory_scope_id=$1 AND active`, completionGuardOwnedScope).Scan(&active); err != nil {
		t.Fatalf("count active registrations: %v", err)
	}
	return active
}

// seedCompletionGuardInstance inserts one deconfigured collector instance:
// enabled false with deactivated_at set, the shape the reconciler writes.
func seedCompletionGuardInstance(t *testing.T, f publicAdvisoryProjectionFixture, instance string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := f.admin.ExecContext(f.ctx, `
INSERT INTO collector_instances (
    instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
    configuration, last_observed_at, deactivated_at, created_at, updated_at
) VALUES ($1, $2, 'scheduled', FALSE, FALSE, FALSE, '{}'::jsonb, $3, $3, $3, $3)`,
		instance, string(scope.CollectorVulnerabilityIntelligence), now,
	); err != nil {
		t.Fatalf("seed collector instance %s: %v", instance, err)
	}
}

// seedCompletionGuardItem inserts one work item with the given kind,
// instance, scope and status. INSERT fires no UPDATE trigger, so any status
// can be seeded directly.
func seedCompletionGuardItem(t *testing.T, f publicAdvisoryProjectionFixture, id, kind, instance, scopeID, status string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := f.admin.ExecContext(f.ctx, `
INSERT INTO workflow_work_items (
    work_item_id, run_id, collector_kind, collector_instance_id, source_system,
    scope_id, acceptance_unit_id, source_run_id, generation_id, status,
    attempt_count, current_claim_id, current_owner_id, created_at, updated_at
) VALUES ($1, $2, $3, $4, $3, $5, $5, $6, $6, $7, 0, NULL, NULL, $8, $8)`,
		id, completionGuardRunID, kind, instance, scopeID, "gen-"+id, status, now,
	); err != nil {
		t.Fatalf("seed work item %s: %v", id, err)
	}
}

// newCompletionGuardRetireRole creates a login role that holds only the
// column privileges the production retire statements need, and no privilege
// on scanner_advisory_public_registrations. A non-empty planCacheMode is set
// on the role before its pool opens a connection.
func newCompletionGuardRetireRole(t *testing.T, f publicAdvisoryProjectionFixture, suffix, planCacheMode string) *scannerProofRole {
	t.Helper()
	role := mustCreateScannerProofRole(t, f.admin, f.ctx, suffix)
	quoted := `"` + role.name + `"`
	statements := []string{
		`GRANT SELECT (work_item_id, scope_id, collector_kind, collector_instance_id, status, attempt_count, current_claim_id, updated_at),
		       UPDATE (status, current_claim_id, current_owner_id, lease_expires_at, updated_at,
		               last_failure_class, last_failure_message, last_failure_operation, last_failure_terminal)
		   ON workflow_work_items TO ` + quoted,
		`GRANT SELECT (instance_id, collector_kind, enabled, claims_enabled, deactivated_at) ON collector_instances TO ` + quoted,
	}
	if planCacheMode != "" {
		statements = append(statements, `ALTER ROLE `+quoted+` SET plan_cache_mode = `+planCacheMode)
	}
	for _, statement := range statements {
		if _, err := f.admin.ExecContext(f.ctx, statement); err != nil {
			t.Fatalf("prepare retire role: %s: %v", statement, err)
		}
	}
	var tablePrivilege, columnPrivilege bool
	if err := f.admin.QueryRowContext(f.ctx, `SELECT
		has_table_privilege($1, 'public.scanner_advisory_public_registrations', 'SELECT'),
		has_any_column_privilege($1, 'public.scanner_advisory_public_registrations', 'SELECT')`,
		role.name).Scan(&tablePrivilege, &columnPrivilege); err != nil {
		t.Fatalf("read registrations privilege: %v", err)
	}
	if tablePrivilege || columnPrivilege {
		t.Fatalf("retire role holds SELECT on scanner_advisory_public_registrations (table %v, column %v), want none", tablePrivilege, columnPrivilege)
	}
	want := planCacheMode
	if want == "" {
		want = "auto"
	}
	var got string
	if err := role.db.QueryRowContext(f.ctx, `SHOW plan_cache_mode`).Scan(&got); err != nil || got != want {
		t.Fatalf("retire role plan_cache_mode = %q, %v; want %q", got, err, want)
	}
	return role
}

func isInsufficientPrivilege(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}

// completionGuardRetire seeds rows never-claimed pending items for the
// deconfigured instance, retires them as role, and returns the error.
func completionGuardRetire(t *testing.T, f publicAdvisoryProjectionFixture, role *scannerProofRole, instance, scopeID string, rows int) error {
	t.Helper()
	for i := range rows {
		seedCompletionGuardItem(t, f, fmt.Sprintf("%s-%02d", instance, i), string(scope.CollectorVulnerabilityIntelligence),
			instance, scopeID, "pending")
	}
	store := workflowcontrol.NewWorkflowControlStore(SQLDB{DB: role.db})
	retired, err := store.RetireUnclaimedWorkItems(f.ctx, scope.CollectorVulnerabilityIntelligence, instance, "#11800 proof")
	if err != nil {
		return err
	}
	if len(retired) != rows {
		t.Fatalf("retired %d rows of %s, want %d", len(retired), instance, rows)
	}
	var terminal int
	if err := f.admin.QueryRowContext(f.ctx, `SELECT count(*) FROM workflow_work_items
		WHERE collector_instance_id=$1 AND status='failed_terminal' AND last_failure_terminal`, instance).Scan(&terminal); err != nil {
		t.Fatalf("count retired rows: %v", err)
	}
	if terminal != rows {
		t.Fatalf("failed_terminal rows of %s = %d, want %d", instance, terminal, rows)
	}
	return nil
}

// TestPublicAdvisoryCompletionGuardRetireNeedsNoRegistrationsGrantLive is the
// #11800 regression. The retire moves pending rows to failed_terminal, which
// the guard never acts on. Under the 260 unscoped trigger a generic plan of
// the guard's IF keeps its registrations subquery, so the executor checks
// SELECT on scanner_advisory_public_registrations for every status update
// and a least-privilege retire fails with 42501. Migration 372's WHEN clause
// keeps such updates out of the function. Twelve rows, because auto mode only
// considers a generic plan after five executions.
func TestPublicAdvisoryCompletionGuardRetireNeedsNoRegistrationsGrantLive(t *testing.T) {
	f := newCompletionGuardFixture(t)
	generic := newCompletionGuardRetireRole(t, f, "retire_generic", "force_generic_plan")

	t.Run("force_generic_plan", func(t *testing.T) {
		seedCompletionGuardInstance(t, f, "osv-retired-generic")
		if err := completionGuardRetire(t, f, generic, "osv-retired-generic", "vuln-intel://osv/retired-generic", 12); err != nil {
			t.Fatalf("retire under force_generic_plan: %v", err)
		}
	})
	t.Run("auto_after_analyze", func(t *testing.T) {
		auto := newCompletionGuardRetireRole(t, f, "retire_auto", "")
		if _, err := f.admin.ExecContext(f.ctx, `ANALYZE scanner_advisory_public_registrations, workflow_work_items`); err != nil {
			t.Fatalf("ANALYZE: %v", err)
		}
		seedCompletionGuardInstance(t, f, "osv-retired-auto")
		if err := completionGuardRetire(t, f, auto, "osv-retired-auto", "vuln-intel://osv/retired-auto", 12); err != nil {
			t.Fatalf("retire under auto after ANALYZE: %v", err)
		}
	})
	t.Run("registered_instance_deconfigured", func(t *testing.T) {
		if _, err := f.admin.ExecContext(f.ctx, `UPDATE collector_instances
			SET enabled=FALSE, deactivated_at=now() WHERE instance_id='osv-owned'`); err != nil {
			t.Fatalf("deconfigure osv-owned: %v", err)
		}
		if err := completionGuardRetire(t, f, generic, "osv-owned", completionGuardOwnedScope, 12); err != nil {
			t.Fatalf("retire the registered instance under force_generic_plan: %v", err)
		}
	})
	// Control, last so no restore step is needed: the 260 unscoped trigger
	// makes the same retire fail with 42501 for a fresh generic-plan role.
	t.Run("control_unscoped_trigger", func(t *testing.T) {
		completionGuardApply(t, f, completionGuardBaseMigration)
		control := newCompletionGuardRetireRole(t, f, "retire_control", "force_generic_plan")
		seedCompletionGuardInstance(t, f, "osv-retired-control")
		err := completionGuardRetire(t, f, control, "osv-retired-control", "vuln-intel://osv/retired-control", 12)
		if !isInsufficientPrivilege(err) {
			t.Fatalf("retire under the 260 trigger = %v, want SQLSTATE 42501", err)
		}
	})
}

// completionGuardStatuses is every workflow_work_items status. NEW also takes
// NULL in the owner matrix, which the guard sees before the NOT NULL check.
var completionGuardStatuses = []string{"pending", "claimed", "failed_retryable", "failed_terminal", "expired", "completed"}

// completionGuardClass is one (kind, instance, scope) shape of the OLD row:
// registered has an active registration, unregistered has none, and other
// differs from registered only in its collector kind.
type completionGuardClass struct{ name, kind, instance, scopeID string }

var completionGuardClasses = []completionGuardClass{
	{"registered", string(scope.CollectorVulnerabilityIntelligence), "osv-owned", completionGuardOwnedScope},
	{"unregistered", string(scope.CollectorVulnerabilityIntelligence), "osv-unregistered", "vuln-intel://osv/unregistered"},
	{"other", string(scope.CollectorGit), "osv-owned", completionGuardOwnedScope},
}

type completionGuardCell struct{ class, from, to string }

func (c completionGuardCell) String() string { return c.class + ":" + c.from + "->" + c.to }

func completionGuardCellRow(class, from string) string { return "cell-" + class + "-" + from }

// seedCompletionGuardCells inserts one committed row per class and OLD
// status. Every cell updates one of them in a transaction it rolls back.
func seedCompletionGuardCells(t *testing.T, f publicAdvisoryProjectionFixture) {
	t.Helper()
	for _, class := range completionGuardClasses {
		for _, from := range completionGuardStatuses {
			seedCompletionGuardItem(t, f, completionGuardCellRow(class.name, from), class.kind, class.instance, class.scopeID, from)
		}
	}
}

// runCompletionGuardMatrix runs every cell as database and returns each
// outcome: "ok", the SQLSTATE, or for P0001 the SQLSTATE and message.
func runCompletionGuardMatrix(t *testing.T, f publicAdvisoryProjectionFixture, database *sql.DB, withNull bool) map[completionGuardCell]string {
	t.Helper()
	targets := append([]string(nil), completionGuardStatuses...)
	if withNull {
		targets = append(targets, "NULL")
	}
	outcomes := map[completionGuardCell]string{}
	for _, class := range completionGuardClasses {
		for _, from := range completionGuardStatuses {
			for _, to := range targets {
				cell := completionGuardCell{class.name, from, to}
				next := sql.NullString{String: to, Valid: to != "NULL"}
				outcomes[cell] = completionGuardCellOutcome(t, f, database, completionGuardCellRow(class.name, from), next)
			}
		}
	}
	return outcomes
}

func completionGuardCellOutcome(t *testing.T, f publicAdvisoryProjectionFixture, database *sql.DB, id string, next sql.NullString) string {
	t.Helper()
	tx, err := database.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatalf("begin cell %s: %v", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(f.ctx, `UPDATE workflow_work_items SET status=$2 WHERE work_item_id=$1`, id, next)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		if affected, rowsErr := result.RowsAffected(); rowsErr != nil || affected != 1 {
			t.Fatalf("cell %s updated %d rows (%v), want 1", id, affected, rowsErr)
		}
		return "ok"
	case errors.As(err, &pgErr) && pgErr.Code == "P0001":
		return pgErr.Code + ": " + pgErr.Message
	case errors.As(err, &pgErr):
		return pgErr.Code
	default:
		t.Fatalf("cell %s: %v", id, err)
		return ""
	}
}

// completionGuardGuarded reports whether the guard function acts on a cell:
// a vulnerability_intelligence row leaving a non-completed status for
// completed.
func completionGuardGuarded(cell completionGuardCell) bool {
	return cell.class != "other" && cell.from != "completed" && cell.to == "completed"
}

// completionGuardCatalog pins the scoped trigger in pg_trigger and returns
// the guard function's source.
func completionGuardCatalog(t *testing.T, f publicAdvisoryProjectionFixture) string {
	t.Helper()
	var tgtype int
	var tgattr, statusAttnum, tgenabled, definition, prosrc string
	var hasQual bool
	if err := f.admin.QueryRowContext(f.ctx, `SELECT t.tgtype, t.tgattr::text,
		(SELECT a.attnum::text FROM pg_attribute AS a WHERE a.attrelid=t.tgrelid AND a.attname='status'),
		t.tgqual IS NOT NULL, t.tgenabled::text, pg_get_triggerdef(t.oid), p.prosrc
		FROM pg_trigger AS t JOIN pg_proc AS p ON p.oid=t.tgfoid
		WHERE t.tgrelid='public.workflow_work_items'::regclass AND t.tgname='scanner_public_advisory_completion_guard'`,
	).Scan(&tgtype, &tgattr, &statusAttnum, &hasQual, &tgenabled, &definition, &prosrc); err != nil {
		t.Fatalf("read the guard trigger: %v", err)
	}
	// 19 is ROW (1) | BEFORE (2) | UPDATE (16).
	if tgtype != 19 || tgattr != statusAttnum || !hasQual || tgenabled != "O" {
		t.Fatalf("guard trigger tgtype=%d tgattr=%s (status is %s) qual=%v enabled=%s; want 19, status, a WHEN qual, O\n%s",
			tgtype, tgattr, statusAttnum, hasQual, tgenabled, definition)
	}
	var names string
	if err := f.admin.QueryRowContext(f.ctx, `SELECT string_agg(tgname, ',' ORDER BY tgname) FROM pg_trigger
		WHERE tgrelid='public.workflow_work_items'::regclass AND NOT tgisinternal`).Scan(&names); err != nil {
		t.Fatalf("list workflow_work_items triggers: %v", err)
	}
	if names != "scanner_public_advisory_completion_guard,workflow_scanner_image_attempt_state" {
		t.Fatalf("workflow_work_items triggers = %s, want the guard and the image attempt state trigger", names)
	}
	return prosrc
}

// TestPublicAdvisoryCompletionGuardTransitionMatrixLive proves migration 372
// changes when the guard is entered, never what it decides: over every
// (class, OLD status, NEW status or NULL) cell the owner sees the same
// outcome under the 372 scoped trigger and the 260 unscoped one, the
// function source equals the shipped 260 body, and a re-apply of 372 changes
// nothing. A registered completion without a current protected publication
// is still rejected.
func TestPublicAdvisoryCompletionGuardTransitionMatrixLive(t *testing.T) {
	f := newCompletionGuardFixture(t)
	seedCompletionGuardCells(t, f)

	shippedBody := completionGuardFunctionBody(t)
	if prosrc := completionGuardCatalog(t, f); prosrc != shippedBody {
		t.Fatalf("guard function source differs from the shipped 260 body:\n%s", prosrc)
	}
	completionGuardApply(t, f, completionGuardWhenMigration)
	if prosrc := completionGuardCatalog(t, f); prosrc != shippedBody {
		t.Fatalf("guard function source changed on a re-apply of 372:\n%s", prosrc)
	}

	scoped := runCompletionGuardMatrix(t, f, f.admin, true)
	const rejected = "P0001: public advisory claim lacks current protected publication"
	for cell, want := range map[completionGuardCell]string{
		{"registered", "pending", "completed"}:        rejected,
		{"registered", "claimed", "completed"}:        rejected,
		{"unregistered", "claimed", "completed"}:      "ok",
		{"other", "claimed", "completed"}:             "ok",
		{"registered", "completed", "completed"}:      "ok",
		{"registered", "pending", "failed_terminal"}:  "ok",
		{"registered", "claimed", "failed_retryable"}: "ok",
	} {
		if got := scoped[cell]; got != want {
			t.Errorf("372 cell %s = %q, want %q", cell, got, want)
		}
	}
	if len(scoped) != 126 {
		t.Fatalf("matrix ran %d cells, want 126", len(scoped))
	}

	// Control, last: the 260 unscoped trigger gives every cell the same outcome.
	completionGuardApply(t, f, completionGuardBaseMigration)
	unscoped := runCompletionGuardMatrix(t, f, f.admin, true)
	for cell, got := range scoped {
		if unscoped[cell] != got {
			t.Errorf("cell %s: 372 gives %q, 260 gives %q", cell, got, unscoped[cell])
		}
	}
}

// TestPublicAdvisoryCompletionGuardFiresOnlyForGuardedTransitionsLive runs
// the 108 non-NULL cells as a role with no registrations grant under
// force_generic_plan. Entering the guard costs that role 42501, so the cells
// that fail are exactly the cells where the trigger runs the function: the
// ten vulnerability_intelligence completions from a non-completed status.
// Under the 260 unscoped trigger every cell fails.
func TestPublicAdvisoryCompletionGuardFiresOnlyForGuardedTransitionsLive(t *testing.T) {
	f := newCompletionGuardFixture(t)
	seedCompletionGuardCells(t, f)
	role := newCompletionGuardRetireRole(t, f, "matrix_generic", "force_generic_plan")

	guarded := 0
	for cell, got := range runCompletionGuardMatrix(t, f, role.db, false) {
		want := "ok"
		if completionGuardGuarded(cell) {
			want = "42501"
			guarded++
		}
		if got != want {
			t.Errorf("372 cell %s as the role = %q, want %q", cell, got, want)
		}
	}
	if guarded != 10 {
		t.Fatalf("guarded cells = %d, want 10", guarded)
	}

	// Control, last: the 260 unscoped trigger enters the guard for every cell.
	completionGuardApply(t, f, completionGuardBaseMigration)
	control := newCompletionGuardRetireRole(t, f, "matrix_control", "force_generic_plan")
	for cell, got := range runCompletionGuardMatrix(t, f, control.db, false) {
		if got != "42501" {
			t.Errorf("260 cell %s as the role = %q, want 42501", cell, got)
		}
	}
}
