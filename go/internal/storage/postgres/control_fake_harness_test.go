// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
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

// sourceBackpressureTestConfig mirrors the proposed source-backpressure
// thresholds at test scale for the status publication proofs.
func sourceBackpressureTestConfig() workflow.SourceBackpressureConfig {
	return workflow.SourceBackpressureConfig{
		EngageAge:     time.Hour,
		ReleaseAge:    15 * time.Minute,
		DepthFloor:    25,
		GrantDelay:    2 * time.Second,
		MaxEngagement: 30 * time.Minute,
	}
}

// collectorInstanceProjectionGoldenRow is one pinned version-1 derivation
// for the root live proofs; the unit corpus lives with the derivation in
// workflow/control.
type collectorInstanceProjectionGoldenRow struct {
	name           string
	configuration  string
	scanInterval   sql.NullString
	wantHosted     bool
	wantIntervalNS sql.NullInt64
	wantMalformed  bool
}

func collectorInstanceProjectionMigration(t *testing.T) Definition {
	t.Helper()
	return Definition{
		Name: "collector_instances_projection",
		Path: "test/367_collector_instances_projection.sql",
		SQL:  pgshared.CollectorInstanceProjectionSchemaSQL,
	}
}

var collectorInstanceProjectionGolden = []collectorInstanceProjectionGoldenRow{
	// extension_hosted: a document that fails to decode as an activation
	// config counts as hosted, because the generic planner owns its error.
	{name: "host string", configuration: `{"host": "https://x"}`, wantHosted: true},
	{name: "runtime string", configuration: `{"runtime": "x"}`, wantHosted: true},
	{name: "publisher number", configuration: `{"publisher": 7}`, wantHosted: true},
	{name: "schema_version number", configuration: `{"schema_version": 7}`, wantHosted: true},
	{
		name:          "full activation document",
		configuration: `{"runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.example", "config_handle": "example", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		wantHosted:    true,
	},
	{name: "blank", configuration: ``, wantHosted: false},
	{name: "empty object", configuration: `{}`, wantHosted: false},
	{name: "array", configuration: `[]`, wantHosted: true},
	{name: "string", configuration: `"x"`, wantHosted: true},
	{name: "null", configuration: `null`, wantHosted: false},
	{name: "number", configuration: `7`, wantHosted: true},
	{name: "in-tree target", configuration: `{"targets": [{"org": "eshu-hq"}]}`, wantHosted: false},
	// scan_interval: NULL unless set and readable; a set value keeps its sign.
	{name: "interval 15m", configuration: `{"scan_interval": "15m"}`, scanInterval: nullText(`"15m"`), wantIntervalNS: nanos(15 * time.Minute)},
	{name: "interval 0s", configuration: `{"scan_interval": "0s"}`, scanInterval: nullText(`"0s"`), wantIntervalNS: nanos(0)},
	{name: "interval -5m", configuration: `{"scan_interval": "-5m"}`, scanInterval: nullText(`"-5m"`), wantIntervalNS: nanos(-5 * time.Minute)},
	{name: "interval number", configuration: `{"scan_interval": 12}`, scanInterval: nullText(`12`), wantMalformed: true},
	{name: "interval null", configuration: `{"scan_interval": null}`, scanInterval: nullText(`null`), wantMalformed: true},
	{name: "interval empty string", configuration: `{"scan_interval": ""}`, scanInterval: nullText(`""`)},
	{name: "interval bogus", configuration: `{"scan_interval": "bogus"}`, scanInterval: nullText(`"bogus"`), wantMalformed: true},
	{name: "interval max hours", configuration: `{"scan_interval": "2562047h"}`, scanInterval: nullText(`"2562047h"`), wantIntervalNS: nanos(2562047 * time.Hour)},
	{name: "interval overflow", configuration: `{"scan_interval": "2562048h"}`, scanInterval: nullText(`"2562048h"`), wantMalformed: true},
	{name: "interval absent", configuration: `{"provider": "github"}`},
	// #12470: a component activation's top-level scan_interval sizes the
	// status window like any other instance's.
	{
		name:           "activation with scan_interval",
		configuration:  `{"host": {"scope": {"id": "aws:123456789012:us-east-1:core", "kind": "aws"}, "source_system": "aws"}, "runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.collector.aws", "config_handle": "aws-core", "scan_interval": "24h", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		scanInterval:   nullText(`"24h"`),
		wantHosted:     true,
		wantIntervalNS: nanos(24 * time.Hour),
	},
}

const workflowControlIntegrationDSNEnv = "ESHU_POSTGRES_DSN"

func openWorkflowControlIntegrationStore(t *testing.T) (*sql.DB, *WorkflowControlStore) {
	t.Helper()
	db, ctx := openIsolatedLiveDB(t, "workflow_control",
		workflowControlIntegrationDSNEnv+" is not set; skipping Postgres integration test")
	store := NewWorkflowControlStore(SQLDB{DB: db})
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}
	return db, store
}

func nullText(value string) sql.NullString { return sql.NullString{String: value, Valid: true} }

func nanos(d time.Duration) sql.NullInt64 { return sql.NullInt64{Int64: int64(d), Valid: true} }

// sourceBackpressureFakeDB scripts QueryContext responses in call order
// for the status publication proofs.
type sourceBackpressureFakeDB struct {
	responses []fakeRows
	queries   []string
	execs     []sourceBackpressureExec
}

type sourceBackpressureExec struct {
	query string
	args  []any
}

func (f *sourceBackpressureFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	if len(f.responses) == 0 {
		return &fakeRows{}, nil
	}
	next := f.responses[0]
	f.responses = f.responses[1:]
	return &next, nil
}

func (f *sourceBackpressureFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, sourceBackpressureExec{query: query, args: args})
	return sourceBackpressureResult{}, nil
}

type sourceBackpressureResult struct{}

func (sourceBackpressureResult) LastInsertId() (int64, error) { return 0, nil }
func (sourceBackpressureResult) RowsAffected() (int64, error) { return 1, nil }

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

func newPublicAdvisoryProjection(configuration canonicalCollectorConfiguration) publicAdvisoryProjection {
	derived := deriveCollectorInstanceProjection(configuration.Text, configuration.ScanInterval)
	projection := publicAdvisoryProjection{
		ExtensionHosted: derived.ExtensionHosted,
		Version:         CollectorInstanceProjectionVersion,
		SourceSHA256:    hex.EncodeToString(collectorInstanceConfigurationSHA256(configuration.Text)),
	}
	if interval := derived.ScanIntervalNanoseconds(); interval.Valid {
		projection.ScanIntervalNS = &interval.Int64
	}
	return projection
}

// Integration seeding helpers for the root live proofs that stayed in
// this package (the workflow/control proofs carry their own copy).
func mustCreateRun(t *testing.T, store *WorkflowControlStore, ctx context.Context, run workflow.Run) {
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
