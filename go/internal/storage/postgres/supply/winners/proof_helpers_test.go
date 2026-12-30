// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	fanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	postgresproof "github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// proof_helpers_test.go holds copies of the
// root proof helpers the relocated winners proofs and proof exports
// share; the originals stay in the root package for its remaining tests.

const upsertIngestionScopeQuery = `
WITH gate AS (
    SELECT state, retirement_id FROM repository_retirements
    WHERE repo_id = $7 AND readmitted_at IS NULL LIMIT 1
)
INSERT INTO ingestion_scopes (
    scope_id,
    scope_kind,
    source_system,
    source_key,
    parent_scope_id,
    collector_kind,
    partition_key,
    observed_at,
    ingested_at,
    status,
    active_generation_id,
    payload
)
SELECT
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb
WHERE NOT EXISTS (SELECT 1 FROM gate WHERE state <> 'complete')
ON CONFLICT (scope_id) DO UPDATE SET
    scope_kind = EXCLUDED.scope_kind,
    source_system = EXCLUDED.source_system,
    source_key = EXCLUDED.source_key,
    parent_scope_id = EXCLUDED.parent_scope_id,
    collector_kind = EXCLUDED.collector_kind,
    partition_key = EXCLUDED.partition_key,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    status = CASE
        WHEN ingestion_scopes.active_generation_id IS NOT NULL
            AND EXCLUDED.active_generation_id IS NULL
            AND EXCLUDED.status = 'pending'
        THEN ingestion_scopes.status
        ELSE EXCLUDED.status
    END,
    active_generation_id = CASE
        WHEN EXCLUDED.active_generation_id IS NOT NULL THEN EXCLUDED.active_generation_id
        ELSE ingestion_scopes.active_generation_id
    END,
    payload = EXCLUDED.payload
RETURNING (SELECT state FROM gate), (SELECT retirement_id FROM gate)
`

type protectedPublishProof struct {
	ctx              context.Context
	admin            *sql.DB
	worker           *sql.DB
	policyRevision   int
	databaseIdentity string
}

func openProtectedPublishProof(t *testing.T) *protectedPublishProof {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the protected publish proof")
	}
	// The family DSN names the proof's working database (for example "eshu" in
	// the reducer contention gate); the disposable helpers require the
	// administrative "postgres" database, so derive it the way
	// openIsolatedLiveDB does instead of passing the family DSN through.
	adminDSN := disposableAdminDSN(t, dsn)
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, admin := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)

	for _, function := range []string{
		"eshu_security.authorize_impact_publication_v1",
		"eshu_security.publish_impact_publication_v1",
	} {
		var exists bool
		if err := admin.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_proc WHERE oid = to_regprocedure($1))`, function+"(text,text,bigint,jsonb,bigint,uuid)").Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("protected publisher %s is not implemented: complete protected writes cannot commit", function)
		}
	}

	const roleName = "publish_proof_worker"
	const rolePassword = "local-proof-only"
	if _, err := admin.ExecContext(ctx, `DROP ROLE IF EXISTS "`+roleName+`"`); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `CREATE ROLE "`+roleName+`" LOGIN PASSWORD '`+rolePassword+`'`); err != nil {
		t.Fatalf("create proof worker role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP ROLE IF EXISTS "`+roleName+`"`)
	})
	var roleOID int64
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname=$1`, roleName).Scan(&roleOID); err != nil {
		t.Fatal(err)
	}
	const policyRevision = 929901
	const databaseIdentity = "11111111-2222-4333-8444-555555555555"
	if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_policy_state
		(policy_revision, database_oid, database_identity, system_identifier,
		 inventory_version, owner_role_oid, authority_epoch, active)
		SELECT $1, (SELECT oid FROM pg_database WHERE datname=current_database()), $2,
		 (SELECT system_identifier FROM pg_control_system()), 1,
		 (SELECT oid FROM pg_roles WHERE rolname=current_user), 1, TRUE`,
		policyRevision, databaseIdentity); err != nil {
		t.Fatalf("seed proof policy state: %v", err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_contracts
		(contract_id, policy_revision, workload_class, connection_route, profile,
		 session_role_oid, effective_role_oid, enabled)
		VALUES ('proof-runtime-writer',$1,'scanner-worker','writer','runtime-writer',$2,$2,TRUE)`,
		policyRevision, roleOID); err != nil {
		t.Fatalf("seed proof worker contract: %v", err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_advisory_desired_policy
		(desired_revision, desired_sha256) VALUES (1,$1)`,
		strings.Repeat("0", 64)); err != nil {
		t.Fatalf("seed desired advisory policy: %v", err)
	}
	var dbName string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	// Inventory-required privileges first: the protected capability assert
	// fail-closes on any required grant the worker lacks, so every required
	// runtime-writer row is granted from the inventory itself.
	grantInventoryRequired(t, ctx, admin, roleName, "runtime-writer")
	grantImpactWriterPregrants(t, ctx, admin, dbName, roleName)
	workerDSN, err := proofWorkerDSN(adminDSN, dbName, roleName, rolePassword)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := sql.Open("pgx", workerDSN)
	if err != nil {
		t.Fatal(err)
	}
	worker.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = worker.Close() })

	return &protectedPublishProof{
		ctx: ctx, admin: admin, worker: worker,
		policyRevision: policyRevision, databaseIdentity: databaseIdentity,
	}
}

func newSupplyChainImpactTxForTest(tx db.Transaction, instruments *telemetry.Instruments) *winners.SupplyChainImpactTx {
	return winners.NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(tx, instruments, nil, nil, 0, 0))
}

func disposableAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	return postgresproof.DisposableAdminDSN(t, dsn)
}

func grantInventoryRequired(t *testing.T, ctx context.Context, admin *sql.DB, role, profile string) {
	t.Helper()
	rows, err := admin.QueryContext(ctx, `SELECT object_kind, object_identity, privilege_name
		FROM eshu_security.role_acl_inventory
		WHERE inventory_version=1 AND profile=$1 AND required AND object_kind<>'table_owner'`, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	quoted := `"` + role + `"`
	for rows.Next() {
		var kind, identity, privilege string
		if err := rows.Scan(&kind, &identity, &privilege); err != nil {
			t.Fatal(err)
		}
		var statement string
		switch kind {
		case "table":
			statement = `GRANT ` + privilege + ` ON TABLE ` + identity + ` TO ` + quoted
		case "function":
			statement = `GRANT ` + privilege + ` ON FUNCTION ` + identity + ` TO ` + quoted
		case "schema":
			statement = `GRANT ` + privilege + ` ON SCHEMA ` + identity + ` TO ` + quoted
		default:
			t.Fatalf("unsupported inventory kind %q for %s", kind, identity)
		}
		if _, err := admin.ExecContext(ctx, statement); err != nil {
			t.Fatalf("grant %s on %s: %v", privilege, identity, err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func grantImpactWriterPregrants(t *testing.T, ctx context.Context, admin *sql.DB, dbName, roleName string) {
	t.Helper()
	for _, statement := range []string{
		`GRANT CONNECT ON DATABASE "` + dbName + `" TO "` + roleName + `"`,
		// Ordinary fact and admission DML the writer path issues outside
		// any DEFINER body. Base-table privileges are a DBA pregrant outside
		// the migration set (243a); the proof grants them explicitly.
		`GRANT SELECT, INSERT, UPDATE ON supply_chain_impact_write_admission TO "` + roleName + `"`,
		// The impact writer records per-scope pass state in the same
		// transaction (#10389): an ordinary base table, so a DBA pregrant
		// like the admission table above.
		`GRANT SELECT, INSERT, UPDATE ON supply_chain_impact_scope_pass_state TO "` + roleName + `"`,
		`GRANT SELECT, INSERT, UPDATE ON fact_records TO "` + roleName + `"`,
		// The impact writer keeps the per-support table current in the same
		// transaction (#10880 PR-B1): upsert and retraction delete. An ordinary base
		// table, so a DBA pregrant like the admission table above. The old-writer
		// fence trigger needs no grant for any login: its function runs as the
		// owner (migration 338), and this writer's transaction sets the
		// supports_v1 setting so the trigger skips its rows anyway.
		`GRANT SELECT, INSERT, UPDATE, DELETE ON supply_chain_impact_finding_supports TO "` + roleName + `"`,
		// The writer's two retraction statements record the keys they retract in the same
		// transaction (#10880 PR-C1, migration 351): the record is read for the keys it
		// already holds (NOT EXISTS) and inserted into. An ordinary base table, so a DBA
		// pregrant like the supports table; rows leave it through the generation foreign key
		// cascade, which the owner runs. The scope-delete and scanner capture functions
		// (migrations 352, 353) are SECURITY DEFINER and need no grant for any login.
		`GRANT SELECT, INSERT ON supply_chain_impact_retracted_finding_keys TO "` + roleName + `"`,
		// The first-seen stamp claim (#11031, migration 357) inserts one row per
		// stable fact key and reads it back in the same transaction. An ordinary
		// base table, so a DBA pregrant like the tables above; ON CONFLICT DO
		// NOTHING never updates and nothing deletes, so INSERT plus SELECT
		// suffice. (The runtime-writer login owns its tables in QA/prod, so this
		// grant only matters to least-privilege proofs like this one.)
		`GRANT SELECT, INSERT ON supply_chain_impact_finding_first_seen TO "` + roleName + `"`,
		// The change set behind the holder fan-out (#9695) reads scope_generations
		// inside the write transaction to find the previous generation. The
		// runtime-writer login already needs this SELECT on main, for every
		// reducer claim (storage/postgres/reducer_generation_filter_sql.go:121-123)
		// and for the impact load (storage/postgres/facts/impact/branches.go:82).
		// It is an ordinary base table, not a protected object; the inventory
		// above is unchanged.
		`GRANT SELECT ON scope_generations TO "` + roleName + `"`,
		// The Go-evidence recheck at the end of the write transaction (#11327) reads
		// the go scope's active pointer. The runtime-writer login already reads
		// ingestion_scopes for every reducer claim, so this is the same ordinary
		// base-table SELECT, listed here so a restricted login that lacks it fails
		// the proof instead of production.
		`GRANT SELECT ON ingestion_scopes TO "` + roleName + `"`,
		// The writer stages the identifiers of the findings it wrote in the
		// same transaction (#9805, #10837 direction C). Like fact_records,
		// the staging queue is an ordinary base table whose privileges are a
		// DBA pregrant: INSERT plus the ordering sequence (the collapsed
		// version math runs as the maintainer, not the writer, so the writer
		// needs no UPDATE and no log grant for the capture itself; the log
		// grants below stay for the pre-existing paths that share this role).
		`GRANT INSERT ON supply_chain_impact_winners_dirty_staging TO "` + roleName + `"`,
		`GRANT USAGE ON SEQUENCE supply_chain_impact_winners_dirty_staging_seq TO "` + roleName + `"`,
		`GRANT SELECT, INSERT, UPDATE ON supply_chain_impact_winners_dirty_log TO "` + roleName + `"`,
		`GRANT USAGE ON SEQUENCE supply_chain_impact_winners_dirty_log_seq_seq TO "` + roleName + `"`,
	} {
		if _, err := admin.ExecContext(ctx, statement); err != nil {
			t.Fatalf("grant proof privilege: %v", err)
		}
	}
}

func proofWorkerDSN(adminDSN, dbName, role, password string) (string, error) {
	parsed, err := url.Parse(adminDSN)
	if err != nil {
		return "", fmt.Errorf("parse admin DSN: %w", err)
	}
	parsed.User = url.UserPassword(role, password)
	parsed.Path = "/" + dbName
	return parsed.String(), nil
}

func addPendingGenErr(ctx context.Context, rawDB *sql.DB, scope, gen string) error {
	_, err := rawDB.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3::timestamptz, $3::timestamptz, 'pending', NULL, '{}'::jsonb)`,
		gen, scope, keyedNow)
	return err
}

func activateScopeErr(ctx context.Context, rawDB *sql.DB, scope, from, to string, clock time.Time) error {
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, from}},
		{`UPDATE scope_generations SET status = 'active', activated_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, to}},
		{ActivationPointerMoveSQLForTest, []any{clock, scope, to}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
