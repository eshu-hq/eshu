// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Protected-publish proof helpers shared by the evidence live proofs,
// copied from the root package proof of the same name.

// protectedPublishProof is one disposable database with the protected
// publication policy seeded and a least-privilege worker login connected.
type protectedPublishProof struct {
	ctx              context.Context
	admin            *sql.DB
	worker           *sql.DB
	policyRevision   int
	databaseIdentity string
}

// openProtectedPublishProof builds the protected-publish proof database: the
// runtime-writer role contract, the inventory grants and a worker connection
// that can reach publish_impact_publication_v1 only through the contract.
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
	adminDSN := postgresproof.DisposableAdminDSN(t, dsn)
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

func mustExecProofRow(t *testing.T, ctx context.Context, admin *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := admin.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

// grantImpactWriterPregrants issues the DBA pregrant list a least-privilege
// runtime-writer login needs to run the supply-chain impact writer: the base
// tables the writer touches outside any SECURITY DEFINER body, which the
// role ACL inventory (migration 243a) does not list. Every restricted-role
// impact proof calls it after grantInventoryRequired, so a table the writer
// starts to touch is added here once, not per test. It documents the same
// requirement a database with least-privilege logins must meet in production
// (docs/public/reference/telemetry/supply-chain-impact-supports.md and
// supply-chain-impact-winners.md).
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

func proofWorkerDSN(adminDSN, dbName, role, password string) (string, error) {
	parsed, err := url.Parse(adminDSN)
	if err != nil {
		return "", fmt.Errorf("parse admin DSN: %w", err)
	}
	parsed.User = url.UserPassword(role, password)
	parsed.Path = "/" + dbName
	return parsed.String(), nil
}

var fanOutLiveOrigin = supplychaincore.FanOutOrigin{
	SourceScopeID: "vuln-intel://nvd/cve", SourceGenerationID: "gen-src", SourceIntentID: "intent-src",
}

func fanOutLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Route the proof through the family switch explicitly; the disposable
	// database itself resolves inside the opener.
	_ = supplyChainImpactLiveDSN(t, "#9695 holder fan-out proof")
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Second)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	db.SetMaxOpenConns(24)
	t.Cleanup(func() { _ = db.Close() })
	// The fan-out family plants its frozen finding facts in scoped
	// postgresproof.SeedFindingFacts windows at each seed site, so the proof
	// databases stay armed and the holder reads under test run armed.
	return ctx, db
}

func fanOutLiveStore(db *sql.DB) fanout.SupplyChainImpactFanOutStore {
	return fanout.SupplyChainImpactFanOutStore{
		Beginner: supportsSettledBeginner{db: db}, DB: supportsSettledDB{SQLDB: postgres.SQLDB{DB: db}, db: db}, LeaseOwner: fanOutLiveOwner,
	}
}

func fanOutLiveQueue(db *sql.DB) reducerqueue.ReducerQueue {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, fanOutLiveOwner, time.Minute)
	queue.RetryDelay = time.Second
	queue.MaxAttempts = 5
	queue.ClaimDomains = []reducercontract.Domain{reducercontract.DomainSupplyChainImpact}
	return queue
}

// fanOutGen is the stored generation id for a short name; generation ids are
// unique across scopes, so the scope is part of it.
func fanOutGen(scope, generation string) string { return scope + "/" + generation }

// fanOutSeedScope creates a scope whose active generation is active, plus any
// older generations as superseded.
func fanOutSeedScope(t *testing.T, ctx context.Context, db *sql.DB, scope, active string, older ...string) {
	t.Helper()
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`, scope, now); err != nil {
		t.Fatalf("seed scope %s: %v", scope, err)
	}
	for _, short := range older {
		id := fanOutGen(scope, short)
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'superseded', $3, '{}'::jsonb)`, id, scope, now); err != nil {
			t.Fatalf("seed generation %s: %v", id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`, fanOutGen(scope, active), scope, now); err != nil {
		t.Fatalf("seed active generation %s: %v", active, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, fanOutGen(scope, active)); err != nil {
		t.Fatalf("activate %s: %v", active, err)
	}
}

// fanOutItemID mirrors the queue's stable work-item identity (#11215:
// scope, generation, domain, entity key with ":" and "/" replaced by "_",
// plus "_" and the first 16 hex chars of SHA-256 over the length-prefixed
// raw tuple), so a seeded item and the one the enqueue path would create
// collide the way a real one does.
func fanOutItemID(scope, generation string) string {
	parts := []string{scope, generation, "supply_chain_impact", "supply_chain_impact:" + scope}
	clean := func(part string) string {
		return strings.NewReplacer(":", "_", "/", "_").Replace(strings.TrimSpace(part))
	}
	readable := make([]string, 0, len(parts))
	hash := sha256.New()
	var frame [8]byte
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			readable = append(readable, clean(part))
		}
		binary.BigEndian.PutUint64(frame[:], uint64(len(part)))
		_, _ = hash.Write(frame[:])
		_, _ = hash.Write([]byte(part))
	}
	return "reducer_" + strings.Join(readable, "_") + "_" + hex.EncodeToString(hash.Sum(nil))[:16]
}

// fanOutSeedItem inserts a pending supply_chain_impact item and returns its id.
func fanOutSeedItem(t *testing.T, ctx context.Context, db *sql.DB, scope, generation string) string {
	t.Helper()
	return fanOutSeedItemAt(t, ctx, db, scope, fanOutGen(scope, generation))
}

// fanOutSeedItemAt inserts a pending item at an exact stored generation id.
func fanOutSeedItemAt(t *testing.T, ctx context.Context, db *sql.DB, scope, generation string) string {
	t.Helper()
	id := fanOutItemID(scope, generation)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
  status, attempt_count, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'scope', $2, 'pending', 0,
  jsonb_build_object('entity_key', $1::text, 'reason', 'fanout proof', 'fact_id', $1::text, 'source_system', 'vuln'),
  now() - interval '1 minute', now() - interval '1 minute')`, id, scope, generation); err != nil {
		t.Fatalf("seed item %s: %v", id, err)
	}
	return id
}

// settleSupplyChainImpactSupports fills the supports table from the finding facts
// a test wrote directly (no maintainer ran) and drains the old-writer fence that
// each direct insert marked, so the readiness check of the holder, seed and
// fence reads passes (#11197). It is a no-op when nothing is missing.
func settleSupplyChainImpactSupports(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := settleSupportsForEvidence(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("sync supports from seeded facts: %v", err)
	}
}

func openReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Route the proof through the family switch explicitly; the disposable
	// database itself resolves inside the opener.
	_ = supplyChainImpactLiveDSN(t, "#6831 replace-set proof")
	// #11488: the B3a guard matrix runs seven sequential 10,000-row writer
	// passes (plus snapshots and xmin counts) under this one context. Measured
	// locally: ~17 s of passes without -race, 45.7 s for the test under -race;
	// the CI contention job (slower shared runner, same -race binary) expired
	// the old 60 s budget on the sixth pass. The supports statement itself is
	// healthy (indexed 10k-row SELECT in ~0.44 s, identical-replay upsert in
	// ~0.7 s, no lock waits), so the budget, not the plan, was wrong. Five
	// minutes is ~6x the local -race measurement, matching the 5-minute
	// precedent of the other long live proofs.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	t.Cleanup(func() { _ = db.Close() })
	replaceSetSeedScope(t, ctx, db)
	return ctx, db
}

// Issue #6831: the supply-chain impact writer must treat each pass's finding
// set as the complete truth for its (scope, generation). A finding an earlier
// pass emitted that the current pass no longer derives -- the repo-less twin a
// pass without repository anchoring evidence produced -- must be tombstoned,
// or it stays visible on the query surface forever and defeats a suppression
// scoped to the anchored repository.
const (
	replaceSetLiveScope      = "scope:6831:replace-set"
	replaceSetLiveGeneration = "generation:6831:replace-set"
	replaceSetLiveCVE        = "CVE-2026-68310"
	replaceSetLivePackage    = "pkg:deb/debian/openssl"
	replaceSetLiveRepository = "repository:r_6831_anchor"
)

// replaceSetNextToken returns the next test fencing token.
func replaceSetNextToken() int64 { return replaceSetTokens.Add(1) }

func explainAnalyzeLines(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v\nSQL:\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows err: %v", err)
	}
	return strings.Join(lines, "\n")
}

func seedScopeAndGen11943(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb) ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload) VALUES ($2, $1, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb) ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

const (
	fanOutLiveOperatorScope = "operator:vulnerability_suppressions"
	fanOutLiveOwner         = "fanout-worker"
)

// supportsSettledBeginner opens the holder-read transaction after settling the
// supports table.
type supportsSettledBeginner struct{ db *sql.DB }

// supportsSettledDB settles the supports table before the readiness predicate
// runs, so the handler-entry gate (which asks through the store's DB) sees a ready
// table after a proof seeded finding facts directly.
type supportsSettledDB struct {
	postgres.SQLDB
	db *sql.DB
}

// openAdvisorySuppressionIsolatedDB builds a fresh disposable database through
// the production bootstrap: full definitions minus the deferred
// content-search indexes, on the public schema.
//
// Database-level isolation (not an isolated schema): the lane's authority
// migrations are public-only, so an isolated schema either trips their
// fail-closed guard (ApplyDefinitions) or silently skips them and loses the
// claim columns the lane query requires (ApplyBootstrapWithOptions). A fresh
// database keeps the full install and stays private to the proof; it is
// dropped when the test ends.
//
// The derivation from the production bootstrap is unchanged (#7493): the
// previous hand-picked definition list silently fell behind once a reader
// outgrew it (container_image_identity_current_support_facts_for). A full
// bootstrap costs about two seconds;
// TestAdvisorySuppressionIsolatedSchemaDerivesFromBootstrapLive guards the
// derivation.
func openAdvisorySuppressionIsolatedDB(t *testing.T) *sql.DB {
	t.Helper()

	adminDSN, optIn := supplyChainImpactDisposableAdmin(t, "live #5465 advisory-only proof")
	// Close and drop ride the disposable helper's own cleanup.
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database})
		})
	_, db := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)

	return db
}

// supplyChainImpactLiveDSN returns the DSN the supply-chain impact live proofs
// run against, skipping on a developer machine and failing where the gate
// requires the proofs, per supplyChainImpactLiveDecision.
func supplyChainImpactLiveDSN(t *testing.T, proof string) string {
	t.Helper()

	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	switch supplyChainImpactLiveDecision(dsn, os.Getenv("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF")) {
	case supplyChainImpactLiveFail:
		t.Fatalf("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1 but ESHU_POSTGRES_TEST_DSN is unset: %s would skip", proof)
	case supplyChainImpactLiveSkip:
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live " + proof)
	}
	return dsn
}

var replaceSetLiveNow = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

// supplyChainImpactLiveOutcome is what a supply-chain impact live proof does
// about the DSN it was given.
type supplyChainImpactLiveOutcome int

// supplyChainImpactLiveDecision is the pure decision behind
// supplyChainImpactLiveDSN: a set DSN runs the proof, and an unset one skips it
// unless required is "1" (the reducer contention gate sets
// ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF), when it fails.
func supplyChainImpactLiveDecision(dsn, required string) supplyChainImpactLiveOutcome {
	switch {
	case dsn != "":
		return supplyChainImpactLiveRun
	case required == "1":
		return supplyChainImpactLiveFail
	default:
		return supplyChainImpactLiveSkip
	}
}

// supplyChainImpactDisposableAdmin returns the administrative DSN and opt-in
// a supply-chain impact live proof creates its disposable database through.
//
// Proofs that read the lane query surface must install the lane's
// database-global authority migrations (241a/241b carry a public-schema-only
// SQL guard), so they bootstrap a fresh database (public schema, where the
// guard passes) instead of an isolated schema, where the guard fails closed
// and the isolated-schema skip drops the claim columns the lane query
// requires. This mirrors the ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN/_DISPOSABLE
// precedent: an explicit administrative DSN plus an explicit opt-in, both set
// by the gate. It lives in this file (not the proof files) because the proof
// discovery scan forbids direct env reads in proof files.
//
// The family switch still gates every proof first: an unset TEST_DSN fails
// (not skips) where proofs are required, so the disposable pair can neither
// bypass nor weaken that enrollment.
func supplyChainImpactDisposableAdmin(t *testing.T, proof string) (adminDSN, optIn string) {
	t.Helper()

	_ = supplyChainImpactLiveDSN(t, proof)
	adminDSN = os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN")
	if adminDSN == "" {
		t.Skip("set ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN to run the live " + proof + " on a disposable database")
	}
	return adminDSN, os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE")
}

// replaceSetTokens hands out strictly increasing fencing tokens (#7142), like
// the production sequence, so passes built one after another are fresher than
// the ones before them and the historical "last pass wins" expectations hold.
var replaceSetTokens atomic.Int64

func replaceSetSeedScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetLiveScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	for _, generation := range []struct{ id, status string }{
		{replaceSetLiveGeneration + ":prior", "superseded"},
		{replaceSetLiveGeneration, "active"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, replaceSetLiveScope, replaceSetLiveNow, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetLiveGeneration, replaceSetLiveScope,
	); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
}

const (
	// supplyChainImpactLiveRun means a DSN is set and the proof runs.
	supplyChainImpactLiveRun supplyChainImpactLiveOutcome = iota
	// supplyChainImpactLiveSkip means no DSN is set on a developer machine.
	supplyChainImpactLiveSkip
	// supplyChainImpactLiveFail means no DSN is set where the proofs are
	// required, so a skip would look green while proving nothing.
	supplyChainImpactLiveFail
)

// settleSupportsForEvidence brings the supports table to what the writer
// would hold for the seeded finding facts, through the root beginner and
// transaction adapters. It is the evidence leaf's test-local copy of the
// fanout proof sync, which the evidence test binary cannot reach.
func settleSupportsForEvidence(ctx context.Context, database postgres.SQLDB) error {
	rows, err := database.QueryContext(ctx, `
SELECT scope_id, generation_id FROM fact_records
WHERE fact_kind = '`+facts.ReducerSupplyChainImpactFindingFactKind+`'
UNION
SELECT scope_id, generation_id FROM supply_chain_impact_finding_supports
ORDER BY 1, 2`)
	if err != nil {
		return fmt.Errorf("list scope generations to sync supports for: %w", err)
	}
	type pair struct{ scope, generation string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.scope, &p.generation); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan scope generation: %w", err)
		}
		pairs = append(pairs, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if err := settleSupportsPair(ctx, database, p.scope, p.generation); err != nil {
			return err
		}
	}
	return nil
}

func settleSupportsPair(ctx context.Context, database postgres.SQLDB, scope, generation string) error {
	txPlain, err := database.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin proof support sync: %w", err)
	}
	view := fanout.ViewSupplyChainImpactTx(txPlain, nil, ctx, nil, 0, 0)
	defer func() { _ = view.Rollback() }()
	if _, err := view.ExecContext(ctx, supplychaincore.SupplyChainImpactConflictDomainLockQuery,
		supplychaincore.SupplyChainImpactConflictDomainKey(scope, generation)); err != nil {
		return fmt.Errorf("lock supply chain impact conflict domain: %w", err)
	}
	if _, err := view.DeleteRetractedImpactSupports(ctx, scope, generation); err != nil {
		return err
	}
	after := ""
	for {
		ids, err := queryProofFactIDs(ctx, view, `
SELECT fact_id FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND fact_kind = '`+facts.ReducerSupplyChainImpactFindingFactKind+`'
  AND is_tombstone = FALSE
  AND fact_id > $3
ORDER BY fact_id
LIMIT $4`, scope, generation, after, 500)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if _, err := view.UpsertImpactSupports(ctx, ids); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
	if err := view.Commit(); err != nil {
		return fmt.Errorf("commit proof support sync: %w", err)
	}
	return nil
}

// queryProofFactIDs lists one chunk of finding fact ids through a
// contract transaction.
func queryProofFactIDs(
	ctx context.Context,
	tx interface {
		QueryContext(ctx context.Context, query string, args ...any) (contractsupply.SupplyChainImpactRows, error)
	},
	query string,
	args ...any,
) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan finding fact to back up: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	return ids, nil
}

// Begin settles the supports, then opens the transaction.
func (b supportsSettledBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	if err := settleSupportsForEvidence(ctx, postgres.SQLDB{DB: b.db}); err != nil {
		return nil, err
	}
	return postgres.SQLDB{DB: b.db}.Begin(ctx)
}
