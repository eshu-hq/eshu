// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// TestLookupKeyBackfillRebuildsVersionedRowsAndKeys is the live proof for
// the #10875 rebuild: legacy facts with no sidecar rows get version-1
// relationship rows plus security-alert keys from the same derivation the
// save path uses, a rerun is a no-op, and the ready marker flips the keyed
// security reader on only when set.
func TestLookupKeyBackfillRebuildsVersionedRowsAndKeys(t *testing.T) {
	dsn := os.Getenv("ESHU_SECURITY_ALERT_KEYED_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SECURITY_ALERT_KEYED_PROOF_DSN to run the lookup-key backfill proof")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := fmt.Sprintf("lookup_key_backfill_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL, stable_fact_key TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL DEFAULT '0', collector_kind TEXT NOT NULL DEFAULT 'u',
    fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'u',
    source_system TEXT NOT NULL DEFAULT 'git', source_fact_key TEXT NOT NULL DEFAULT '',
    source_uri TEXT NULL, source_record_id TEXT NULL, observed_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
)`,
		`CREATE TABLE relationship_reference_candidate_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    source_repo_id TEXT NOT NULL, reference_key TEXT NOT NULL,
    keys_version SMALLINT NOT NULL DEFAULT 0, fact_kind TEXT NOT NULL DEFAULT '',
    artifact_type_norm TEXT NOT NULL DEFAULT '', path_norm TEXT NOT NULL DEFAULT '',
    content_argocd_kind BOOLEAN NOT NULL DEFAULT FALSE,
    content_salt_gitfs BOOLEAN NOT NULL DEFAULT FALSE,
    flux_git_nonempty BOOLEAN NOT NULL DEFAULT FALSE,
    um_kind_application BOOLEAN NOT NULL DEFAULT FALSE,
    um_artifact_argocd BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applications BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applicationsets BOOLEAN NOT NULL DEFAULT FALSE,
    um_flux_git_repositories BOOLEAN NOT NULL DEFAULT FALSE,
    reference_tokens TEXT[] NOT NULL DEFAULT '{}'::text[],
    PRIMARY KEY (fact_id)
)`,
		`CREATE TABLE security_alert_reconciliation_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    key_kind TEXT NOT NULL, key_value TEXT NOT NULL,
    PRIMARY KEY (fact_id, key_kind, key_value)
)`,
		`CREATE TABLE security_alert_reconciliation_key_backfill_markers (marker_name TEXT PRIMARY KEY, completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, observed_at, payload) VALUES
('fact-terraform', 'scope-1', 'gen-1', 'content', NOW(), '{"repo_id": "acme/app", "artifact_type": "terraform", "relative_path": "main.tf", "content": "module x { source = acme/lib }"}'),
('fact-argocd', 'scope-1', 'gen-1', 'content', NOW(), '{"repo_id": "acme/app", "artifact_type": "argocd", "content_path": "app.yaml", "content": "kind: Application"}'),
('fact-alert', 'scope-1', 'gen-1', 'security_alert.repository_alert', NOW(), '{"repository_id": "acme/app"}'),
('fact-alert-empty', 'scope-1', 'gen-1', 'security_alert.repository_alert', NOW(), '{}')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("proof ddl/seed: %v", err)
		}
	}
	store := SQLDB{DB: db}

	ready, err := SecurityAlertReconciliationKeysReady(ctx, store)
	if err != nil {
		t.Fatalf("readiness before backfill: %v", err)
	}
	if ready {
		t.Fatal("ready = true before the marker exists")
	}

	completed, err := LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("backfill run: %v", err)
	}
	if !completed {
		t.Fatal("completed = false after a full single-scope run")
	}
	var versions []int
	rows, err := db.QueryContext(ctx, `SELECT keys_version FROM relationship_reference_candidate_keys ORDER BY fact_id`)
	if err != nil {
		t.Fatalf("read versions: %v", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	_ = rows.Close()
	if len(versions) != 2 || versions[0] != relationshipReferenceCandidateKeysVersion || versions[1] != relationshipReferenceCandidateKeysVersion {
		t.Fatalf("keys_version = %v, want two version-%d rows (content facts only)", versions, relationshipReferenceCandidateKeysVersion)
	}
	var keyCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keyCount); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if keyCount != 1 {
		t.Fatalf("security keys = %d, want 1", keyCount)
	}
	missing, err := countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after run: %v", err)
	}
	if missing != 0 {
		t.Fatalf("missing = %d, want 0 (the keyless security fact is excluded by the keyable predicate)", missing)
	}
	scopes, err := lookupKeyBackfillScopes(ctx, store, 25)
	if err != nil {
		t.Fatalf("list scopes after run: %v", err)
	}
	if len(scopes) != 0 {
		t.Fatalf("scopes after run = %v, want none (converged: keyless facts do not hold a scope listed)", scopes)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM security_alert_reconciliation_keys WHERE fact_id = 'fact-alert'`); err != nil {
		t.Fatalf("drop alert keys: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 0 WHERE fact_id = 'fact-terraform'`); err != nil {
		t.Fatalf("downgrade version: %v", err)
	}
	missing, err = countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after drops: %v", err)
	}
	if missing != 2 {
		t.Fatalf("missing = %d, want 2 (keyless fact-alert and version-0 terraform; the keyless alert stays excluded)", missing)
	}
	healed, err := LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("heal run: %v", err)
	}
	if !healed {
		t.Fatal("heal run completed = false, want true")
	}
	missing, err = countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after heal: %v", err)
	}
	if missing != 0 {
		t.Fatalf("missing = %d after heal, want 0", missing)
	}
	var artifact, path string
	var argocd bool
	if err := db.QueryRowContext(ctx, `SELECT artifact_type_norm, path_norm, content_argocd_kind FROM relationship_reference_candidate_keys WHERE fact_id = 'fact-argocd'`).Scan(&artifact, &path, &argocd); err != nil {
		t.Fatalf("read rebuilt columns: %v", err)
	}
	if artifact != "argocd" || path != "app.yaml" || !argocd {
		t.Fatalf("rebuilt columns = (%q, %q, %v), want (argocd, app.yaml, true)", artifact, path, argocd)
	}

	var relBefore, keysBefore int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys`).Scan(&relBefore); err != nil {
		t.Fatalf("count rel before rerun: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keysBefore); err != nil {
		t.Fatalf("count keys before rerun: %v", err)
	}
	completed, err = LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("backfill rerun: %v", err)
	}
	if !completed {
		t.Fatal("rerun completed = false, want true (nothing missing)")
	}
	var relAfter, keysAfter int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys`).Scan(&relAfter); err != nil {
		t.Fatalf("count rel after rerun: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keysAfter); err != nil {
		t.Fatalf("count keys after rerun: %v", err)
	}
	if relBefore != relAfter || keysBefore != keysAfter {
		t.Fatalf("rerun changed row counts rel %d->%d keys %d->%d, want identical", relBefore, relAfter, keysBefore, keysAfter)
	}

	if err := MarkSecurityAlertReconciliationKeysReady(ctx, store); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	ready, err = SecurityAlertReconciliationKeysReady(ctx, store)
	if err != nil {
		t.Fatalf("readiness after marker: %v", err)
	}
	if !ready {
		t.Fatal("ready = false after the marker exists")
	}
}

// run12533V3OversizedRevokeAndWriteCostProof proves three live PG18 invariants
// for #12533: (1) a 4 KiB contiguous hex blob inserts into the fastupdate=off
// GIN index without SQLSTATE 54000 and keeps neighboring tokens searchable,
// (2) revoking v3 keeps v2 intact on stale-v2 residue while atomically revoking
// both v3 and v2 on stale-v1 residue, and (3) realistic multi-KB ingest latency,
// relation/index sizes, and Pass 1 v2->v3 backfill throughput are measured.
func run12533V3OversizedRevokeAndWriteCostProof(t *testing.T) {
	t.Helper()
	ctx, db := open12019DisposableDB(t)
	store := SQLDB{DB: db}
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	// 1. Oversized 4096-byte hex blob + normal neighbor token on live PG18 GIN.
	oversizedHex := strings.Repeat("ab", 2048)
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ('git-repository-scope:v3-proof', 'repository', 'git', 'v3-proof', 'git', 'p0', $1, $1, 'active', 'gen-v3-1')`, at); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('gen-v3-1', 'git-repository-scope:v3-proof', 'snapshot', $1, $1, 'active')`, at); err != nil {
		t.Fatalf("seed gen: %v", err)
	}
	oversizedEnv := facts.Envelope{
		FactID: "f-oversized-blob", ScopeID: "git-repository-scope:v3-proof", GenerationID: "gen-v3-1",
		FactKind: "content", ObservedAt: at,
		Payload: map[string]any{"repo_id": "v3-proof", "content": "blob=" + oversizedHex + " oversized-neighbor-svc"},
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		VALUES ('f-oversized-blob', 'git-repository-scope:v3-proof', 'gen-v3-1', 'content', 's-ov', 'git', 's-ov', $1, $1, FALSE, $2::jsonb, fact_domain_family('content'))`,
		at, fmt.Sprintf(`{"repo_id":"v3-proof","content":"blob=%s oversized-neighbor-svc"}`, oversizedHex)); err != nil {
		t.Fatalf("seed oversized fact: %v", err)
	}
	if err := refreshRelationshipReferenceCandidateKeys(ctx, store, []facts.Envelope{oversizedEnv}); err != nil {
		t.Fatalf("direct upsert with 4KB hex blob must succeed on PG18 GIN: %v", err)
	}
	// Downgrade to v2 and verify Pass 1 backfill also upgrades the 4KB blob row cleanly to v3.
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 2, reference_tokens = '{}'::text[] WHERE fact_id = 'f-oversized-blob'`); err != nil {
		t.Fatalf("downgrade oversized row: %v", err)
	}
	var state RelationshipReferenceCandidateKeyBackfillState
	if rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 20, 50, time.Minute); err != nil || !rep.Ready || rep.Pass1Upserted != 1 {
		t.Fatalf("Pass 1 upgrade of 4KB blob = (%+v, %v), want Ready=true Pass1Upserted=1", rep, err)
	}
	// Verify keyed Query B finds the row by its normal neighbor token.
	neighborCat := []relationships.CatalogEntry{{RepoID: "repository:r_nbr", Aliases: []string{"oversized-neighbor-svc"}}}
	found, _, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, store, neighborCat, neighborCat, backfill.RelationshipFactLoadBudget{}, 50)
	if err != nil || len(found) != 1 || found[0].FactID != "f-oversized-blob" {
		t.Fatalf("keyed Query B neighbor lookup = (%d, %v), want [f-oversized-blob]", len(found), err)
	}

	// 2. Conditional v2 marker revocation: stale v2 revokes only v3; stale v1 revokes both v3 and v2.
	stampBoth := func() {
		if _, err := db.ExecContext(ctx, `INSERT INTO relationship_reference_candidate_keys_backfill_markers (marker_name) VALUES ($1), ($2) ON CONFLICT DO NOTHING`,
			backfill.RelationshipReferenceCandidateKeyV2BackfillMarker, backfill.RelationshipReferenceCandidateKeyBackfillMarker); err != nil {
			t.Fatalf("stamp v2+v3: %v", err)
		}
	}
	hasMarker := func(name string) bool {
		var ok bool
		if err := db.QueryRowContext(ctx, backfill.RelationshipReferenceCandidateKeysReadySQL, name).Scan(&ok); err != nil {
			t.Fatalf("probe marker %s: %v", name, err)
		}
		return ok
	}
	stampBoth()
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 2 WHERE fact_id = 'f-oversized-blob'`); err != nil {
		t.Fatalf("set v2: %v", err)
	}
	if err := RevokeRelationshipReferenceCandidateKeysReady(ctx, store); err != nil {
		t.Fatalf("revoke on v2 residue: %v", err)
	}
	if hasMarker(backfill.RelationshipReferenceCandidateKeyBackfillMarker) || !hasMarker(backfill.RelationshipReferenceCandidateKeyV2BackfillMarker) {
		t.Fatalf("stale-v2 revoke markers v3=%v v2=%v, want false/true",
			hasMarker(backfill.RelationshipReferenceCandidateKeyBackfillMarker),
			hasMarker(backfill.RelationshipReferenceCandidateKeyV2BackfillMarker))
	}
	stampBoth()
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 1 WHERE fact_id = 'f-oversized-blob'`); err != nil {
		t.Fatalf("set v1: %v", err)
	}
	if err := RevokeRelationshipReferenceCandidateKeysReady(ctx, store); err != nil {
		t.Fatalf("revoke on v1 residue: %v", err)
	}
	if hasMarker(backfill.RelationshipReferenceCandidateKeyBackfillMarker) || hasMarker(backfill.RelationshipReferenceCandidateKeyV2BackfillMarker) {
		t.Fatalf("stale-v1 revoke markers v3=%v v2=%v, want false/false",
			hasMarker(backfill.RelationshipReferenceCandidateKeyBackfillMarker),
			hasMarker(backfill.RelationshipReferenceCandidateKeyV2BackfillMarker))
	}

	// 3. Realistic multi-KB write/ingest latency, index/table size, and Pass 1 throughput (1,000 facts).
	const realisticCount = 1000
	envelopes := make([]facts.Envelope, 0, realisticCount)
	var contentBuf strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&contentBuf, "module \"svc_%02d\" { source = \"registry.example.invalid/platform/module-%02d/aws\" version = \"1.%d.0\" }\n", i, i, i)
	}
	baseBody := contentBuf.String() // ~3.8 KiB, ~90 distinct tokens per file
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin realistic seed: %v", err)
	}
	for i := 0; i < realisticCount; i++ {
		fid := fmt.Sprintf("f-real-%04d", i)
		body := fmt.Sprintf("%s# unique-svc-%04d repo=r_%08x\n", baseBody, i, i+1)
		envelopes = append(envelopes, facts.Envelope{
			FactID: fid, ScopeID: "git-repository-scope:v3-proof", GenerationID: "gen-v3-1",
			FactKind: "content", ObservedAt: at.Add(time.Duration(i) * time.Millisecond),
			Payload: map[string]any{"repo_id": "v3-proof", "relative_path": fmt.Sprintf("infra/mod_%04d.tf", i), "content": body},
		})
		if _, err := tx.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, 'git-repository-scope:v3-proof', 'gen-v3-1', 'content', $1, 'git', $1, $2, $2, FALSE, jsonb_build_object('repo_id', 'v3-proof', 'relative_path', $3::text, 'content', $4::text), fact_domain_family('content'))`,
			fid, at.Add(time.Duration(i)*time.Millisecond), fmt.Sprintf("infra/mod_%04d.tf", i), body); err != nil {
			_ = tx.Rollback()
			t.Fatalf("seed realistic fact %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit realistic facts: %v", err)
	}
	// Baseline write cost: 500 realistic rows without tokens_gin_idx.
	if _, err := db.ExecContext(ctx, `DROP INDEX relationship_reference_candidate_keys_tokens_gin_idx`); err != nil {
		t.Fatalf("drop tokens_gin_idx for baseline: %v", err)
	}
	t0 := time.Now()
	if err := refreshRelationshipReferenceCandidateKeys(ctx, store, envelopes[:500]); err != nil {
		t.Fatalf("baseline 500-row upsert: %v", err)
	}
	writeWithoutGIN := time.Since(t0)

	// Recreate tokens_gin_idx (fastupdate = off) and measure 500 realistic rows with GIN enabled.
	if _, err := db.ExecContext(ctx, `CREATE INDEX relationship_reference_candidate_keys_tokens_gin_idx ON relationship_reference_candidate_keys USING gin (reference_tokens) WITH (fastupdate = off) WHERE keys_version >= 3`); err != nil {
		t.Fatalf("recreate tokens_gin_idx: %v", err)
	}
	t1 := time.Now()
	if err := refreshRelationshipReferenceCandidateKeys(ctx, store, envelopes[500:]); err != nil {
		t.Fatalf("v3 GIN 500-row upsert: %v", err)
	}
	writeWithGIN := time.Since(t1)

	// Downgrade all 1,000 rows to v2 and time Pass 1 v2->v3 backfill.
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 2, reference_tokens = '{}'::text[] WHERE fact_id LIKE 'f-real-%'`); err != nil {
		t.Fatalf("downgrade realistic rows to v2: %v", err)
	}
	var bfState RelationshipReferenceCandidateKeyBackfillState
	t2 := time.Now()
	repBF, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &bfState, 25, 500, time.Minute)
	backfillDur := time.Since(t2)
	if err != nil || !repBF.Ready || repBF.Pass1Upserted < realisticCount {
		t.Fatalf("realistic Pass 1 backfill = (%+v, %v), want Ready=true Pass1Upserted>=%d", repBF, err, realisticCount)
	}
	var sidecarBytes, tokensGINBytes, factBytes, trgmBytes int64
	// Post-522 fact_records is a partitioned parent (near-zero heap of its
	// own) and the anchor trigram index builds leaf-local on the code and
	// cloud_infra leaves with _<family> suffixes, so both sizes sum the
	// partition family. The prefix LIKEs also match the pre-cutover
	// monolithic names, keeping this log-only probe working either way.
	if err := db.QueryRowContext(ctx, `SELECT
		pg_relation_size('relationship_reference_candidate_keys'),
		pg_relation_size('relationship_reference_candidate_keys_tokens_gin_idx'),
		pg_relation_size('fact_records') + COALESCE((
			SELECT SUM(pg_relation_size(c.oid)) FROM pg_inherits i
			JOIN pg_class c ON c.oid = i.inhrelid
			JOIN pg_class p ON p.oid = i.inhparent
			WHERE p.relname = 'fact_records' AND p.relnamespace = current_schema()::regnamespace
		), 0),
		COALESCE((
			SELECT SUM(pg_relation_size(c.oid)) FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema() AND c.relname LIKE 'fact_records_anchor_payload_trgm_idx%'
		), 0)`).Scan(&sidecarBytes, &tokensGINBytes, &factBytes, &trgmBytes); err != nil {
		t.Fatalf("measure relation sizes: %v", err)
	}
	rowsPerSec := float64(repBF.Pass1Upserted) / backfillDur.Seconds()
	t.Logf("=== REALISTIC MULTI-KB WRITE/BACKFILL COST (1,000 rows, ~%d B/row) ===\n"+
		"500-row upsert without tokens_gin_idx: %s\n"+
		"500-row upsert WITH    tokens_gin_idx (fastupdate=off): %s (ratio %.2fx)\n"+
		"Pass 1 v2->v3 backfill (%d rows, page=500): %s (%.0f rows/s)\n"+
		"Sizes: sidecar=%d KB | tokens_gin_idx=%d KB | fact_records=%d KB | trgm_idx=%d KB",
		len(baseBody), writeWithoutGIN, writeWithGIN,
		float64(writeWithGIN)/float64(writeWithoutGIN),
		repBF.Pass1Upserted, backfillDur, rowsPerSec,
		sidecarBytes/1024, tokensGINBytes/1024, factBytes/1024, trgmBytes/1024)
}
