// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11944 Stage 2B PR2a dual-write proof on disposable PostgreSQL 18: all five production fact_records writers persist the exact domain_family, same-family DO UPDATE preserves it, cross-family update fails closed with 23514, unmapped kinds fail in Go with zero rows written; wall time logged not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/eshusearch"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestFactDomainFamilyWritersPersistExactFamilyLive proves all five production
// fact_records writers dual-write domain_family on live PG18 with migration
// 506 applied (#11944 Stage 2B PR2a): each writer persists the exact family
// for its kinds, a same-family DO UPDATE preserves it, a cross-family update
// fails closed with 23514 (partition-key immutability), and an unmapped kind
// fails in Go with zero rows written.
func TestFactDomainFamilyWritersPersistExactFamilyLive(t *testing.T) {
	ctx, db := openFactDomainFamilyLiveDB(t)
	seedDomainFamilyWriterParents(t, ctx, db)
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)

	// Writer 1: ingester upsert path, one kind per family.
	writerOneKinds := map[string]string{
		"w1-repository": "repository",
		"w1-cirun":      "ci.run",
		"w1-doc":        "documentation_document",
		"w1-workload":   "reducer_workload_identity",
	}
	var envelopes []facts.Envelope
	for id, kind := range writerOneKinds {
		envelopes = append(envelopes, facts.Envelope{
			FactID: id, ScopeID: "dfscope", GenerationID: "dfgen1",
			FactKind: kind, StableFactKey: "df:" + id,
			ObservedAt: now,
			Payload:    map[string]any{"proof": "stage2b-pr2a"},
		})
	}
	store := postgres.NewFactStore(postgres.SQLDB{DB: db})
	if err := store.UpsertFacts(ctx, envelopes); err != nil {
		t.Fatalf("writer 1 UpsertFacts: %v", err)
	}
	for id, kind := range writerOneKinds {
		want, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		assertStoredDomainFamily(t, ctx, db, id, want, "writer 1")
	}

	// Writer 2: unversioned reducer batch path.
	batchRows := []factwrite.Row{{
		FactID: "w2-image", ScopeID: "dfscope", GenerationID: "dfgen1",
		FactKind: "reducer_container_image_identity", StableFactKey: "df:w2",
		ObservedAt: now, IngestedAt: now, Payload: `{"proof":1}`, FencingToken: 7,
	}}
	if err := factwrite.BatchInsertFacts(ctx, postgres.SQLDB{DB: db}, batchRows); err != nil {
		t.Fatalf("writer 2 BatchInsertFacts: %v", err)
	}
	assertStoredDomainFamily(t, ctx, db, "w2-image", "reducer_derived", "writer 2")

	// Writer 3: versioned reducer batch path. Note "reducer_supply_chain_impact_finding"
	// fact_records writes are stopped (#10880: findings live in the supports
	// sidecar), so the proof uses the versioned drift-finding kind instead.
	versionedRows := []factwrite.VersionedRow{{
		FactID: "w3-drift", ScopeID: "dfscope", GenerationID: "dfgen1",
		FactKind: "reducer_aws_cloud_runtime_drift_finding", StableFactKey: "df:w3",
		SchemaVersion: "1.0.0",
		ObservedAt:    now, IngestedAt: now, Payload: `{"proof":1}`, FencingToken: 9,
	}}
	if err := factwrite.BatchInsertVersionedFacts(ctx, postgres.SQLDB{DB: db}, versionedRows); err != nil {
		t.Fatalf("writer 3 BatchInsertVersionedFacts: %v", err)
	}
	assertStoredDomainFamily(t, ctx, db, "w3-drift", "reducer_derived", "writer 3")

	// Writer 4: single-row reducer path through a real family writer.
	workloadWriter := reducer.PostgresWorkloadIdentityWriter{DB: postgres.SQLDB{DB: db}}
	if _, err := workloadWriter.WriteWorkloadIdentity(ctx, reducer.WorkloadIdentityWrite{
		IntentID: "w4-workload", ScopeID: "dfscope", GenerationID: "dfgen1",
		SourceSystem: "df-proof", EntityKeys: []string{"df:entity"},
	}); err != nil {
		t.Fatalf("writer 4 WriteWorkloadIdentity: %v", err)
	}
	assertStoredDomainFamily(t, ctx, db, "w4-workload", "reducer_derived", "writer 4")

	// Writer 5: eshu search document batch path through the real writer.
	searchWriter := eshusearch.PostgresEshuSearchDocumentWriter{DB: postgres.SQLDB{DB: db}}
	if _, err := searchWriter.WriteEshuSearchDocuments(ctx, eshusearch.EshuSearchDocumentWrite{
		IntentID: "df-search", ScopeID: "dfscope", GenerationID: "dfgen1", SourceSystem: "df-proof",
		Documents: []searchdocs.Document{{
			ID: "df-doc-1", RepoID: "dfscope", SourceKind: searchdocs.SourceKindCodeEntity,
			Title: "dual-write proof", Path: "proof/doc.go", UpdatedAt: now,
		}},
	}); err != nil {
		t.Fatalf("writer 5 WriteEshuSearchDocuments: %v", err)
	}
	var searchFactID string
	if err := db.QueryRowContext(ctx, `SELECT fact_id FROM fact_records WHERE fact_kind = $1 AND scope_id = 'dfscope'`,
		eshusearch.EshuSearchDocumentFactKind).Scan(&searchFactID); err != nil {
		t.Fatalf("writer 5: locate persisted search document fact: %v", err)
	}
	assertStoredDomainFamily(t, ctx, db, searchFactID, "reducer_derived", "writer 5")

	// Same-family conflict UPDATE preserves domain_family and actually updates
	// fact_kind (repository -> content, both code; domain_family stays out of
	// DO UPDATE SET so the row keeps flowing).
	sameFamily := facts.Envelope{
		FactID: "w1-repository", ScopeID: "dfscope", GenerationID: "dfgen1",
		FactKind: "content", StableFactKey: "df:w1-repository",
		ObservedAt: now,
		Payload:    map[string]any{"proof": "stage2b-pr2a-same-family"},
	}
	if err := store.UpsertFacts(ctx, []facts.Envelope{sameFamily}); err != nil {
		t.Fatalf("same-family conflict update: %v", err)
	}
	assertStoredFact(t, ctx, db, "w1-repository", "content", "code", "same-family conflict")

	// Cross-family conflict UPDATE fails closed with 23514 on the 506 CHECK
	// constraint and leaves fact_kind/domain_family untouched (partition-key
	// immutability).
	crossFamily := sameFamily
	crossFamily.FactKind = "ci.run"
	crossFamily.Payload = map[string]any{"proof": "stage2b-pr2a-cross-family"}
	if err := store.UpsertFacts(ctx, []facts.Envelope{crossFamily}); !isCheckViolation(err) {
		t.Fatalf("cross-family conflict update error = %v, want SQLSTATE 23514 on fact_records_domain_family_matches_kind_chk", err)
	}
	assertStoredFact(t, ctx, db, "w1-repository", "content", "code", "cross-family conflict")

	// Unmapped kind in a mixed [valid, unmapped] batch fails in Go before any
	// statement runs: neither row is written (zero partial writes).
	mixedUnmapped := []factwrite.Row{
		{
			FactID: "w-unmapped-peer", ScopeID: "dfscope", GenerationID: "dfgen1",
			FactKind: "file", ObservedAt: now, IngestedAt: now,
		},
		{
			FactID: "w-unmapped", ScopeID: "dfscope", GenerationID: "dfgen1",
			FactKind: "unmapped.synthetic_kind", ObservedAt: now, IngestedAt: now,
		},
	}
	if err := factwrite.BatchInsertFacts(ctx, postgres.SQLDB{DB: db}, mixedUnmapped); !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("unmapped kind BatchInsertFacts error = %v, want errors.Is(ErrUnknownFactDomainFamily)", err)
	}
	assertFactAbsent(t, ctx, db, "w-unmapped-peer", "unmapped batch peer")
	assertFactAbsent(t, ctx, db, "w-unmapped", "unmapped kind")

	// Rolling safety: a legacy 17-column INSERT omitting domain_family still
	// succeeds on migration 506 and persists domain_family IS NULL.
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (
		fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		schema_version, collector_kind, fencing_token, source_confidence,
		source_system, source_fact_key, source_uri, source_record_id,
		observed_at, ingested_at, is_tombstone, payload
	) VALUES (
		'w-legacy-17col', 'dfscope', 'dfgen1', 'file', 'df:w-legacy-17col',
		'1.0.0', 'legacy', 0, 'high',
		'legacy-binary', 'df:w-legacy-17col', NULL, NULL,
		$1, $1, FALSE, '{}'::jsonb
	)`, now); err != nil {
		t.Fatalf("legacy 17-col omitted domain_family insert: %v", err)
	}
	assertStoredDomainFamilyNull(t, ctx, db, "w-legacy-17col", "legacy 17-col insert")
}

// seedDomainFamilyWriterParents inserts the scope/generation FK parents every
// dual-write proof row references.
func seedDomainFamilyWriterParents(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		VALUES ('dfscope', 'df', 'df-proof', 'df-key', 'reducer', 'df-part', $1, $1, 'active')
		ON CONFLICT (scope_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status)
		VALUES ('dfgen1', 'dfscope', 'df', false, $1, $1, 'active') ON CONFLICT (generation_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

// assertStoredDomainFamily reads back the persisted non-NULL domain_family for
// one fact_id.
func assertStoredDomainFamily(t *testing.T, ctx context.Context, db *sql.DB, factID, want, writer string) {
	t.Helper()
	var got sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT domain_family FROM fact_records WHERE fact_id = $1`, factID).Scan(&got); err != nil {
		t.Fatalf("%s: read domain_family for %q: %v", writer, factID, err)
	}
	if !got.Valid || got.String != want {
		t.Fatalf("%s: domain_family for %q = (%v, %q), want (true, %q)", writer, factID, got.Valid, got.String, want)
	}
}

// assertStoredFact reads back both fact_kind and non-NULL domain_family so
// conflict UPDATE assertions fail if the row was not actually updated.
func assertStoredFact(t *testing.T, ctx context.Context, db *sql.DB, factID, wantKind, wantFamily, writer string) {
	t.Helper()
	var gotKind string
	var gotFamily sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT fact_kind, domain_family FROM fact_records WHERE fact_id = $1`, factID).Scan(&gotKind, &gotFamily); err != nil {
		t.Fatalf("%s: read fact %q: %v", writer, factID, err)
	}
	if gotKind != wantKind || !gotFamily.Valid || gotFamily.String != wantFamily {
		t.Fatalf("%s: fact %q = (kind=%q, family=%v/%q), want (%q, true/%q)",
			writer, factID, gotKind, gotFamily.Valid, gotFamily.String, wantKind, wantFamily)
	}
}

// assertFactAbsent verifies that a fail-closed writer persisted zero rows for
// factID.
func assertFactAbsent(t *testing.T, ctx context.Context, db *sql.DB, factID, writer string) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records WHERE fact_id = $1`, factID).Scan(&count); err != nil {
		t.Fatalf("%s: count fact %q: %v", writer, factID, err)
	}
	if count != 0 {
		t.Fatalf("%s: fact %q count = %d, want 0", writer, factID, count)
	}
}

// assertStoredDomainFamilyNull verifies that a legacy row exists with
// domain_family IS NULL.
func assertStoredDomainFamilyNull(t *testing.T, ctx context.Context, db *sql.DB, factID, writer string) {
	t.Helper()
	var got sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT domain_family FROM fact_records WHERE fact_id = $1`, factID).Scan(&got); err != nil {
		t.Fatalf("%s: read legacy fact %q: %v", writer, factID, err)
	}
	if got.Valid {
		t.Fatalf("%s: legacy fact %q domain_family = %q, want NULL", writer, factID, got.String)
	}
}

// isCheckViolation reports whether err is a Postgres 23514 check violation on
// the migration 506 domain_family constraint.
func isCheckViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23514" && pgErr.ConstraintName == "fact_records_domain_family_matches_kind_chk"
	}
	return strings.Contains(err.Error(), "23514") && strings.Contains(err.Error(), "fact_records_domain_family_matches_kind_chk")
}
