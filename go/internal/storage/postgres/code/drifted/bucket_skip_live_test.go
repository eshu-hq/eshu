// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drifted

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7228 overfull-band-bucket skip proof, enrolled in the live-postgres-readiness runner on ESHU_DRIFTED_BUCKET_SKIP_PROOF_DSN: a 307-member bucket nominates no pairs while the same repo's small-bucket pairs are unchanged, with skipped-bucket/max-bucket/pairs-considered stats. Local run passed in 1.3s on postgres:18 on 2026-10-08; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_DRIFTED_BUCKET_SKIP_PROOF_DISPOSABLE ESHU_DRIFTED_BUCKET_SKIP_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// openDriftedBucketSkipLiveDB opens a disposable database for the #7228
// bucket-skip proof. Enrolled in the live-postgres-readiness runner, which
// sets ESHU_DRIFTED_BUCKET_SKIP_PROOF_DSN (administrative database) and
// ESHU_DRIFTED_BUCKET_SKIP_PROOF_DISPOSABLE=1; without a DSN it skips. Run
// it locally with, for example:
//
//	ESHU_DRIFTED_BUCKET_SKIP_PROOF_DSN=postgres://eshu:eshu@127.0.0.1:<port>/postgres?sslmode=disable \
//	ESHU_DRIFTED_BUCKET_SKIP_PROOF_DISPOSABLE=1 \
//	go test ./internal/storage/postgres/code/drifted -run TestDriftedPathologicalBucketSkippedLive -count=1
//
// The schema is the same hand-picked drifted set as the scheduled findings
// proof (applyDriftedLiveSchema), not a copy of it.
func openDriftedBucketSkipLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_DRIFTED_BUCKET_SKIP_PROOF_DSN"),
		os.Getenv("ESHU_DRIFTED_BUCKET_SKIP_PROOF_DISPOSABLE"),
		3*time.Minute,
	)
	applyDriftedLiveSchema(t, ctx, db)
	return ctx, db
}

// seedDriftedEvidenceLiveRepo seeds one repo with a pathological band
// bucket (every patho entity shares one band-0 hash) plus a small normal
// bucket shared by exactly the norm entities. All rows pass the token
// floor and shingle gates with distinct equality hashes, so every pair
// the nomination emits is a genuine drift candidate.
func seedDriftedEvidenceLiveRepo(
	t *testing.T, ctx context.Context, db *sql.DB, repoID string, patho, norm int,
) (pathoIDs map[string]bool) {
	t.Helper()

	pathoIDs = map[string]bool{}
	seedEntity := func(entityID string) {
		t.Helper()
		shingles := fingerprint.EncodeShingles([]uint64{uint64(len(entityID)), 7, 9})
		if _, err := db.ExecContext(ctx, `
INSERT INTO code_function_fingerprint (entity_id, repo_id, fp_exact, fp_renamed, sketch, token_count, indexed_at, shingles)
VALUES ($1, $2, $3, $4, NULL, 100, now(), $5)`,
			entityID, repoID, "exact-"+entityID, "renamed-"+entityID, shingles); err != nil {
			t.Fatalf("seed fingerprint %s: %v", entityID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, language, source_cache, indexed_at)
VALUES ($1, $2, 'f.go', 'Function', $1, 1, 10, 'go', 'x', now())`, entityID, repoID); err != nil {
			t.Fatalf("seed content entity %s: %v", entityID, err)
		}
	}
	for i := 0; i < patho; i++ {
		id := fmt.Sprintf("%s:patho%d", repoID, i)
		seedEntity(id)
		pathoIDs[id] = true
		if _, err := db.ExecContext(ctx, `
INSERT INTO code_fingerprint_band (repo_id, band_no, band_hash, entity_id)
VALUES ($1, 0, 'pathobucket', $2)`, repoID, id); err != nil {
			t.Fatalf("seed patho band %s: %v", id, err)
		}
	}
	for i := 0; i < norm; i++ {
		id := fmt.Sprintf("%s:norm%d", repoID, i)
		seedEntity(id)
		if _, err := db.ExecContext(ctx, `
INSERT INTO code_fingerprint_band (repo_id, band_no, band_hash, entity_id)
VALUES ($1, 1, 'normbucket', $2)`, repoID, id); err != nil {
			t.Fatalf("seed norm band %s: %v", id, err)
		}
	}
	// norm0 and norm1 also sit in the pathological bucket: their pair
	// shares two bands under the old nomination but only the normal one
	// once the bucket is skipped, pinning the corrected shared count.
	for _, id := range []string{repoID + ":norm0", repoID + ":norm1"} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO code_fingerprint_band (repo_id, band_no, band_hash, entity_id)
VALUES ($1, 0, 'pathobucket', $2)`, repoID, id); err != nil {
			t.Fatalf("seed shared patho band %s: %v", id, err)
		}
	}
	return pathoIDs
}

// TestDriftedPathologicalBucketSkippedLive is the #7228 regression: a
// band bucket bigger than the per-entity budget nominates no pairs, so a
// pathological bucket cannot make the nomination quadratic, while the
// small-bucket pairs for the same repo are unchanged.
func TestDriftedPathologicalBucketSkippedLive(t *testing.T) {
	ctx, db := openDriftedBucketSkipLiveDB(t)

	const repoID = "repo-patho"
	const pathoSize = 307
	pathoIDs := seedDriftedEvidenceLiveRepo(t, ctx, db, repoID, pathoSize, 3)

	loader := PostgresCodeDriftedEvidenceLoader{DB: pgshared.SQLDB{DB: db}}
	page, err := loader.LoadCandidates(ctx, repoID)
	if err != nil {
		t.Fatalf("LoadCandidates() error = %v, want nil", err)
	}
	for _, pair := range page.Pairs {
		if pathoIDs[pair.A.EntityID] && pathoIDs[pair.B.EntityID] {
			t.Fatalf("pathological-bucket pair %s/%s nominated, want none (bucket size %d over budget)",
				pair.A.EntityID, pair.B.EntityID, pathoSize)
		}
	}
	normal := 0
	for _, pair := range page.Pairs {
		if !pathoIDs[pair.A.EntityID] && !pathoIDs[pair.B.EntityID] {
			normal++
		}
	}
	if normal != 3 {
		t.Fatalf("normal-bucket pairs = %d, want 3 (C(3,2) unchanged)", normal)
	}
	if page.Stats.SkippedBuckets != 1 || page.Stats.MaxBucketSize != pathoSize+2 {
		t.Fatalf("bucket stats = %+v, want skipped 1, max %d", page.Stats, pathoSize+2)
	}
	if page.Stats.PairsConsidered != 3 {
		t.Fatalf("pairs considered = %d, want 3 (only the normal bucket nominates)", page.Stats.PairsConsidered)
	}
	shared := -1
	for _, pair := range page.Pairs {
		a, b := pair.A.EntityID, pair.B.EntityID
		if (a == repoID+":norm0" && b == repoID+":norm1") ||
			(a == repoID+":norm1" && b == repoID+":norm0") {
			shared = pair.SharedBands
		}
	}
	if shared != 1 {
		t.Fatalf("norm0/norm1 shared bands = %d, want 1 (skipped bucket contributes no evidence)", shared)
	}
}
