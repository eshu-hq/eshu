// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// fakeBeginnerExecQueryer is the transactional fake the root claim and
// recovery proofs share; the workflow control proofs carry their own copy
// in workflow/control now that the store lives there.
type fakeBeginnerExecQueryer struct {
	fakeExecQueryer
	beginErr   error
	commitErr  error
	committed  bool
	rolledBack bool
}

func (f *fakeBeginnerExecQueryer) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeTransaction{owner: f}, nil
}

type fakeTransaction struct {
	owner *fakeBeginnerExecQueryer
}

func (tx *fakeTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.owner.ExecContext(ctx, query, args...)
}

func (tx *fakeTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.owner.QueryContext(ctx, query, args...)
}

func (tx *fakeTransaction) Commit() error {
	if tx.owner.commitErr != nil {
		return tx.owner.commitErr
	}
	tx.owner.committed = true
	return nil
}

func (tx *fakeTransaction) Rollback() error {
	tx.owner.rolledBack = true
	return nil
}

const collectorInstanceProjectionReaderColumns = "instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current"

var collectorInstanceProjectionRoleSeq atomic.Int64

func collectorInstanceProjectionReaderConn(t *testing.T, ctx context.Context, database *sql.DB, extraGrants ...string) (*sql.Conn, string) {
	t.Helper()
	role := fmt.Sprintf("projection_reader_%d_%d", time.Now().UnixNano(), collectorInstanceProjectionRoleSeq.Add(1))
	statements := []string{
		`CREATE ROLE ` + role + ` NOLOGIN`,
		`GRANT USAGE ON SCHEMA public TO ` + role,
		`GRANT SELECT (` + collectorInstanceProjectionReaderColumns + `) ON collector_instances TO ` + role,
	}
	for _, grant := range extraGrants {
		statements = append(statements, strings.ReplaceAll(grant, "{role}", role))
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DROP OWNED BY `+role)
		_, _ = database.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
	})
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("pin a connection: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `RESET ROLE`)
		_ = conn.Close()
	})
	if _, err := conn.ExecContext(ctx, `SET ROLE `+role); err != nil {
		t.Fatalf("set role: %v", err)
	}
	return conn, role
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

type projectedInstance struct {
	instanceID      string
	kind            string
	enabled         bool
	deactivated     bool
	extensionHosted bool
	scanInterval    time.Duration
}

func readProjectedInstances(t *testing.T, ctx context.Context, conn *sql.Conn) []projectedInstance {
	t.Helper()
	rows, err := conn.QueryContext(ctx, `SELECT `+collectorInstanceProjectionReaderColumns+`
FROM collector_instances ORDER BY collector_kind, instance_id`)
	if err != nil {
		t.Fatalf("projected read: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []projectedInstance
	for rows.Next() {
		var row projectedInstance
		var deactivatedAt sql.NullTime
		var hosted sql.NullBool
		var intervalNS sql.NullInt64
		var current bool
		if err := rows.Scan(&row.instanceID, &row.kind, &row.enabled, &deactivatedAt, &hosted, &intervalNS, &current); err != nil {
			t.Fatalf("scan projected row: %v", err)
		}
		if !current || !hosted.Valid {
			t.Fatalf("row %s projection_current=%t extension_hosted=%+v, want every reconciled row current", row.instanceID, current, hosted)
		}
		row.deactivated, row.extensionHosted, row.scanInterval = deactivatedAt.Valid, hosted.Bool, time.Duration(intervalNS.Int64)
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("projected read: %v", err)
	}
	return got
}

func coreInstances(t *testing.T, ctx context.Context, database *sql.DB) []projectedInstance {
	t.Helper()
	instances, err := statusstore.ListCoordinatorCollectorInstances(ctx, SQLDB{DB: database})
	if err != nil {
		t.Fatalf("listCoordinatorCollectorInstances() error = %v", err)
	}
	got := make([]projectedInstance, 0, len(instances))
	for _, instance := range instances {
		got = append(got, projectedInstance{
			instanceID: instance.InstanceID, kind: instance.CollectorKind, enabled: instance.Enabled,
			deactivated: !instance.DeactivatedAt.IsZero(), extensionHosted: instance.ExtensionHosted,
			scanInterval: instance.ScanInterval,
		})
	}
	return got
}

type projectionState struct {
	hosted     sql.NullBool
	intervalNS sql.NullInt64
	version    sql.NullInt64
	current    bool
}

func projectionRow(t *testing.T, ctx context.Context, database *sql.DB, instanceID string) projectionState {
	t.Helper()
	var state projectionState
	if err := database.QueryRowContext(ctx, `SELECT extension_hosted, scan_interval_ns, projection_version, projection_current
FROM collector_instances WHERE instance_id = $1`, instanceID).Scan(&state.hosted, &state.intervalNS, &state.version, &state.current); err != nil {
		t.Fatalf("read projection of %s: %v", instanceID, err)
	}
	return state
}

var projectedStoreGrants = []string{
	`GRANT USAGE ON SCHEMA public TO {role}`,
	`GRANT SELECT (instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns,
    projection_current) ON collector_instances TO {role}`,
	`GRANT SELECT (work_item_id, collector_kind, collector_instance_id, scope_id, status, updated_at,
    last_failure_class, last_failure_operation) ON workflow_work_items TO {role}`,
	`GRANT SELECT, INSERT (collector_kind, collector_instance_id, scope_id, failure_class, failure_at, work_item_id,
    reason, actor_class, actor_id_hash, correlation_id, acknowledged_at) ON collector_terminal_failure_acknowledgements TO {role}`,
	`GRANT UPDATE (failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, correlation_id,
    acknowledged_at) ON collector_terminal_failure_acknowledgements TO {role}`,
}

var projectedStoreRoleSeq atomic.Int64

func (f *terminalFailureLiveFixture) projectedStorePool() *sql.DB {
	f.t.Helper()
	role := fmt.Sprintf("projected_store_%d_%d", time.Now().UnixNano(), projectedStoreRoleSeq.Add(1))
	f.exec(`CREATE ROLE ` + role + ` NOLOGIN`)
	f.t.Cleanup(func() {
		_, _ = f.database.Exec(`DROP OWNED BY ` + role)
		_, _ = f.database.Exec(`DROP ROLE IF EXISTS ` + role)
	})
	for _, grant := range projectedStoreGrants {
		f.exec(strings.ReplaceAll(grant, "{role}", role))
	}
	var name string
	if err := f.database.QueryRowContext(f.ctx, `SELECT current_database()`).Scan(&name); err != nil {
		f.t.Fatalf("read database name: %v", err)
	}
	dsn, err := postgresproof.WithDatabase(disposableAdminDSN(f.t, os.Getenv("ESHU_POSTGRES_DSN")), name)
	if err != nil {
		f.t.Fatalf("derive DSN: %v", err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		f.t.Fatalf("parse DSN: %v", err)
	}
	cfg.RuntimeParams["role"] = role
	cfg.RuntimeParams["search_path"] = "public"
	pool := stdlib.OpenDB(*cfg)
	f.t.Cleanup(func() { _ = pool.Close() })
	if _, err := pool.ExecContext(f.ctx, `SELECT configuration FROM collector_instances`); sqlState(err) != "42501" {
		f.t.Fatalf("configuration under the projected role: err = %v, want 42501", err)
	}
	return pool
}

const workflowControlIntegrationDSNEnv = "ESHU_POSTGRES_DSN"

func openWorkflowControlIntegrationStore(t *testing.T) (*sql.DB, *workflowcontrol.WorkflowControlStore) {
	t.Helper()
	db, ctx := openIsolatedLiveDB(t, "workflow_control",
		workflowControlIntegrationDSNEnv+" is not set; skipping Postgres integration test")
	store := workflowcontrol.NewWorkflowControlStore(SQLDB{DB: db})
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}
	return db, store
}

// reconcilePublicAdvisoriesQueryForTest mirrors the control store's
// reconcile statement for the advisory live proofs that seed policy state
// directly.
const reconcilePublicAdvisoriesQueryForTest = `
SELECT eshu_security.reconcile_public_advisories_v1(
    $1,$2,$3::jsonb,$4,$5::uuid)`

// Scanner proof principals for the advisory live proofs (the workflow
// control proofs carry their own copy in workflow/control).
const (
	scannerProofDatabaseIdentity = "11111111-2222-4333-8444-555555555555"
	scannerProofPolicyRevision   = int64(1)
	scannerProofRolePassword     = "local-proof-only"
)

type scannerProofRole struct {
	name string
	oid  int64
	db   *sql.DB
}

type scannerProofPrincipals struct {
	admin       *sql.DB
	producer    *scannerProofRole
	coordinator *scannerProofRole
	worker      *scannerProofRole
}

func mustCreateScannerProofRole(t *testing.T, admin *sql.DB, ctx context.Context, suffix string) *scannerProofRole {
	t.Helper()
	name := fmt.Sprintf("scanner_proof_%s_%d", suffix, time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, `CREATE ROLE "`+name+`" LOGIN PASSWORD '`+scannerProofRolePassword+`'`); err != nil {
		t.Fatal(err)
	}
	var oid int64
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname=$1`, name).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	dsn, err := url.Parse(os.Getenv(workflowControlIntegrationDSNEnv))
	if err != nil {
		t.Fatal(err)
	}
	var currentDB string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&currentDB); err != nil {
		t.Fatal(err)
	}
	dsn.User = url.UserPassword(name, scannerProofRolePassword)
	dsn.Path = "/" + currentDB
	pool, err := sql.Open("pgx", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `GRANT CONNECT ON DATABASE "`+currentDB+`" TO "`+name+`"`); err != nil {
		_ = pool.Close()
		t.Fatal(err)
	}
	role := &scannerProofRole{name: name, oid: oid, db: pool}
	t.Cleanup(func() {
		_ = pool.Close()
		_, _ = admin.ExecContext(context.Background(), `DROP ROLE IF EXISTS "`+name+`"`)
	})
	return role
}

// mustGrantScannerProofPrivileges grants exactly the inventory-required
// privileges for the profile plus working DML on ordinary lane tables.
// Anything more (protected DML, foreign EXECUTE, schema CREATE) would trip
// the fail-closed ACL mismatch the deployment guards rely on.
func mustGrantScannerProofPrivileges(t *testing.T, admin *sql.DB, ctx context.Context, role *scannerProofRole, profile string) {
	t.Helper()
	quoted := `"` + role.name + `"`
	// Inventory-required privileges first: every required row must hold and
	// every non-required row must not, so each grant below names the row's
	// own privilege. Sequences, protected DML, schema CREATE and foreign
	// EXECUTE stay absent exactly as the inventory demands; SECURITY
	// DEFINER bodies run with the owner's rights, so callers need no
	// sequence or table rights beyond these rows.
	rows, err := admin.QueryContext(ctx, `SELECT object_kind, object_identity, privilege_name
		FROM eshu_security.role_acl_inventory
		WHERE inventory_version=1 AND profile=$1 AND required AND object_kind<>'table_owner'`, profile)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var kind, identity, privilege string
		if err := rows.Scan(&kind, &identity, &privilege); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		statement := ""
		switch kind {
		case "table":
			statement = `GRANT ` + privilege + ` ON TABLE ` + identity + ` TO ` + quoted
		case "function":
			statement = `GRANT ` + privilege + ` ON FUNCTION ` + identity + ` TO ` + quoted
		case "schema":
			statement = `GRANT ` + privilege + ` ON SCHEMA ` + identity + ` TO ` + quoted
		default:
			_ = rows.Close()
			t.Fatalf("unsupported inventory kind %q for %s", kind, identity)
		}
		if _, err := admin.ExecContext(ctx, statement); err != nil {
			_ = rows.Close()
			t.Fatalf("grant %s on %s: %v", privilege, identity, err)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	// Working DML on ordinary tables the inventory does not constrain.
	// Anything the inventory forbids for this profile stays ungranted.
	grantWorking := func(privilege, tables string) {
		forbidden, err := admin.QueryContext(ctx, `SELECT object_identity
			FROM eshu_security.role_acl_inventory
			WHERE inventory_version=1 AND profile=$1 AND NOT required
			  AND object_kind='table' AND privilege_name=$2`, profile, privilege)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = forbidden.Close() }()
		denied := map[string]bool{}
		for forbidden.Next() {
			var identity string
			if err := forbidden.Scan(&identity); err != nil {
				t.Fatal(err)
			}
			denied[identity] = true
		}
		if err := forbidden.Err(); err != nil {
			t.Fatal(err)
		}
		allowed := []string{}
		for _, table := range strings.Split(tables, ",") {
			table = strings.TrimSpace(table)
			if !denied["public."+table] {
				allowed = append(allowed, table)
			}
		}
		if len(allowed) == 0 {
			return
		}
		if _, err := admin.ExecContext(ctx, `GRANT `+privilege+` ON `+
			strings.Join(allowed, ",")+" TO "+quoted); err != nil {
			t.Fatal(err)
		}
	}
	grantWorking("SELECT", `workflow_runs,workflow_work_items,workflow_claims,collector_instances,
		tenants,workspaces,tenant_scope_grants,
		scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts,
		scanner_image_discovery_cursors`)
	grantWorking("INSERT", `workflow_runs,workflow_work_items,workflow_claims,
		scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts`)
	grantWorking("UPDATE", `workflow_runs,workflow_work_items,workflow_claims,
		tenants,workspaces,tenant_scope_grants,
		scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts`)
	grantWorking("DELETE", `workflow_runs,workflow_work_items,workflow_claims,
		scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts`)
}

func mustSeedScannerProofPolicy(t *testing.T, admin *sql.DB, ctx context.Context, principals *scannerProofPrincipals) {
	t.Helper()
	contracts := []struct {
		role          *scannerProofRole
		workload, way string
		profile       string
	}{
		{principals.producer, "scanner-producer", "producer", "typed-source-producer"},
		{principals.coordinator, "workflow-coordinator", "control", "authority-control"},
		{principals.worker, "scanner-worker", "writer", "runtime-writer"},
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_policy_state
		(policy_revision, database_oid, database_identity, system_identifier,
		 inventory_version, owner_role_oid, authority_epoch, active)
		SELECT $1, (SELECT oid FROM pg_database WHERE datname=current_database()), $2,
		 (SELECT system_identifier FROM pg_control_system()), 1,
		 (SELECT oid FROM pg_roles WHERE rolname=current_user), 1, TRUE`,
		scannerProofPolicyRevision, scannerProofDatabaseIdentity); err != nil {
		t.Fatal(err)
	}
	for _, contract := range contracts {
		if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_contracts
			(contract_id, policy_revision, workload_class, connection_route, profile,
			 session_role_oid, effective_role_oid, enabled)
			VALUES ($1,$2,$3,$4,$5,$6,$6,TRUE)`,
			"proof-"+contract.profile, scannerProofPolicyRevision,
			contract.workload, contract.way, contract.profile, contract.role.oid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_producer_grants
		(principal_oid, producer_instance_id, source_scope_id, producer_class,
		 observation_class, contract_version, active)
		VALUES ($1,'source-instance','source-scope','kubernetes_pod','running_container',1,TRUE)`,
		principals.producer.oid); err != nil {
		t.Fatal(err)
	}
}

// mustStageScannerProofGeneration stages and publishes one terminal page of
// manifest observations through the producer principal and returns the
// observation IDs in intake order.

// publicAdvisoryUnsupportedText mirrors the advisory target source error
// the GHSA reconcile proofs assert on.
const publicAdvisoryUnsupportedText = "public advisory target source unsupported"

// publicAdvisoryProjection is the payload projection shape the advisory
// live proofs encode.
type publicAdvisoryProjection struct {
	ExtensionHosted bool   `json:"extension_hosted"`
	ScanIntervalNS  *int64 `json:"scan_interval_ns"`
	Version         int    `json:"version"`
	SourceSHA256    string `json:"source_sha256"`
}

func newPublicAdvisoryProjection(configuration pgshared.CanonicalCollectorConfiguration) publicAdvisoryProjection {
	derived := pgshared.DeriveCollectorInstanceProjection(configuration.Text, configuration.ScanInterval)
	projection := publicAdvisoryProjection{
		ExtensionHosted: derived.ExtensionHosted,
		Version:         pgshared.CollectorInstanceProjectionVersion,
		SourceSHA256:    hex.EncodeToString(pgshared.CollectorInstanceConfigurationSHA256(configuration.Text)),
	}
	if interval := derived.ScanIntervalNanoseconds(); interval.Valid {
		projection.ScanIntervalNS = &interval.Int64
	}
	return projection
}

// Integration seeding helpers for the root live proofs that stayed in
// this package (the workflow/control proofs carry their own copy).
func mustCreateRun(t *testing.T, store *workflowcontrol.WorkflowControlStore, ctx context.Context, run workflow.Run) {
	t.Helper()
	if err := store.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun() error = %v, want nil", err)
	}
}

func seedRetireUnclaimedRun(t *testing.T, ctx context.Context, database *sql.DB, runID, status string) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ($1, 'schedule', $2, $3, $3)`, runID, status, now,
	); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
}
