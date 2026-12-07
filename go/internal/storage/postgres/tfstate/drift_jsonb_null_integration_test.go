// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Regression coverage for the production query bug surfaced by the chunk
// #166 compose proof matrix. Both the canonical-backend reader and the
// drift-evidence loader filter fact_records on
// `jsonb_typeof(...) = 'array' AND jsonb_array_length(...) > 0`. Postgres
// does NOT guarantee left-to-right short-circuit of AND predicates, so the
// length call can run on rows whose value is jsonb null (a scalar) and
// raise SQLSTATE 22023 "cannot get array length of a scalar". The fixed
// queries wrap the array_length call in a CASE that is only evaluated when
// the type guard matches; CASE branch evaluation IS guaranteed by the
// Postgres reference. These tests reproduce the failure mode by writing
// jsonb null at the load-bearing path next to a valid backend array and
// confirming the query returns the valid row without erroring.

const driftJSONBNullDSNEnv = "ESHU_POSTGRES_DSN"

func openDriftJSONBNullDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv(driftJSONBNullDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set; skipping jsonb null regression test", driftJSONBNullDSNEnv)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(context.Background()); err != nil {
		_ = db.Close()
		t.Fatalf("PingContext() error = %v, want nil", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// driftJSONBNullScopePrefix is the unique fact_id and scope_id prefix the
// test writes; every row the test inserts is scoped under this prefix so
// teardown can DELETE by prefix instead of TRUNCATEing the whole table.
// Running these tests against an unintended DSN (someone's dev compose,
// a shared staging DB) is therefore safe: at worst it leaks a handful of
// rows under the unique prefix, which the next run will reclaim.
const driftJSONBNullScopePrefix = "jsonb-null-repro"

// driftJSONBNullSeed installs one scope and one generation under the
// driftJSONBNullScopePrefix, then returns the canonical IDs the test
// uses for its fact inserts. The test then exercises the SUT and asserts
// the bug-fixed query both succeeds and returns only the well-formed row.
//
// Assumes the DSN points to a database that has already had
// eshu-bootstrap-data-plane (db-migrate in compose) applied. The
// workflow_control_integration_test in the same package follows the same
// convention; running these tests against an un-migrated DB would fail
// at the first INSERT, which is the desired loud failure for a
// misconfigured environment.
func driftJSONBNullSeed(t *testing.T, db *sql.DB) (string, string, time.Time) {
	t.Helper()
	ctx := context.Background()

	scopeID := "repo_snapshot:" + driftJSONBNullScopePrefix
	generationID := "gen:" + driftJSONBNullScopePrefix
	observedAt := time.Date(2026, time.May, 11, 14, 30, 0, 0, time.UTC)

	// Tear down any state a previous failed run may have left behind.
	// Scoped to the test's own prefix; never TRUNCATEs shared tables.
	// ON DELETE CASCADE on scope_generations -> ingestion_scopes and
	// fact_records -> scope_generations means deleting the scope cascades
	// to every row this test owns.
	if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID); err != nil {
		t.Fatalf("delete prior scope error = %v, want nil", err)
	}

	t.Cleanup(func() {
		// Best-effort cleanup so the next run starts clean even when this
		// test panics. Same DELETE WHERE scope_id so we never touch rows
		// the test does not own.
		_, _ = db.ExecContext(context.Background(),
			`DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	})

	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repo_snapshot', 'git', $4, 'git', $4,
        $2, $2, 'active', $3)
ON CONFLICT (scope_id) DO NOTHING
`, scopeID, observedAt, generationID, driftJSONBNullScopePrefix); err != nil {
		t.Fatalf("insert ingestion_scopes error = %v, want nil", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'commit', $3, $3, 'active', $3)
ON CONFLICT (generation_id) DO NOTHING
`, generationID, scopeID, observedAt); err != nil {
		t.Fatalf("insert scope_generations error = %v, want nil", err)
	}

	return scopeID, generationID, observedAt
}

func driftJSONBNullInsertFact(t *testing.T, db *sql.DB, factID, scopeID, generationID string, observedAt time.Time, payloadJSON string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)
ON CONFLICT (fact_id) DO NOTHING
`, factID, scopeID, generationID, observedAt, payloadJSON); err != nil {
		t.Fatalf("insert fact_records (%s) error = %v, want nil", factID, err)
	}
}

// TestPostgresTerraformBackendQuerySurvivesNullTerraformBackendsPath proves
// the canonical backend reader does NOT raise SQLSTATE 22023 when the
// fact_records corpus contains rows whose
// parsed_file_data.terraform_backends value is jsonb null next to rows
// whose value is a valid array. The pre-fix query failed under exactly
// this input shape because Postgres reordered the array_length call ahead
// of the jsonb_typeof guard.
func TestPostgresTerraformBackendQuerySurvivesNullTerraformBackendsPath(t *testing.T) {
	db := openDriftJSONBNullDB(t)
	scopeID, generationID, observedAt := driftJSONBNullSeed(t, db)

	driftJSONBNullInsertFact(t, db, "fact:jsonb-null-tb", scopeID, generationID, observedAt, `{
        "repo_id":"jsonb-null-repro",
        "relative_path":"empty.tf",
        "parsed_file_data":{"terraform_backends": null}
    }`)
	driftJSONBNullInsertFact(t, db, "fact:valid-tb", scopeID, generationID, observedAt, `{
        "repo_id":"jsonb-null-repro",
        "relative_path":"main.tf",
        "parsed_file_data":{"terraform_backends":[{
            "backend_kind":"s3",
            "bucket":"jsonb-null-bucket",
            "bucket_is_literal":true,
            "key":"prod/terraform.tfstate",
            "key_is_literal":true,
            "region":"us-east-1",
            "region_is_literal":true
        }]}
    }`)

	// ScopeLocatorHash, NOT LocatorHash: the canonical adapter joins on the
	// version-agnostic hash (see backend_canonical.go and issue
	// #203). This test used the per-version LocatorHash by mistake, which
	// digests a trailing VersionID byte LocatorHash always appends and
	// ScopeLocatorHash never does, so the two never agree for an empty
	// VersionID -- the mismatch silently zeroed out len(rows) every time this
	// DSN-gated test actually ran against a real Postgres, masked locally
	// because it skips without ESHU_POSTGRES_DSN set. Caught auditing the
	// live-Postgres proof for issue #5594.
	hash := terraformstate.ScopeLocatorHash(terraformstate.BackendS3, "s3://jsonb-null-bucket/prod/terraform.tfstate")

	query := PostgresTerraformBackendQuery{DB: tfstateSQLDB{db: db}}
	rows, err := query.ListTerraformBackendsByLocator(context.Background(), "s3", hash)
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil (jsonb null row must not break the query)", err)
	}
	if got, want := len(rows), 1; got != want {
		t.Fatalf("len(rows) = %d, want %d; got=%#v", got, want, rows)
	}
	got := rows[0]
	want := tfstatebackend.TerraformBackendRow{
		RepoID:           "jsonb-null-repro",
		ScopeID:          scopeID,
		CommitID:         generationID,
		CommitObservedAt: observedAt.UTC(),
		BackendKind:      "s3",
		LocatorHash:      hash,
	}
	if got != want {
		t.Fatalf("rows[0] = %#v, want %#v", got, want)
	}
}

// TestPostgresDriftEvidenceLoaderSurvivesNullTerraformResourcesPath proves
// the drift evidence loader's config-side query does NOT raise SQLSTATE
// 22023 when fact_records includes rows with
// parsed_file_data.terraform_resources = jsonb null next to a row with a
// real array. Same predicate-reordering hazard as the canonical-backend
// reader; same CASE-wrapper fix.
func TestPostgresDriftEvidenceLoaderSurvivesNullTerraformResourcesPath(t *testing.T) {
	db := openDriftJSONBNullDB(t)
	scopeID, generationID, observedAt := driftJSONBNullSeed(t, db)

	driftJSONBNullInsertFact(t, db, "fact:jsonb-null-tr", scopeID, generationID, observedAt, `{
        "repo_id":"jsonb-null-repro",
        "relative_path":"empty.tf",
        "parsed_file_data":{"terraform_resources": null}
    }`)
	driftJSONBNullInsertFact(t, db, "fact:valid-tr", scopeID, generationID, observedAt, `{
        "repo_id":"jsonb-null-repro",
        "relative_path":"resources.tf",
        "parsed_file_data":{"terraform_resources":[{
            "resource_type":"aws_s3_bucket",
            "resource_name":"app"
        }]}
    }`)

	loader := PostgresDriftEvidenceLoader{DB: tfstateSQLDB{db: db}}
	anchor := tfstatebackend.CommitAnchor{
		ScopeID:  scopeID,
		CommitID: generationID,
	}

	rows, err := loader.LoadDriftEvidence(context.Background(), "state_snapshot:s3:unused", anchor)
	if err != nil {
		t.Fatalf("LoadDriftEvidence() error = %v, want nil (jsonb null row must not break the loader)", err)
	}
	// The state-side input is absent (no terraform_state_snapshot fact), so
	// loadActiveStateSnapshot returns ok=false and LoadDriftEvidence returns
	// ([], nil) BEFORE the address-union runs. What matters here is that the
	// config-side query did not error first.
	if rows != nil {
		t.Fatalf("rows = %#v, want nil (state side absent so loader returns empty)", rows)
	}
}

func openNullableSnapshotLiveSchema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("drift_nullable_snapshot_live_%d", time.Now().UnixNano())
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema %s error = %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path error = %v", err)
	}
	for _, defName := range []string{"ingestion_scopes", "scope_generations", "fact_records"} {
		if _, err := db.ExecContext(ctx, tfstateMigrationSQL(t, defName)); err != nil {
			t.Fatalf("apply migration %q error = %v", defName, err)
		}
	}
	return db
}

type liveSnapshotFactSeed struct {
	factID       string
	generationID string
	status       string
	payloadJSON  string
	resources    []struct{ factID, address, payload string }
}

func seedNullableSnapshotLiveCase(
	t *testing.T, ctx context.Context, db *sql.DB,
	caseKey, activeGenID string, snapshots []liveSnapshotFactSeed,
) (string, tfstatebackend.CommitAnchor) {
	t.Helper()
	now := time.Date(2026, time.December, 7, 16, 0, 0, 0, time.UTC)
	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s error = %v", what, err)
		}
	}

	cfgScope := "repository:nullable-snap-" + caseKey
	cfgGen := "gen-cfg-" + caseKey
	stateScope := "state_snapshot:s3:nullable-snap-" + caseKey

	exec("insert config scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4)`,
		cfgScope, caseKey, now, cfgGen)
	exec("insert config gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`, cfgGen, cfgScope, now)
	exec("insert config resources", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)`,
		"fact-cfg-"+caseKey, cfgScope, cfgGen, now,
		`{"repo_id":"nullable-snap","relative_path":"main.tf","parsed_file_data":{"terraform_resources":[`+
			`{"resource_type":"aws_s3_bucket","resource_name":"logs","path":"main.tf","attributes":{"acl":"private"}},`+
			`{"resource_type":"aws_lambda_function","resource_name":"worker","path":"main.tf","attributes":{}}`+
			`]}}`)

	exec("insert state scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform-state', $2, 'terraform-state', $2, $3, $3, 'active', $4)`,
		stateScope, caseKey, now, activeGenID)

	for i, snap := range snapshots {
		ts := now.Add(time.Duration(i) * time.Minute)
		exec("insert state gen "+snap.generationID, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'sync', $3, $3, $4)`, snap.generationID, stateScope, ts, snap.status)
		exec("insert snapshot fact "+snap.factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'terraform_state_snapshot', $1, 'terraform-state', $1, $4, $4, $5::jsonb)`,
			snap.factID, stateScope, snap.generationID, ts, snap.payloadJSON)
		for _, res := range snap.resources {
			exec("insert state resource "+res.factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'terraform_state_resource', $1, 'terraform-state', $1, $4, $4, $5::jsonb)`,
				res.factID, stateScope, snap.generationID, ts, res.payload)
		}
	}

	return stateScope, tfstatebackend.CommitAnchor{
		RepoID: "nullable-snap", ScopeID: cfgScope, CommitID: cfgGen,
		BackendKind: "s3", LocatorHash: "nullable-snap-" + caseKey,
	}
}

// TestPostgresDriftEvidenceLoaderSurvivesNullableStateSnapshot proves against a
// real PostgreSQL instance and pgx/v5/stdlib that LoadDriftEvidence handles
// omitted, JSON-null, and empty lineage plus omitted, JSON-null, and zero
// serial on active and prior terraform_state_snapshot rows, and that
// priorStateSnapshotMetadataQuery's `(fact.payload->>'serial')::bigint = $2`
// predicate safely coexists with NULL/omitted-serial rows in the same scope.
func TestPostgresDriftEvidenceLoaderSurvivesNullableStateSnapshot(t *testing.T) {
	dsn := os.Getenv(driftJSONBNullDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set; skipping live nullable-snapshot regression test", driftJSONBNullDSNEnv)
	}
	ctx := context.Background()
	db := openNullableSnapshotLiveSchema(t, ctx, dsn)

	activeRes := []struct{ factID, address, payload string }{
		{
			factID:  "res-active-logs",
			address: "aws_s3_bucket.logs",
			payload: `{"address":"aws_s3_bucket.logs","mode":"managed","type":"aws_s3_bucket","name":"logs","attributes":{"acl":"public-read"}}`,
		},
	}
	priorRes := []struct{ factID, address, payload string }{
		{
			factID:  "res-prior-worker",
			address: "aws_lambda_function.worker",
			payload: `{"address":"aws_lambda_function.worker","mode":"managed","type":"aws_lambda_function","name":"worker","attributes":{}}`,
		},
	}

	cases := []struct {
		name              string
		activePayload     string
		priorPayloads     []string // first entry (if any) owns priorRes; rest are NULL/omitted-serial decoys
		wantWorkerDrift   tfconfigstate.DriftKind
		wantWorkerPrior   bool
		wantWarn          bool
		wantWarnRole      string
		wantLineageState  string
		wantSerialPresent bool
	}{
		{"active_omitted_both", `{}`, nil, tfconfigstate.DriftKindAddedInConfig, false, true, "active", "null", false},
		{"active_json_null_both", `{"lineage":null,"serial":null}`, nil, tfconfigstate.DriftKindAddedInConfig, false, true, "active", "null", false},
		{"active_empty_lineage_pos_serial", `{"lineage":"","serial":5}`, nil, tfconfigstate.DriftKindAddedInConfig, false, true, "active", "empty", true},
		{"active_valid_lineage_omitted_serial", `{"lineage":"lin-1"}`, nil, tfconfigstate.DriftKindAddedInConfig, false, true, "active", "present", false},
		{"active_valid_lineage_zero_serial", `{"lineage":"lin-1","serial":0}`, nil, tfconfigstate.DriftKindAddedInConfig, false, false, "", "", false},
		{"prior_json_null_lineage_with_null_decoys", `{"lineage":"lin-act","serial":5}`, []string{`{"lineage":null,"serial":4}`, `{}`, `{"lineage":null,"serial":null}`}, tfconfigstate.DriftKindAddedInConfig, false, true, "prior", "null", true},
		{"prior_omitted_lineage_with_null_decoys", `{"lineage":"lin-act","serial":5}`, []string{`{"serial":4}`, `{}`, `{"lineage":null,"serial":null}`}, tfconfigstate.DriftKindAddedInConfig, false, true, "prior", "null", true},
		{"prior_empty_lineage_with_null_decoys", `{"lineage":"lin-act","serial":5}`, []string{`{"lineage":"","serial":4}`, `{}`, `{"lineage":null,"serial":null}`}, tfconfigstate.DriftKindAddedInConfig, false, true, "prior", "empty", true},
		{"prior_valid_match_with_null_decoys", `{"lineage":"lin-same","serial":5}`, []string{`{"lineage":"lin-same","serial":4}`, `{}`, `{"lineage":null,"serial":null}`}, tfconfigstate.DriftKindRemovedFromState, true, false, "", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			activeGen := "gen-act-" + tc.name
			snaps := []liveSnapshotFactSeed{
				{
					factID: "snap-act-" + tc.name, generationID: activeGen,
					status: "active", payloadJSON: tc.activePayload,
					resources: []struct{ factID, address, payload string }{{
						factID: activeRes[0].factID + "-" + tc.name, address: activeRes[0].address, payload: activeRes[0].payload,
					}},
				},
			}
			for i, payload := range tc.priorPayloads {
				s := liveSnapshotFactSeed{
					factID: fmt.Sprintf("snap-prior-%s-%d", tc.name, i), generationID: fmt.Sprintf("gen-prior-%s-%d", tc.name, i),
					status: "superseded", payloadJSON: payload,
				}
				if i == 0 {
					s.resources = []struct{ factID, address, payload string }{{
						factID: priorRes[0].factID + "-" + tc.name, address: priorRes[0].address, payload: priorRes[0].payload,
					}}
				}
				snaps = append(snaps, s)
			}

			stateScope, anchor := seedNullableSnapshotLiveCase(t, ctx, db, tc.name, activeGen, snaps)
			logHandler := &capturingLogHandler{}
			loader := PostgresDriftEvidenceLoader{DB: tfstateSQLDB{db: db}, Logger: slog.New(logHandler)}

			rows, err := loader.LoadDriftEvidence(ctx, stateScope, anchor)
			if err != nil {
				t.Fatalf("LoadDriftEvidence() error = %v, want nil", err)
			}
			byAddr := map[string]tfconfigstate.AddressedRow{}
			for _, r := range rows {
				byAddr[r.Address] = r
			}
			logsRow := byAddr["aws_s3_bucket.logs"]
			if got, want := tfconfigstate.Classify(logsRow.Config, logsRow.State, logsRow.Prior), tfconfigstate.DriftKindAttributeDrift; got != want {
				t.Fatalf("Classify(logs) = %q, want %q", got, want)
			}
			workerRow := byAddr["aws_lambda_function.worker"]
			if (workerRow.Prior != nil) != tc.wantWorkerPrior {
				t.Fatalf("workerRow.Prior present = %v, want %v", workerRow.Prior != nil, tc.wantWorkerPrior)
			}
			if got := tfconfigstate.Classify(workerRow.Config, workerRow.State, workerRow.Prior); got != tc.wantWorkerDrift {
				t.Fatalf("Classify(worker) = %q, want %q", got, tc.wantWorkerDrift)
			}

			warns := logHandler.warnRecordsForClass("state_snapshot_metadata_missing")
			if !tc.wantWarn {
				if len(warns) != 0 {
					t.Fatalf("warn count = %d, want 0 (%#v)", len(warns), warns)
				}
				return
			}
			if got, want := len(warns), 1; got != want {
				t.Fatalf("warn count = %d, want %d", got, want)
			}
			attrs := warns[0].Attrs
			if attrs["snapshot.role"] != tc.wantWarnRole || attrs["snapshot.lineage_state"] != tc.wantLineageState ||
				attrs["snapshot.serial_present"] != tc.wantSerialPresent || attrs[telemetry.LogKeyScopeID] != stateScope {
				t.Fatalf("unexpected warn attrs = %#v", attrs)
			}
		})
	}
}
