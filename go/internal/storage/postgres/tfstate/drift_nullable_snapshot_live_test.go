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

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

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
	for _, defName := range []string{"ingestion_scopes", "scope_generations", "fact_records", "fact_records_domain_family_additive"} {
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
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping live nullable-snapshot regression test")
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

	t.Run("nullable_resource_address_active_and_prior", func(t *testing.T) {
		activeGen := "gen-act-null-addr"
		priorGen := "gen-prior-null-addr"
		snaps := []liveSnapshotFactSeed{
			{
				factID: "snap-act-null-addr", generationID: activeGen,
				status: "active", payloadJSON: `{"lineage":"lin-same","serial":5}`,
				resources: []struct{ factID, address, payload string }{
					{
						factID:  "res-active-omitted-address",
						payload: `{"id":"aws_apigatewayv2_api.api","name":"aws_apigatewayv2_api","detail":"managed"}`,
					},
					{
						factID:  "res-active-json-null-address",
						payload: `{"address":null,"mode":"managed","type":"aws_s3_bucket","name":"null_addr","attributes":{}}`,
					},
					{
						factID:  "res-active-valid-logs",
						address: activeRes[0].address,
						payload: activeRes[0].payload,
					},
				},
			},
			{
				factID: "snap-prior-null-addr", generationID: priorGen,
				status: "superseded", payloadJSON: `{"lineage":"lin-same","serial":4}`,
				resources: []struct{ factID, address, payload string }{
					{
						factID:  "res-prior-omitted-address",
						payload: `{"id":"aws_iam_role.legacy","name":"aws_iam_role","detail":"managed"}`,
					},
					{
						factID:  "res-prior-valid-worker",
						address: priorRes[0].address,
						payload: priorRes[0].payload,
					},
				},
			},
		}

		stateScope, anchor := seedNullableSnapshotLiveCase(t, ctx, db, "null-addr", activeGen, snaps)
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
		if got, want := tfconfigstate.Classify(byAddr["aws_s3_bucket.logs"].Config, byAddr["aws_s3_bucket.logs"].State, byAddr["aws_s3_bucket.logs"].Prior), tfconfigstate.DriftKindAttributeDrift; got != want {
			t.Fatalf("Classify(logs) = %q, want %q", got, want)
		}
		workerRow := byAddr["aws_lambda_function.worker"]
		if workerRow.Prior == nil {
			t.Fatalf("workerRow.Prior = nil, want preserved valid prior sibling")
		}
		if got, want := tfconfigstate.Classify(workerRow.Config, workerRow.State, workerRow.Prior), tfconfigstate.DriftKindRemovedFromState; got != want {
			t.Fatalf("Classify(worker) = %q, want %q", got, want)
		}
		decodeWarns := logHandler.warnRecordsForClass("state_resource_payload_decode")
		if got, want := len(decodeWarns), 3; got != want {
			t.Fatalf("state_resource_payload_decode warn count = %d, want %d (%#v)", got, want, decodeWarns)
		}
	})
}
