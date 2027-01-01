// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestCICDSupportPaginationKeepsLegacySnapshotAcrossV3CutoverPostgresLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the legacy-to-v3 snapshot proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}

	const (
		scopeID      = "repository:snapshot-legacy-cutover-live"
		generationID = "generation:snapshot-legacy-cutover-live"
		supportCount = pgshared.ListFactsByKindPageSize + 1
	)
	digest := "sha256:" + strings.Repeat("72", 32)
	cleanupContainerImageIdentitySupportFactsLive(t, ctx, database, scopeID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupContainerImageIdentitySupportFactsLive(t, cleanupCtx, database, scopeID)
	})
	seedContainerImageIdentityLegacyCutoverSnapshotLive(
		t, ctx, database, scopeID, generationID, digest, supportCount,
	)

	switchingDB := &activeSetSwitchingDB{SQLDB: SQLDB{DB: database}, scopeID: scopeID}
	loaded, err := NewFactStore(switchingDB).ListActiveCICDRunCorrelationFacts(
		ctx, []string{digest}, nil,
	)
	if err != nil {
		t.Fatalf("list CI/CD legacy support facts: %v", err)
	}
	if switchingDB.switchErr != nil || !switchingDB.switched {
		t.Fatalf("legacy-to-v3 switch = switched:%t error:%v, want true/nil", switchingDB.switched, switchingDB.switchErr)
	}
	if len(loaded) != supportCount {
		t.Fatalf("legacy support rows = %d, want %d", len(loaded), supportCount)
	}
	for _, row := range loaded {
		if format := stringPayloadValue(row.Payload, "identity_format"); format != "digest_v2" {
			t.Fatalf("support load mixed cutover snapshots: identity_format = %q, want digest_v2", format)
		}
	}
}

func TestSBOMSupportLoadKeepsEmptyGenerationSnapshotPostgresLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the empty generation snapshot proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}

	const (
		scopeID       = "repository:snapshot-empty-generation-live"
		generationAID = "generation:snapshot-empty-a-live"
		generationBID = "generation:snapshot-populated-b-live"
	)
	digest := "sha256:" + strings.Repeat("70", 32)
	cleanupContainerImageIdentitySupportFactsLive(t, ctx, database, scopeID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		cleanupContainerImageIdentitySupportFactsLive(t, cleanupCtx, database, scopeID)
	})
	seedContainerImageIdentitySnapshotSetsLive(t, ctx, database, scopeID, generationAID, digest, 1)
	if _, err := database.ExecContext(ctx, `
DELETE FROM container_image_identity_supports
WHERE set_id = decode(repeat('a1', 32), 'hex');
UPDATE container_image_identity_support_sets
SET support_count = 0
WHERE set_id = decode(repeat('a1', 32), 'hex');
`); err != nil {
		t.Fatalf("make active support set empty: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($2, $1, 'test', clock_timestamp(), clock_timestamp(), 'pending', '{}'::jsonb);
`, scopeID, generationBID); err != nil {
		t.Fatalf("seed populated generation B: %v", err)
	}

	switchAction := func(switchCtx context.Context) error {
		return activateContainerImageIdentitySnapshotGenerationLive(
			switchCtx, database, scopeID, generationBID, "b2", "c2",
		)
	}
	autocommitSwitch := &activeSetSwitchingDB{
		SQLDB:            SQLDB{DB: database},
		scopeID:          scopeID,
		switchAfterQuery: func(_ string, queryNumber int) bool { return queryNumber == 1 },
		switchAction:     switchAction,
	}
	autocommitLoaded, err := NewFactStore(autocommitReadSnapshotDB{
		activeSetSwitchingDB: autocommitSwitch,
	}).ListActiveSBOMAttestationAttachmentFacts(ctx, []string{digest})
	if err != nil {
		t.Fatalf("run autocommit control: %v", err)
	}
	if len(autocommitLoaded) != 1 {
		t.Fatalf("autocommit control rows = %d, want 1 from generation B", len(autocommitLoaded))
	}
	if err := activateContainerImageIdentitySnapshotGenerationLive(
		ctx, database, scopeID, generationAID, "a1", "c1",
	); err != nil {
		t.Fatalf("restore empty generation A: %v", err)
	}

	switchingDB := &activeSetSwitchingDB{
		SQLDB:            SQLDB{DB: database},
		scopeID:          scopeID,
		switchAfterQuery: func(_ string, queryNumber int) bool { return queryNumber == 1 },
		switchAction:     switchAction,
	}
	loaded, err := NewFactStore(switchingDB).ListActiveSBOMAttestationAttachmentFacts(
		ctx, []string{digest},
	)
	if err != nil {
		t.Fatalf("list SBOM empty-generation support facts: %v", err)
	}
	if switchingDB.switchErr != nil || !switchingDB.switched {
		t.Fatalf("generation A-to-B switch = switched:%t error:%v, want true/nil", switchingDB.switched, switchingDB.switchErr)
	}
	if len(loaded) != 0 {
		t.Fatalf("empty generation-A snapshot returned %d rows, want 0", len(loaded))
	}
}

func activateContainerImageIdentitySnapshotGenerationLive(
	ctx context.Context,
	database *sql.DB,
	scopeID string,
	generationID string,
	setByte string,
	hashByte string,
) error {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'superseded', superseded_at = clock_timestamp()
WHERE scope_id = $1 AND generation_id <> $2 AND status = 'active'
`, scopeID, generationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'active', activated_at = clock_timestamp(), superseded_at = NULL
WHERE scope_id = $1 AND generation_id = $2
`, scopeID, generationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
		scopeID, generationID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE container_image_identity_scope_state
SET active_set_id = decode(repeat($3, 32), 'hex'),
    last_set_id = decode(repeat($3, 32), 'hex'),
    last_set_hash = decode(repeat($4, 32), 'hex'),
    updated_at = clock_timestamp()
WHERE scope_id = $1 AND active_generation_id = $2;
`, scopeID, generationID, setByte, hashByte); err != nil {
		return err
	}
	return tx.Commit()
}

type autocommitReadSnapshotDB struct {
	*activeSetSwitchingDB
}

func (database autocommitReadSnapshotDB) BeginReadOnlyRepeatableRead(
	context.Context,
) (db.Transaction, error) {
	return autocommitReadSnapshotTransaction{database: database.activeSetSwitchingDB}, nil
}

type autocommitReadSnapshotTransaction struct {
	database *activeSetSwitchingDB
}

func (tx autocommitReadSnapshotTransaction) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	return tx.database.QueryContext(ctx, query, args...)
}

func (tx autocommitReadSnapshotTransaction) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return tx.database.ExecContext(ctx, query, args...)
}

func (autocommitReadSnapshotTransaction) Commit() error   { return nil }
func (autocommitReadSnapshotTransaction) Rollback() error { return nil }

func seedContainerImageIdentityLegacyCutoverSnapshotLive(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID string,
	generationID string,
	digest string,
	supportCount int,
) {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin legacy-cutover snapshot seed: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	statements := []struct {
		query string
		args  []any
	}{
		{query: `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'repository', 'git', $1, 'git', $1,
          clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb)
`, args: []any{scopeID}},
		{query: `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
) VALUES ($2, $1, 'test', clock_timestamp(), clock_timestamp(), 'active', '{}'::jsonb)
`, args: []any{scopeID, generationID}},
		{query: `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, args: []any{scopeID, generationID}},
		{query: `
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
VALUES (decode(repeat('b2', 32), 'hex'), $1, decode(repeat('c2', 32), 'hex'), $2)
`, args: []any{scopeID, supportCount}},
		{query: `
INSERT INTO container_image_identity_supports (
    set_id, digest, support_id, image_ref, repository_id, outcome,
    identity_strength, canonical_writes, source_repository_ids, source_layers
)
SELECT decode(repeat('b2', 32), 'hex'), $1::text,
       sha256(convert_to(format('typed-support-%06s', n), 'UTF8')),
       format('registry.example.com/team/typed-%06s@%s', n, $1::text),
       'registry.example.com/team/cutover', 'exact_digest', 'digest', 1,
       ARRAY['repository:cutover-proof']::text[],
       ARRAY['observed_resource', 'source_declaration']::text[]
FROM generate_series(1, $2::integer) AS n
`, args: []any{digest, supportCount}},
		{query: `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT format('legacy:snapshot:%06s', n), $1, $2,
       'reducer_container_image_identity', fact_domain_family('reducer_container_image_identity'), format('stable:legacy:%06s', n),
       'git', 'intent:legacy-snapshot', clock_timestamp(), clock_timestamp(),
       jsonb_build_object(
           'digest', $3::text,
           'image_ref', format('registry.example.com/team/legacy-%06s@%s', n, $3::text),
           'repository_id', 'registry.example.com/team/cutover',
           'outcome', 'exact_digest', 'identity_strength', 'digest',
           'canonical_writes', 1,
           'source_repository_ids', jsonb_build_array('repository:cutover-proof')
       )
FROM generate_series(1, $4::integer) AS n
`, args: []any{scopeID, generationID, digest, supportCount}},
	}
	for index, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed legacy-cutover snapshot statement %d: %v", index, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit legacy-cutover snapshot seed: %v", err)
	}
}

// TestListActiveSBOMAttestationAttachmentFactsPlanAndParityPostgresLive proves
// on live PG18 (full ApplyBootstrap schema) that the rewritten SBOM query keeps
// 0/0 EXCEPT ALL parity, respects protectedImpactStaticFactSQL, filters
// ingestion_scopes by collector_kind, and uses fact_records_scope_generation_idx
// (never fact_records_scope_generation_keyset_idx) in auto and generic plans (#12901).
func TestListActiveSBOMAttestationAttachmentFactsPlanAndParityPostgresLive(t *testing.T) {
	dsn := ""
	for _, key := range []string{"ESHU_POSTGRES_TEST_DSN", "ESHU_TEST_POSTGRES_DSN", "ESHU_POSTGRES_DSN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			dsn = v
			break
		}
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_TEST_POSTGRES_DSN to run the SBOM EXPLAIN/parity proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	cleanup := func(c context.Context) {
		_, _ = database.ExecContext(c, `DELETE FROM ingestion_scopes WHERE scope_id LIKE 'sbom-12901-%' OR scope_id = 'image://derived/sbom-12901'`)
	}
	cleanup(ctx)
	t.Cleanup(func() { c, fn := context.WithTimeout(context.Background(), 15*time.Second); defer fn(); cleanup(c) })

	const (
		digest = "sha256:1290112901129011290112901129011290112901129011290112901129011290"
		docID  = "doc:sbom-12901"
		stmtID = "stmt:sbom-12901"
	)
	seedTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin sbom seed: %v", err)
	}
	defer func() { _ = seedTx.Rollback() }()
	for _, stmt := range []string{
		`SET LOCAL synchronous_commit = on`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
		 SELECT id, kind, ck, id, ck, id, NOW(), NOW(), 'active', '{}'::jsonb FROM (
		   SELECT 'sbom-12901-noise-' || g AS id, 'repository' AS kind, CASE WHEN g <= 9000 THEN 'vulnerability_intelligence' ELSE 'git' END AS ck FROM generate_series(1, 10000) AS g
		   UNION ALL SELECT 'sbom-12901-oci-' || g, 'oci_registry', 'oci_registry' FROM generate_series(1, 10) AS g
		   UNION ALL VALUES ('sbom-12901-sbom', 'sbom_attestation', 'sbom_attestation'), ('sbom-12901-scan', 'scanner_worker', 'scanner_worker'), ('sbom-12901-synth', 'repository', 'synthetic'), ('image://derived/sbom-12901', 'repository', 'synthetic')
		 ) AS s`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		 SELECT 'gen:' || scope_id, scope_id, 'test', NOW(), NOW(), 'active', '{}'::jsonb FROM ingestion_scopes WHERE scope_id LIKE 'sbom-12901-%' OR scope_id = 'image://derived/sbom-12901'`,
		`UPDATE ingestion_scopes SET active_generation_id = 'gen:' || scope_id WHERE scope_id LIKE 'sbom-12901-%' OR scope_id = 'image://derived/sbom-12901'`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload) VALUES ('gen:sbom-12901-superseded', 'sbom-12901-sbom', 'test', NOW(), NOW(), 'superseded', '{}'::jsonb)`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'sbom-12901-noise-fact-' || g, 'sbom-12901-noise-' || (1 + (g % 10000)), 'gen:sbom-12901-noise-' || (1 + (g % 10000)),
		        CASE WHEN (1 + (g % 10000)) <= 9000 THEN 'vulnerability.cve' ELSE 'file' END, fact_domain_family(CASE WHEN (1 + (g % 10000)) <= 9000 THEN 'vulnerability.cve' ELSE 'file' END),
		        'noise-' || g, CASE WHEN (1 + (g % 10000)) <= 9000 THEN 'vulnerability_intelligence' ELSE 'git' END, 'test', 'noise-' || g, NOW(), NOW(), jsonb_build_object('padding', repeat('x', 120)) FROM generate_series(1, 40000) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, collector_kind, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'sbom-12901-oci-manifest-' || g, 'sbom-12901-oci-' || (1 + (g % 10)), 'gen:sbom-12901-oci-' || (1 + (g % 10)), 'oci_registry.image_manifest', fact_domain_family('oci_registry.image_manifest'), 'manifest-' || g,
		        'oci_registry', 'oci_registry', 'manifest-' || g, NOW(), NOW(), jsonb_build_object('digest', 'sha256:other-' || g) FROM generate_series(1, 2000) AS g`,
	} {
		if _, err := seedTx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sbom fixture: %v", err)
		}
	}
	for i, r := range []struct {
		id, scope, gen, kind, ck, field, val string
		tomb                                 bool
	}{
		{"k1", "sbom-12901-oci-1", "gen:sbom-12901-oci-1", "oci_registry.image_referrer", "oci_registry", "subject_digest", digest, false},
		{"k2", "sbom-12901-sbom", "gen:sbom-12901-sbom", "sbom.document", "sbom_attestation", "document_digest", digest, false},
		{"k3", "sbom-12901-scan", "gen:sbom-12901-scan", "sbom.component", "scanner_worker", "document_id", docID, false},
		{"k4", "sbom-12901-sbom", "gen:sbom-12901-sbom", "sbom.dependency_relationship", "sbom_attestation", "document_id", docID, false},
		{"k5", "sbom-12901-sbom", "gen:sbom-12901-sbom", "sbom.external_reference", "sbom_attestation", "digest", digest, false},
		{"k6", "sbom-12901-sbom", "gen:sbom-12901-sbom", "attestation.statement", "sbom_attestation", "statement_id", stmtID, false},
		{"k7", "sbom-12901-sbom", "gen:sbom-12901-sbom", "attestation.signature_verification", "sbom_attestation", "statement_digest", digest, false},
		{"k8", "sbom-12901-synth", "gen:sbom-12901-synth", "attestation.slsa_provenance", "synthetic", "payload_digest", digest, false},
		{"k9", "sbom-12901-scan", "gen:sbom-12901-scan", "sbom.warning", "scanner_worker", "referrer_digest", digest, false},
		{"derived", "image://derived/sbom-12901", "gen:image://derived/sbom-12901", "sbom.document", "synthetic", "subject_digest", digest, false},
		{"tomb", "sbom-12901-sbom", "gen:sbom-12901-sbom", "sbom.document", "sbom_attestation", "subject_digest", digest, true},
		{"old", "sbom-12901-sbom", "gen:sbom-12901-superseded", "sbom.document", "sbom_attestation", "subject_digest", digest, false},
	} {
		if _, err := seedTx.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, collector_kind, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, $5, $5, $1, NOW(), NOW(), $6, jsonb_build_object($7::text, $8::text))`,
			fmt.Sprintf("sbom-12901-%02d-%s", i, r.id), r.scope, r.gen, r.kind, r.ck, r.tomb, r.field, r.val); err != nil {
			t.Fatalf("seed sbom row %s: %v", r.id, err)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("commit sbom seed: %v", err)
	}
	for _, table := range []string{"ingestion_scopes", "scope_generations", "fact_records"} {
		if _, err := database.ExecContext(ctx, "VACUUM ANALYZE "+table); err != nil {
			t.Fatalf("vacuum analyze %s: %v", table, err)
		}
	}

	const refQuery = `SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind, fact.stable_fact_key, fact.schema_version, fact.collector_kind, fact.fencing_token, fact.source_confidence, fact.source_system, fact.source_fact_key, COALESCE(fact.source_uri, ''), COALESCE(fact.source_record_id, ''), fact.observed_at, fact.is_tombstone, fact.payload FROM fact_records AS fact JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id WHERE fact.fact_kind IN ('oci_registry.image_referrer','sbom.document','sbom.component','sbom.dependency_relationship','sbom.external_reference','attestation.statement','attestation.signature_verification','attestation.slsa_provenance','sbom.warning') AND fact.is_tombstone = FALSE AND generation.status = 'active' AND (fact.payload->>'subject_digest' = ANY($1::text[]) OR fact.payload->>'digest' = ANY($1::text[]) OR fact.payload->>'referrer_digest' = ANY($1::text[]) OR fact.payload->>'document_digest' = ANY($1::text[]) OR fact.payload->>'document_id' = ANY($1::text[]) OR fact.payload->>'statement_digest' = ANY($1::text[]) OR fact.payload->>'payload_digest' = ANY($1::text[]) OR fact.payload->>'statement_id' = ANY($1::text[])) AND ($2 = '' OR convert_to(fact.fact_id, 'UTF8') > convert_to($2, 'UTF8')) ORDER BY convert_to(fact.fact_id, 'UTF8') ASC LIMIT $3`
	keys := array.StringArray{digest, docID, stmtID}
	protectedSQL, err := (FactStore{impactStaticSnapshot: true}).protectedImpactStaticFactSQL(activefacts.ListActiveSBOMAttestationAttachmentFactsQuery)
	if err != nil {
		t.Fatalf("protectedImpactStaticFactSQL: %v", err)
	}
	var gotCount, refMinusNew, newMinusRef, protectedCount int
	for _, check := range []struct {
		sql  string
		dest *int
	}{
		{"SELECT count(*) FROM (" + activefacts.ListActiveSBOMAttestationAttachmentFactsQuery + ") AS q", &gotCount},
		{"SELECT count(*) FROM ((" + refQuery + ") EXCEPT ALL (" + activefacts.ListActiveSBOMAttestationAttachmentFactsQuery + ")) AS d", &refMinusNew},
		{"SELECT count(*) FROM ((" + activefacts.ListActiveSBOMAttestationAttachmentFactsQuery + ") EXCEPT ALL (" + refQuery + ")) AS d", &newMinusRef},
		{"SELECT count(*) FROM (" + protectedSQL + ") AS q", &protectedCount},
	} {
		if err := database.QueryRowContext(ctx, check.sql, keys, "", 500).Scan(check.dest); err != nil {
			t.Fatalf("parity query: %v", err)
		}
	}
	if gotCount != 10 || refMinusNew != 0 || newMinusRef != 0 || protectedCount != 9 {
		t.Fatalf("SBOM parity mismatch: count=%d ref-new=%d new-ref=%d protected=%d (want 10,0,0,9)", gotCount, refMinusNew, newMinusRef, protectedCount)
	}

	assertSBOMPlan := func(mode string) string {
		t.Helper()
		tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("begin sbom explain tx (%s): %v", mode, err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
			t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
		}
		var planJSON string
		if mode == "force_generic_plan" {
			if _, err := tx.ExecContext(ctx, "PREPARE eshu_sbom_plan (text[], text, integer) AS "+activefacts.ListActiveSBOMAttestationAttachmentFactsQuery); err != nil {
				t.Fatalf("PREPARE sbom (%s): %v", mode, err)
			}
			defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE eshu_sbom_plan") }()
			execStmt := fmt.Sprintf("EXECUTE eshu_sbom_plan (ARRAY['%s','%s','%s']::text[], '', 500)", digest, docID, stmtID)
			if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execStmt).Scan(&planJSON); err != nil {
				t.Fatalf("EXPLAIN EXECUTE sbom (%s): %v", mode, err)
			}
			if !strings.Contains(planJSON, "$1") {
				t.Fatalf("SBOM query (%s) did not produce a generic plan (missing $1):\n%s", mode, planJSON)
			}
		} else if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+activefacts.ListActiveSBOMAttestationAttachmentFactsQuery, keys, "", 500).Scan(&planJSON); err != nil {
			t.Fatalf("EXPLAIN sbom (%s): %v", mode, err)
		}
		if !strings.Contains(planJSON, "collector_kind") {
			t.Fatalf("SBOM query (%s) plan lacks collector_kind filter:\n%s", mode, planJSON)
		}
		sawScopeGenIdx := false
		for _, node := range flattenExplainPlanNodes(t, planJSON) {
			if node.IndexName == "fact_records_scope_generation_idx" ||
				(strings.HasPrefix(node.IndexName, "fact_records_") && strings.Contains(node.IndexName, "_scope_id_generation_id_fact_")) {
				sawScopeGenIdx = true
			}
			if node.IndexName == "fact_records_scope_generation_keyset_idx" ||
				(strings.HasPrefix(node.IndexName, "fact_records_") && strings.Contains(node.IndexName, "_scope_id_generation_id_obs")) ||
				(node.NodeType == "Seq Scan" && (node.RelationName == "fact_records" || node.RelationName == "fact_records_supply_chain")) {
				t.Fatalf("SBOM query (%s) chose forbidden access %s/%s:\n%s", mode, node.NodeType, node.IndexName, planJSON)
			}
		}
		if !sawScopeGenIdx {
			t.Fatalf("SBOM query (%s) did not use fact_records_scope_generation_idx:\n%s", mode, planJSON)
		}
		t.Logf("activefacts.ListActiveSBOMAttestationAttachmentFactsQuery (%s): %s", mode, planJSON)
		return planJSON
	}
	autoPlanJSON := assertSBOMPlan("auto")
	_ = assertSBOMPlan("force_generic_plan")
	// With migration 008-017's fact_records_active_fact_kind_idx installed, the
	// un-LATERALed refQuery now seeks fact_records_supply_chain_active_fact_kind_idx
	// directly rather than scanning the 40k noise rows. Verify that fast path,
	// then measure the pre-index legacy baseline inside a rolled-back transaction
	// so the >5x eligible_scopes+LATERAL cutover assertion still measures the
	// original pre-index scan (#12901, #13745).
	var indexedRefPlanJSON string
	if err := database.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+refQuery, keys, "", 500).Scan(&indexedRefPlanJSON); err != nil {
		t.Fatalf("EXPLAIN indexed legacy SBOM query: %v", err)
	}
	sawActiveFactKindIdx := false
	for _, node := range flattenExplainPlanNodes(t, indexedRefPlanJSON) {
		if strings.HasPrefix(node.IndexName, "fact_records_") && strings.HasSuffix(node.IndexName, "_active_fact_kind_idx") {
			sawActiveFactKindIdx = true
		}
	}
	if !sawActiveFactKindIdx {
		t.Fatalf("expected refQuery to use fact_records_*_active_fact_kind_idx:\n%s", indexedRefPlanJSON)
	}

	legacyTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin legacy SBOM explain tx: %v", err)
	}
	defer func() { _ = legacyTx.Rollback() }()
	if _, err := legacyTx.ExecContext(ctx, `DROP INDEX IF EXISTS fact_records_active_fact_kind_idx`); err != nil {
		t.Fatalf("drop active_fact_kind_idx in rolled-back tx: %v", err)
	}
	var legacyPlanJSON string
	if err := legacyTx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+refQuery, keys, "", 500).Scan(&legacyPlanJSON); err != nil {
		t.Fatalf("EXPLAIN legacy SBOM query: %v", err)
	}
	if err := legacyTx.Rollback(); err != nil {
		t.Fatalf("rollback legacy SBOM explain tx: %v", err)
	}
	legacyBlocks, legacyFactBlocks, legacyMS := explainAnalyzeBuffersMetrics(t, legacyPlanJSON)
	newBlocks, newFactBlocks, newMS := explainAnalyzeBuffersMetrics(t, autoPlanJSON)
	indexedBlocks, indexedFactBlocks, indexedMS := explainAnalyzeBuffersMetrics(t, indexedRefPlanJSON)
	t.Logf("sbom_attestation_attachment (10k scopes, 40k noise facts) BEFORE (pre-index legacy): total=%d fact=%d exec=%.2fms | AFTER (eligible_scopes+LATERAL): total=%d fact=%d exec=%.2fms | WITH active_fact_kind_idx: total=%d fact=%d exec=%.2fms",
		legacyBlocks, legacyFactBlocks, legacyMS, newBlocks, newFactBlocks, newMS, indexedBlocks, indexedFactBlocks, indexedMS)
	if newFactBlocks*5 >= legacyFactBlocks {
		t.Fatalf("SBOM eligible_scopes+LATERAL fact_records buffers (%d) did not cut legacy buffers (%d) by >5x", newFactBlocks, legacyFactBlocks)
	}
}
