// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func gatePayload(environment, outcome, intentID string) map[string]any {
	return cicdRunCorrelationPayload(CICDRunCorrelationWrite{IntentID: intentID, ScopeID: "s", GenerationID: "g", Cause: intentID},
		CICDRunCorrelationDecision{
			Provider: "github_actions", RunID: "1", RunAttempt: "1", RepositoryID: "repository:r",
			ArtifactDigest: "sha256:a", ImageRef: "img:1", Environment: environment,
			Outcome: CICDRunCorrelationOutcome(outcome), EvidenceFactIDs: []string{intentID},
		})
}

// TestCompletionDigestIgnoresPerPassFields: two passes that derive the same
// consumer truth differ in intent, cause and evidence ids, and must hash alike;
// a consumer-read field must not.
func TestCompletionDigestIgnoresPerPassFields(t *testing.T) {
	t.Parallel()

	first := completionDigest(gatePayload("prod", "exact", "intent-1"))
	if first == "" || first != completionDigest(gatePayload("prod", "exact", "intent-2")) {
		t.Fatal("per-pass fields changed the consumer digest")
	}
	if first == completionDigest(gatePayload("staging", "exact", "intent-1")) {
		t.Fatal("a changed environment kept the consumer digest")
	}
	if first == completionDigest(gatePayload("prod", "rejected", "intent-1")) {
		t.Fatal("a changed outcome kept the consumer digest")
	}
}

// TestCompletionChangedVerdict pins the verdict rule: no rows, a new row, a
// revived tombstone or a different digest is changed; the same digests are not.
func TestCompletionChangedVerdict(t *testing.T) {
	t.Parallel()

	digest := completionDigest(gatePayload("prod", "exact", "i"))
	cases := []struct {
		name   string
		rows   map[string]string
		stored map[string]storedCompletionRow
		want   bool
	}{
		{"no rows has no baseline", nil, nil, true},
		{"new row", map[string]string{"f": digest}, nil, true},
		{"revived tombstone", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {tombstone: true, digest: digest}}, true},
		{"different digest", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {digest: "other"}}, true},
		{"identical rewrite", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {digest: digest}}, false},
	}
	for _, tc := range cases {
		if got := completionChanged(tc.rows, tc.stored); got != tc.want {
			t.Fatalf("%s: changed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestShouldEmitCompletion: a missing verdict emits, 0 suppresses, 1 emits.
func TestShouldEmitCompletion(t *testing.T) {
	t.Parallel()

	if !ShouldEmitCompletion(reducercontract.Result{}) {
		t.Fatal("a result without the verdict must emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{SubSignals: map[string]float64{CompletionChangedSignal: 0}}) {
		t.Fatal("an unchanged verdict must not emit")
	}
	if !ShouldEmitCompletion(reducercontract.Result{SubSignals: map[string]float64{CompletionChangedSignal: 1}}) {
		t.Fatal("a changed verdict must emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{Status: reducercontract.ResultStatusSuperseded}) {
		t.Fatal("a superseded result must not emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{
		Status:     reducercontract.ResultStatusSuperseded,
		SubSignals: map[string]float64{CompletionChangedSignal: 1},
	}) {
		t.Fatal("a superseded result must not emit even with a positive sub-signal")
	}
}

func TestCompletionChangedWithKeysSymmetricDiffAndFailOpen(t *testing.T) {
	t.Parallel()

	// True no-op empty pass (empty newRows and empty stored) must not emit an
	// unbounded completion wake (#12876).
	changed, keys := completionChangedWithKeys(nil, nil)
	if changed || keys != nil {
		t.Fatalf("empty new + empty stored = changed=%v keys=%+v, want changed=false keys=nil", changed, keys)
	}

	// Empty newRows with only tombstoned stored rows is also a no-op.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"dead": {tombstone: true, artifactDigest: "sha256:dead", imageRef: "img:dead", repositoryID: "org/dead"},
	})
	if changed || keys != nil {
		t.Fatalf("empty new + tombstoned stored = changed=%v keys=%+v, want changed=false keys=nil", changed, keys)
	}

	// Deletion pass (non-empty live stored, empty newRows) emits exact deleted keys.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"del": {digest: "d1", artifactDigest: "SHA256:Del", imageRef: "Img:Del", repositoryID: "repository:Org/Del"},
	})
	if !changed || keys == nil || keys.Unbounded {
		t.Fatalf("deleted rows = changed=%v keys=%+v, want bounded changed=true", changed, keys)
	}
	if !reflect.DeepEqual(keys.Digests, []string{"sha256:del"}) ||
		!reflect.DeepEqual(keys.ImageRefs, []string{"img:del"}) ||
		!reflect.DeepEqual(keys.RepositoryIDs, []string{"org/del"}) {
		t.Fatalf("deleted keys mismatch: %+v", keys)
	}

	// Single-dimension deleted rows still emit exact bounded keys rather than
	// failing open to unbounded.
	for _, tc := range []struct {
		name      string
		row       storedCompletionRow
		wantDig   []string
		wantRef   []string
		wantRepos []string
	}{
		{
			name:    "digest only",
			row:     storedCompletionRow{digest: "d1", artifactDigest: "SHA256:Only"},
			wantDig: []string{"sha256:only"},
		},
		{
			name:    "image ref only",
			row:     storedCompletionRow{digest: "d1", imageRef: "Img:Only"},
			wantRef: []string{"img:only"},
		},
		{
			name:      "repository only",
			row:       storedCompletionRow{digest: "d1", repositoryID: "repository:Org/Only"},
			wantRepos: []string{"org/only"},
		},
	} {
		changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{"del": tc.row})
		if !changed || keys == nil || keys.Unbounded {
			t.Fatalf("%s: deleted row = changed=%v keys=%+v, want bounded changed=true", tc.name, changed, keys)
		}
		if !slices.Equal(keys.Digests, tc.wantDig) ||
			!slices.Equal(keys.ImageRefs, tc.wantRef) ||
			!slices.Equal(keys.RepositoryIDs, tc.wantRepos) {
			t.Fatalf("%s: deleted keys = %+v, want digests=%v refs=%v repos=%v", tc.name, keys, tc.wantDig, tc.wantRef, tc.wantRepos)
		}
	}

	// Deletion pass whose live stored row carries no targetable keys fails open to unbounded.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"empty-keys": {digest: "d1"},
	})
	if !changed || keys == nil || !keys.Unbounded {
		t.Fatalf("deleted row with empty keys = changed=%v keys=%+v, want changed=true unbounded", changed, keys)
	}

	// Deletion pass overflowing MaxCrossScopeTargetingKeys fails open to unbounded.
	overStored := make(map[string]storedCompletionRow, reducercontract.MaxCrossScopeTargetingKeys+1)
	for i := 0; i <= reducercontract.MaxCrossScopeTargetingKeys; i++ {
		id := string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)%10)) + "-" + string(rune('0'+(i/260)%10))
		overStored[id] = storedCompletionRow{digest: "d", artifactDigest: "sha256:" + id}
	}
	changed, keys = completionChangedWithKeys(nil, overStored)
	if !changed || keys == nil || !keys.Unbounded {
		t.Fatalf("over-cap deleted rows = changed=%v keys=%+v, want changed=true unbounded", changed, keys)
	}

	// Modified row emits union of old and new keys; unchanged row emits nothing.
	unchangedDigest := completionDigest(gatePayload("prod", "exact", "i1"))
	oldDigest := completionDigest(gatePayload("staging", "derived", "i1"))
	newDigest := completionDigest(gatePayload("prod", "exact", "i2"))
	newRows := map[string]newCompletionRow{
		"same": {digest: unchangedDigest, artifactDigest: "sha256:same", imageRef: "img:same", repositoryID: "repository:same"},
		"mod":  {digest: newDigest, artifactDigest: "SHA256:New", imageRef: "Img:New", repositoryID: "repository:Org/New"},
	}
	stored := map[string]storedCompletionRow{
		"same": {digest: unchangedDigest, artifactDigest: "sha256:same", imageRef: "img:same", repositoryID: "repository:same"},
		"mod":  {digest: oldDigest, artifactDigest: "sha256:old", imageRef: "img:old", repositoryID: "org/old"},
	}
	changed, keys = completionChangedWithKeys(newRows, stored)
	if !changed || keys == nil || keys.Unbounded {
		t.Fatalf("modified rows = changed=%v keys=%+v, want bounded changed=true", changed, keys)
	}
	if !reflect.DeepEqual(keys.Digests, []string{"sha256:new", "sha256:old"}) {
		t.Fatalf("Digests = %v", keys.Digests)
	}
	if !reflect.DeepEqual(keys.ImageRefs, []string{"img:new", "img:old"}) {
		t.Fatalf("ImageRefs = %v", keys.ImageRefs)
	}
	if !reflect.DeepEqual(keys.RepositoryIDs, []string{"org/new", "org/old"}) {
		t.Fatalf("RepositoryIDs = %v", keys.RepositoryIDs)
	}

	// Unchanged write returns changed=false, keys=nil.
	changed, keys = completionChangedWithKeys(
		map[string]newCompletionRow{"same": newRows["same"]},
		map[string]storedCompletionRow{"same": stored["same"]},
	)
	if changed || keys != nil {
		t.Fatalf("unchanged = changed=%v keys=%+v, want false nil", changed, keys)
	}
}

// TestWriteWithVerdictEmptyPassGenerationBoundaries verifies unit scenarios (e)
// and (f) from #12876: an empty pass after an already-empty generation returns
// (false, nil) even while gen-1 rows remain retained, and retrying the same
// empty pass yields the identical verdict and keys.
func TestWriteWithVerdictEmptyPassGenerationBoundaries(t *testing.T) {
	t.Parallel()

	priorGen := gateWrite("prod")
	priorGen.GenerationID = "gen-1"
	emptyGen2 := CICDRunCorrelationWrite{
		IntentID: "intent-g2", ScopeID: "scope-1", GenerationID: "gen-2",
		SourceSystem: "ci_cd_run", ClaimedAt: gateClaimedAt,
	}
	emptyGen3 := emptyGen2
	emptyGen3.IntentID, emptyGen3.GenerationID = "intent-g3", "gen-3"

	// (e) gen-3 empty after gen-2 empty, with gen-1 rows still retained -> (false, nil).
	dbGen3 := &verdictDB{
		stored:   storedAs(t, priorGen),
		priorGen: map[string]string{"gen-2": "gen-1", "gen-3": "gen-2"},
	}
	marker := &owedMarker{}
	res, err := writeVerdict(t, dbGen3, marker, emptyGen3)
	if err != nil || res.CompletionChanged == nil || *res.CompletionChanged || res.ChangedKeys != nil || marker.recorded != 0 {
		t.Fatalf("empty->empty gen-3 = changed=%v keys=%+v marker=%d err=%v, want false/nil/0/nil",
			res.CompletionChanged, res.ChangedKeys, marker.recorded, err)
	}

	// (f) Retrying gen-2 produces the identical deletion verdict and target keys.
	firstRes, err := writeVerdict(t, &verdictDB{stored: storedAs(t, priorGen), priorGen: map[string]string{"gen-2": "gen-1"}}, nil, emptyGen2)
	if err != nil || firstRes.CompletionChanged == nil || !*firstRes.CompletionChanged {
		t.Fatalf("first empty gen-2 = changed=%v err=%v, want changed=true", firstRes.CompletionChanged, err)
	}
	retryRes, err := writeVerdict(t, &verdictDB{stored: storedAs(t, priorGen), priorGen: map[string]string{"gen-2": "gen-1"}}, nil, emptyGen2)
	if err != nil || retryRes.CompletionChanged == nil || !*retryRes.CompletionChanged || !reflect.DeepEqual(retryRes.ChangedKeys, firstRes.ChangedKeys) {
		t.Fatalf("retry empty gen-2 = changed=%v keys=%+v err=%v, want match %+v", retryRes.CompletionChanged, retryRes.ChangedKeys, err, firstRes.ChangedKeys)
	}
}

type liveSQLBeginner struct{ db *sql.DB }

func (b liveSQLBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return liveSQLTx{tx}, nil
}

type liveSQLTx struct{ tx *sql.Tx }

func (t liveSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, query, args...)
}

func (t liveSQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.tx.QueryContext(ctx, query, args...)
}
func (t liveSQLTx) Commit() error   { return t.tx.Commit() }
func (t liveSQLTx) Rollback() error { return t.tx.Rollback() }

// TestWriteWithVerdictEmptyPassPriorGenerationLive proves the real PostgreSQL
// listPriorGenerationCICDRunCorrelationRowsQuery against PG18 across:
//   - first-ever empty generation -> (false, nil);
//   - gen-1 (rows) -> gen-2 (empty) -> (true, bounded deleted keys);
//   - retry of gen-2 (empty) -> identical (true, bounded deleted keys);
//   - gen-1 (retained rows) -> gen-2 (empty) -> gen-3 (empty) -> (false, nil);
//   - late retry of gen-2 after gen-3 activated -> still compares against gen-1;
//   - never-activated superseded/failed gen between gen-1 and gen-4 -> compares against gen-1.
func TestWriteWithVerdictEmptyPassPriorGenerationLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN not set; skipping Postgres integration test")
	}
	sqlDB := postgresproof.OpenIsolatedSchema(t, dsn, "cicdrun_empty_prior", func(ctx context.Context, conn *sql.DB) error {
		for _, stmt := range []string{
			`CREATE TABLE ingestion_scopes (
				scope_id TEXT PRIMARY KEY,
				scope_kind TEXT NOT NULL,
				source_system TEXT NOT NULL,
				source_key TEXT NOT NULL,
				collector_kind TEXT NOT NULL,
				partition_key TEXT NOT NULL,
				observed_at TIMESTAMPTZ NOT NULL,
				ingested_at TIMESTAMPTZ NOT NULL,
				status TEXT NOT NULL,
				active_generation_id TEXT NULL
			)`,
			`CREATE TABLE scope_generations (
				generation_id TEXT PRIMARY KEY,
				scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
				trigger_kind TEXT NOT NULL,
				is_delta BOOLEAN NOT NULL DEFAULT FALSE,
				observed_at TIMESTAMPTZ NOT NULL,
				ingested_at TIMESTAMPTZ NOT NULL,
				status TEXT NOT NULL,
				activated_at TIMESTAMPTZ NULL,
				superseded_at TIMESTAMPTZ NULL
			)`,
			`CREATE INDEX scope_generations_scope_idx ON scope_generations (scope_id, status, ingested_at DESC)`,
			`CREATE TABLE fact_records (
				fact_id TEXT PRIMARY KEY,
				scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
				generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
				fact_kind TEXT NOT NULL,
				stable_fact_key TEXT NOT NULL,
				schema_version TEXT NOT NULL DEFAULT '0.0.0',
				collector_kind TEXT NOT NULL DEFAULT 'unknown',
				fencing_token BIGINT NOT NULL DEFAULT 0,
				source_confidence TEXT NOT NULL DEFAULT 'unknown',
				source_system TEXT NOT NULL,
				source_fact_key TEXT NOT NULL,
				source_uri TEXT NULL,
				source_record_id TEXT NULL,
				observed_at TIMESTAMPTZ NOT NULL,
				ingested_at TIMESTAMPTZ NOT NULL,
				is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
				payload JSONB NOT NULL DEFAULT '{}'::jsonb,
				domain_family TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
	ctx := context.Background()

	const scopeID = "ci_cd_run:12876-empty-prior-live"

	t0 := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		VALUES ($1, 'ci_cd_run', 'ci_cd_run', '12876-live', 'github_actions', '12876-live', $2, $2, 'active')`, scopeID, t0)
	insertGen := func(genID, status string, at time.Time, activatedAt, supersededAt *time.Time) {
		mustExec(`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status, activated_at, superseded_at)
			VALUES ($1, $2, 'poll', false, $3, $3, $4, $5, $6)`,
			genID, scopeID, at, status, activatedAt, supersededAt)
	}
	writer := PostgresCICDRunCorrelationWriter{DB: sqlDB, Beginner: liveSQLBeginner{sqlDB}}
	emptyWrite := func(genID string) CICDRunCorrelationWrite {
		return CICDRunCorrelationWrite{
			IntentID: "intent-" + genID, ScopeID: scopeID, GenerationID: genID,
			SourceSystem: "ci_cd_run", ClaimedAt: gateClaimedAt,
		}
	}

	// 1. First-ever empty generation (gen-0) -> (false, nil).
	t1 := t0.Add(time.Minute)
	insertGen("gen-12876-0", "active", t1, &t1, nil)
	res, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-0"))
	if err != nil || res.CompletionChanged == nil || *res.CompletionChanged || res.ChangedKeys != nil {
		t.Fatalf("first empty gen-0 = changed=%v keys=%+v err=%v, want false/nil/nil", res.CompletionChanged, res.ChangedKeys, err)
	}

	// 2. gen-1 activates with 1 correlation row.
	t2 := t0.Add(2 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-0", t2)
	insertGen("gen-12876-1", "active", t2, &t2, nil)
	gen1Write := gateWrite("prod")
	gen1Write.ScopeID, gen1Write.GenerationID = scopeID, "gen-12876-1"
	if _, err := writer.WriteCICDRunCorrelations(ctx, gen1Write); err != nil {
		t.Fatalf("seed gen-1 rows: %v", err)
	}

	// 3. gen-2 activates empty -> detects deletion of gen-1 rows; retry yields identical result.
	t3 := t0.Add(3 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-1", t3)
	insertGen("gen-12876-2", "active", t3, &t3, nil)
	resG2, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2.CompletionChanged == nil || !*resG2.CompletionChanged || resG2.ChangedKeys == nil || resG2.ChangedKeys.Unbounded {
		t.Fatalf("empty gen-2 after gen-1 = changed=%v keys=%+v err=%v, want bounded changed=true", resG2.CompletionChanged, resG2.ChangedKeys, err)
	}
	resG2Retry, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2Retry.CompletionChanged == nil || !*resG2Retry.CompletionChanged || !reflect.DeepEqual(resG2Retry.ChangedKeys, resG2.ChangedKeys) {
		t.Fatalf("retry empty gen-2 = changed=%v keys=%+v err=%v, want identical %+v", resG2Retry.CompletionChanged, resG2Retry.ChangedKeys, err, resG2.ChangedKeys)
	}

	// 4. gen-3 activates empty while gen-1 rows remain retained -> compares against empty gen-2 -> (false, nil).
	t4 := t0.Add(4 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-2", t4)
	insertGen("gen-12876-3", "active", t4, &t4, nil)
	resG3, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-3"))
	if err != nil || resG3.CompletionChanged == nil || *resG3.CompletionChanged || resG3.ChangedKeys != nil {
		t.Fatalf("empty gen-3 after empty gen-2 (gen-1 retained) = changed=%v keys=%+v err=%v, want false/nil/nil", resG3.CompletionChanged, resG3.ChangedKeys, err)
	}

	// 5. Late retry of superseded gen-2 still compares against gen-1 (not active gen-3).
	resG2Late, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-2"))
	if err != nil || resG2Late.CompletionChanged == nil || !*resG2Late.CompletionChanged || !reflect.DeepEqual(resG2Late.ChangedKeys, resG2.ChangedKeys) {
		t.Fatalf("late retry gen-2 = changed=%v keys=%+v err=%v, want identical %+v", resG2Late.CompletionChanged, resG2Late.ChangedKeys, err, resG2.ChangedKeys)
	}

	// 6. Never-activated superseded/failed gen between a populated gen-4 and empty gen-6 is skipped.
	t5 := t0.Add(5 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-3", t5)
	insertGen("gen-12876-4", "active", t5, &t5, nil)
	gen4Write := gateWrite("prod")
	gen4Write.ScopeID, gen4Write.GenerationID = scopeID, "gen-12876-4"
	if _, err := writer.WriteCICDRunCorrelations(ctx, gen4Write); err != nil {
		t.Fatalf("seed gen-4 rows: %v", err)
	}
	t6 := t0.Add(6 * time.Minute)
	t7 := t0.Add(7 * time.Minute)
	mustExec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, "gen-12876-4", t7)
	insertGen("gen-12876-5-unactivated", "superseded", t6, nil, &t7)
	insertGen("gen-12876-6", "active", t7, &t7, nil)
	resG6, err := writer.WriteCICDRunCorrelations(ctx, emptyWrite("gen-12876-6"))
	if err != nil || resG6.CompletionChanged == nil || !*resG6.CompletionChanged || resG6.ChangedKeys == nil || resG6.ChangedKeys.Unbounded {
		t.Fatalf("empty gen-6 skipping unactivated gen-5 = changed=%v keys=%+v err=%v, want bounded changed=true", resG6.CompletionChanged, resG6.ChangedKeys, err)
	}
}
