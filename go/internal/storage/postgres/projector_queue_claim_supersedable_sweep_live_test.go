// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	supersedableBranch1After = `      AND EXISTS (
          SELECT 1
          FROM scope_generations AS newer_generation
          WHERE newer_generation.scope_id = stale.scope_id
            AND (
                stale_generation.is_delta
                OR NOT newer_generation.is_delta
            )
            AND (newer_generation.ingested_at, newer_generation.generation_id) >
                (stale_generation.ingested_at, stale_generation.generation_id)
            AND EXISTS (
                SELECT 1
                FROM fact_work_items AS newer
                WHERE newer.stage = 'projector'
                  AND newer.scope_id = stale.scope_id
                  AND newer_generation.generation_id = newer.generation_id
                  AND newer.work_item_id <> stale.work_item_id
                  AND newer.status IN ('pending', 'retrying', 'claimed', 'running', 'succeeded', 'failed', 'dead_letter', 'superseded')
            )
      )`

	supersedableBranch1Before = `      AND EXISTS (
          SELECT 1
          FROM fact_work_items AS newer
          JOIN scope_generations AS newer_generation
            ON newer_generation.generation_id = newer.generation_id
          WHERE newer.stage = 'projector'
            AND newer.scope_id = stale.scope_id
            AND newer.work_item_id <> stale.work_item_id
            AND newer.status IN ('pending', 'retrying', 'claimed', 'running', 'succeeded', 'failed', 'dead_letter', 'superseded')
            AND (
                stale_generation.is_delta
                OR NOT newer_generation.is_delta
            )
            AND (
                newer_generation.ingested_at > stale_generation.ingested_at
                OR (
                    newer_generation.ingested_at = stale_generation.ingested_at
                    AND newer_generation.generation_id > stale_generation.generation_id
                )
            )
      )`
)

// supersedableSweepBeforeText derives a pre-#11941-Wave-50A reference query
// from the shipped claimProjectorWorkQuery by reversing only Branch 1's
// nested EXISTS SQL block (carrying HEAD's SQL comments unchanged, with
// Branch 1 SQL identical to BASE), so differential proofs cannot drift.
func supersedableSweepBeforeText(shipped string) (string, int) {
	count := strings.Count(shipped, supersedableBranch1After)
	return strings.ReplaceAll(shipped, supersedableBranch1After, supersedableBranch1Before), count
}

// TestProjectorQueueClaimSupersedableSweepShapeAndPrefixGuard pins the
// nested EXISTS shape of supersedable_projector_generations Branch 1, proves
// exact round-trip derivation of the pre-change reference query, preserves all
// seven SKIP LOCKED clauses, and guards the read-only differential prefixes.
func TestProjectorQueueClaimSupersedableSweepShapeAndPrefixGuard(t *testing.T) {
	t.Parallel()

	before, count := supersedableSweepBeforeText(claimProjectorWorkQuery)
	if count != 1 {
		t.Fatalf("supersedableSweepBeforeText matched %d sites, want 1", count)
	}
	if strings.Count(before, supersedableBranch1Before) != 1 {
		t.Fatalf("derived before query matched %d legacy Branch 1 blocks, want 1",
			strings.Count(before, supersedableBranch1Before))
	}
	roundTrip := strings.Replace(before, supersedableBranch1Before, supersedableBranch1After, 1)
	if roundTrip != claimProjectorWorkQuery {
		t.Fatal("forward round-trip did not reproduce claimProjectorWorkQuery byte-for-byte")
	}

	var sqlOnly strings.Builder
	for _, line := range strings.Split(claimProjectorWorkQuery, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			sqlOnly.WriteString(line)
			sqlOnly.WriteByte('\n')
		}
	}
	for clause, want := range map[string]int{"SKIP LOCKED": 7, "FOR UPDATE OF ": 1, "FOR NO KEY UPDATE OF ": 6} {
		if got := strings.Count(sqlOnly.String(), clause); got != want {
			t.Fatalf("non-comment %q count = %d, want %d", clause, got, want)
		}
	}

	for _, tc := range []struct {
		name  string
		query string
	}{
		{"shipped", claimProjectorWorkQuery},
		{"before", before},
	} {
		supBody, supSQL, ok := extractSupersedableGenerationsReadOnlySQL(tc.query)
		if !ok || !strings.Contains(tc.query, supBody) || !strings.Contains(supSQL, "SELECT work_item_id, generation_id FROM supersedable_projector_generations") {
			t.Fatalf("%s: failed to derive supersedable_projector_generations read-only query", tc.name)
		}
		poolPrefix, poolSQL, ok := extractCandidatePoolQuery(tc.query)
		if !ok || !strings.HasPrefix(tc.query, poolPrefix) || !strings.Contains(poolSQL, "FROM candidate_pool") {
			t.Fatalf("%s: failed to derive candidate_pool prefix", tc.name)
		}
	}
}

func seedSupersedableSweepEdgeFixture(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) {
	t.Helper()
	scopes := [][2]string{
		{"git-tie", "git"}, {"git-lex-cross", "git"}, {"git-active-claimed", "git"}, {"git-active-running", "git"},
		{"git-dd", "git"}, {"git-df", "git"}, {"git-fd", "git"}, {"git-ff", "git"},
		{"git-no-proj", "git"}, {"git-red-only", "git"}, {"git-term-succ", "git"}, {"git-term-fail", "git"},
		{"git-term-dl", "git"}, {"git-term-sup", "git"}, {"git-marked", "git"}, {"git-b2-sup", "git"},
		{"git-multi-work", "git"}, {"aws-ff", "aws"}, {"aws-fd", "aws"},
	}
	for _, sc := range scopes {
		seedSortedLockScope(t, db, sc[0], sc[1])
	}

	insertGen := func(scopeID, genID, status string, isDelta, marked bool, ingestedAt time.Time) {
		var markAt any
		if marked {
			markAt = ingestedAt
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, is_delta, projection_write_started_at
) VALUES ($1, $2, 'push', $3, $3, $4, $5, $6)`,
			genID, scopeID, ingestedAt, status, isDelta, markAt); err != nil {
			t.Fatalf("insert gen %s: %v", genID, err)
		}
	}
	insertWork := func(workID, scopeID, genID, stage, domain, status string, updatedAt time.Time, claimUntil *time.Time) {
		var owner any
		if claimUntil != nil {
			owner = "other-worker"
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, 1, $7, $8, $9, '{}'::jsonb, $9, $9)`,
			workID, scopeID, genID, stage, domain, status, owner, claimUntil, updatedAt); err != nil {
			t.Fatalf("insert work %s: %v", workID, err)
		}
	}

	t0, t1 := at.Add(-4*time.Hour), at.Add(-2*time.Hour)
	past := ptrTime(at.Add(-10 * time.Minute))
	future := ptrTime(at.Add(time.Hour))

	// 1. Same ingested_at tie-break on generation_id (a < b -> a superseded, b kept),
	// plus lexicographic cross case (later ingested_at with smaller generation_id)
	// and newer Branch 1 rows in claimed/running states.
	insertGen("git-tie", "gt-a", "pending", false, false, t1)
	insertWork("w-gt-a", "git-tie", "gt-a", "projector", "source_local", "pending", t0, nil)
	insertGen("git-tie", "gt-b", "pending", false, false, t1)
	insertWork("w-gt-b", "git-tie", "gt-b", "projector", "source_local", "pending", t1, nil)
	insertGen("git-lex-cross", "glex-z", "pending", false, false, t0)
	insertWork("w-glex-z", "git-lex-cross", "glex-z", "projector", "source_local", "pending", t0, nil)
	insertGen("git-lex-cross", "glex-a", "pending", false, false, t1)
	insertWork("w-glex-a", "git-lex-cross", "glex-a", "projector", "source_local", "pending", t1, nil)
	insertGen("git-active-claimed", "gac-1", "pending", false, false, t0)
	insertWork("w-gac-1", "git-active-claimed", "gac-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-active-claimed", "gac-2", "pending", false, false, t1)
	insertWork("w-gac-2", "git-active-claimed", "gac-2", "projector", "source_local", "claimed", t1, future)
	insertGen("git-active-running", "gar-1", "pending", false, false, t0)
	insertWork("w-gar-1", "git-active-running", "gar-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-active-running", "gar-2", "pending", false, false, t1)
	insertWork("w-gar-2", "git-active-running", "gar-2", "projector", "source_local", "running", t1, future)

	// 2. Delta behind newer delta -> superseded.
	insertGen("git-dd", "gdd-1", "pending", true, false, t0)
	insertWork("w-gdd-1", "git-dd", "gdd-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-dd", "gdd-2", "pending", true, false, t1)
	insertWork("w-gdd-2", "git-dd", "gdd-2", "projector", "source_local", "pending", t1, nil)

	// 3. Delta behind newer full -> superseded.
	insertGen("git-df", "gdf-1", "failed", true, false, t0)
	insertWork("w-gdf-1", "git-df", "gdf-1", "projector", "source_local", "dead_letter", t0, nil)
	insertGen("git-df", "gdf-2", "pending", false, false, t1)
	insertWork("w-gdf-2", "git-df", "gdf-2", "projector", "source_local", "pending", t1, nil)

	// 4. Full behind newer delta -> spared (#7473).
	insertGen("git-fd", "gfd-1", "pending", false, false, t0)
	insertWork("w-gfd-1", "git-fd", "gfd-1", "projector", "source_local", "retrying", t0, nil)
	insertGen("git-fd", "gfd-2", "pending", true, false, t1)
	insertWork("w-gfd-2", "git-fd", "gfd-2", "projector", "source_local", "pending", t1, nil)

	// 5. Full behind newer full -> superseded.
	insertGen("git-ff", "gff-1", "pending", false, false, t0)
	insertWork("w-gff-1", "git-ff", "gff-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-ff", "gff-2", "pending", false, false, t1)
	insertWork("w-gff-2", "git-ff", "gff-2", "projector", "source_local", "pending", t1, nil)

	// 6. Newer gen with NO projector work -> spared.
	insertGen("git-no-proj", "gnp-1", "pending", true, false, t0)
	insertWork("w-gnp-1", "git-no-proj", "gnp-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-no-proj", "gnp-2", "pending", false, false, t1)

	// 7. Newer gen with ONLY reducer work -> spared.
	insertGen("git-red-only", "gro-1", "pending", true, false, t0)
	insertWork("w-gro-1", "git-red-only", "gro-1", "projector", "source_local", "pending", t0, nil)
	insertGen("git-red-only", "gro-2", "pending", false, false, t1)
	insertWork("w-gro-2-red", "git-red-only", "gro-2", "reducer", "workload_identity", "pending", t1, nil)

	// 8. Newer gen with terminal projector work (succeeded, failed, dead_letter, superseded) -> superseded.
	for _, tc := range [][3]string{
		{"git-term-succ", "active", "succeeded"},
		{"git-term-fail", "failed", "failed"},
		{"git-term-dl", "failed", "dead_letter"},
		{"git-term-sup", "superseded", "superseded"},
	} {
		insertGen(tc[0], tc[0]+"-1", "pending", false, false, t0)
		insertWork("w-"+tc[0]+"-1", tc[0], tc[0]+"-1", "projector", "source_local", "pending", t0, nil)
		insertGen(tc[0], tc[0]+"-2", tc[1], false, false, t1)
		insertWork("w-"+tc[0]+"-2", tc[0], tc[0]+"-2", "projector", "source_local", tc[2], t1, nil)
	}

	// 9. Marked gen (projection_write_started_at IS NOT NULL) -> spared (#7469).
	insertGen("git-marked", "gm-1", "pending", false, true, t0)
	insertWork("w-gm-1", "git-marked", "gm-1", "projector", "source_local", "retrying", t0, nil)
	insertGen("git-marked", "gm-2", "pending", false, false, t1)
	insertWork("w-gm-2", "git-marked", "gm-2", "projector", "source_local", "pending", t1, nil)

	// 10. Branch 2 (already superseded gen): pending + expired claimed superseded; live lease + dead_letter untouched.
	insertGen("git-b2-sup", "gb2-1", "superseded", false, false, t0)
	insertWork("w-gb2-pend", "git-b2-sup", "gb2-1", "projector", "source_local", "pending", t0, nil)
	insertWork("w-gb2-exp", "git-b2-sup", "gb2-1", "projector", "source_local", "claimed", t0, past)
	insertWork("w-gb2-live", "git-b2-sup", "gb2-1", "projector", "source_local", "running", t1, future)
	insertWork("w-gb2-dl", "git-b2-sup", "gb2-1", "projector", "source_local", "dead_letter", t0, nil)

	// 11. Multiple projector work items on the same generation (must NOT supersede each other).
	insertGen("git-multi-work", "gmw-1", "pending", false, false, t0)
	insertWork("w-gmw-1a", "git-multi-work", "gmw-1", "projector", "source_local", "pending", t0, nil)
	insertWork("w-gmw-1b", "git-multi-work", "gmw-1", "projector", "source_local", "retrying", t0, nil)

	// 12. Non-git source scopes (aws) to verify $4='git' vs $4='' filtering.
	insertGen("aws-ff", "aff-1", "pending", false, false, t0)
	insertWork("w-aff-1", "aws-ff", "aff-1", "projector", "source_local", "failed", t0, nil)
	insertGen("aws-ff", "aff-2", "pending", false, false, t1)
	insertWork("w-aff-2", "aws-ff", "aff-2", "projector", "source_local", "pending", t1, nil)
	insertGen("aws-fd", "afd-1", "pending", false, false, t0)
	insertWork("w-afd-1", "aws-fd", "afd-1", "projector", "source_local", "pending", t0, nil)
	insertGen("aws-fd", "afd-2", "pending", true, false, t1)
	insertWork("w-afd-2", "aws-fd", "afd-2", "projector", "source_local", "pending", t1, nil)
}

// TestProjectorQueueClaimSupersedableSweepDifferentialLive proves EXCEPT ALL = 0/0
// between the shipped Wave 50A claim query and the derived pre-change query for
// supersedable_projector_generations, candidate_pool, and the claimed work_item_id
// across all freshness, delta/full, marker, terminal-newer, Branch 2, multi-work,
// and source-filter edge cases.
func TestProjectorQueueClaimSupersedableSweepDifferentialLive(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	ctx := context.Background()
	at := time.Date(2026, time.June, 28, 12, 0, 0, 0, time.UTC)
	seedSupersedableSweepEdgeFixture(t, ctx, database, at)

	before, count := supersedableSweepBeforeText(claimProjectorWorkQuery)
	if count != 1 {
		t.Fatalf("supersedableSweepBeforeText count = %d, want 1", count)
	}
	_, shippedSup, ok1 := extractSupersedableGenerationsReadOnlySQL(claimProjectorWorkQuery)
	_, beforeSup, ok2 := extractSupersedableGenerationsReadOnlySQL(before)
	_, shippedPool, ok3 := extractCandidatePoolQuery(claimProjectorWorkQuery)
	_, beforePool, ok4 := extractCandidatePoolQuery(before)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("failed to derive differential SQL: sup=%v/%v pool=%v/%v", ok1, ok2, ok3, ok4)
	}

	// Expected supersedable work_item_ids for $4='' (14 rows) and $4='git' (13 rows):
	// Branch 1 (git): w-gt-a, w-glex-z, w-gac-1, w-gar-1, w-gdd-1, w-gdf-1, w-gff-1,
	//   w-git-term-{succ,fail,dl,sup}-1 (11)
	// Branch 2 (git): w-gb2-pend, w-gb2-exp (2)
	// Branch 1 (aws): w-aff-1 (1)
	for _, tc := range []struct {
		source  string
		wantSup int
	}{
		{source: "", wantSup: 14},
		{source: "git", wantSup: 13},
	} {
		t.Run("source_"+tc.source, func(t *testing.T) {
			gotSup := assertSourceFilterExceptAllZero(t, ctx, database, "supersedable_sweep("+tc.source+")",
				shippedSup, beforeSup, at, "diff-owner", at.Add(time.Minute), tc.source)
			if gotSup != tc.wantSup {
				t.Fatalf("supersedable_projector_generations(%q) rows = %d, want %d", tc.source, gotSup, tc.wantSup)
			}

			shippedRows := runCandidatePoolInRollback(t, ctx, database, shippedPool, at, tc.source)
			beforeRows := runCandidatePoolInRollback(t, ctx, database, beforePool, at, tc.source)
			assertCandidatePoolExceptAllZero(t, ctx, database, "candidate_pool_sweep("+tc.source+")", shippedRows, beforeRows)
			if len(shippedRows) == 0 {
				t.Fatalf("candidate_pool(%q) returned 0 rows, want > 0", tc.source)
			}

			claimWorkItem := func(query string) string {
				tx, err := database.BeginTx(ctx, nil)
				if err != nil {
					t.Fatalf("begin claim tx: %v", err)
				}
				defer func() { _ = tx.Rollback() }()
				var workItemID string
				if err := tx.QueryRowContext(ctx, query, at, "diff-claimer", at.Add(time.Minute), tc.source).Scan(
					new(string), new(string), new(string), new(string), new(string), new(bool), new(string), new(string),
					new(string), new(int), new(int), new(int), new(int), new(time.Time), new(time.Time), new(string),
					new(string), new(string), new([]byte), &workItemID,
				); err != nil {
					t.Fatalf("claim query: %v", err)
				}
				return workItemID
			}
			gotClaimed := claimWorkItem(claimProjectorWorkQuery)
			wantClaimed := claimWorkItem(before)
			if gotClaimed != wantClaimed {
				t.Fatalf("claimed work_item_id(%q) = %q, want %q", tc.source, gotClaimed, wantClaimed)
			}
		})
	}

	// Intentional fail-safe tightening: a synthetic corrupt work row whose
	// scope_id disagrees with its generation's scope_id must not supersede a
	// stale row on another scope's evidence (no composite FK prevents this in DDL,
	// though all production writers keep scope_id aligned).
	t.Run("cross_scope_corrupt_witness_spared", func(t *testing.T) {
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin mismatch tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, visible_at, payload, created_at, updated_at
) VALUES ('w-corrupt-cross', 'git-no-proj', 'aff-2', 'projector', 'source_local', 'pending', 0, $1, '{}'::jsonb, $1, $1)`,
			at.Add(-time.Hour)); err != nil {
			t.Fatalf("insert corrupt witness: %v", err)
		}
		var shippedHit, beforeHit bool
		for _, check := range []struct {
			q   string
			dst *bool
		}{{shippedSup, &shippedHit}, {beforeSup, &beforeHit}} {
			if err := tx.QueryRowContext(ctx,
				`SELECT EXISTS (SELECT 1 FROM (`+check.q+`) s WHERE s.work_item_id = 'w-gnp-1')`,
				at, "diff-owner", at.Add(time.Minute), "git").Scan(check.dst); err != nil {
				t.Fatalf("query corrupt witness: %v", err)
			}
		}
		if shippedHit || !beforeHit {
			t.Fatalf("corrupt cross-scope witness: shipped=%v before=%v, want false/true (fail-safe spare)", shippedHit, beforeHit)
		}
	})
}

// TestProjectorQueueClaimSupersedableSweepPlanLive proves at scale (with
// historical succeeded projector rows) under both force_custom_plan and
// force_generic_plan (unscoped $4 and $4 = 'git') that supersedable_projector_generations
// Branch 1 probes scope_generations_scope_latest_lookup_idx for newer_generation
// and avoids sweeping historical succeeded fact_work_items rows per pending row.
func TestProjectorQueueClaimSupersedableSweepPlanLive(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	ctx := context.Background()
	at := time.Date(2026, time.June, 28, 12, 0, 0, 0, time.UTC)

	// 250 scopes x 60 historical succeeded rows = 15,000 terminal rows,
	// plus 250 latest pending rows and 10 older supersedable rows.
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		 SELECT 'sw-'||lpad(i::text,4,'0'), 'repository', CASE WHEN i % 2 = 0 THEN 'git' ELSE 'aws' END,
		        'sw-'||lpad(i::text,4,'0'), CASE WHEN i % 2 = 0 THEN 'git' ELSE 'aws' END,
		        'sw-'||lpad(i::text,4,'0'), TIMESTAMPTZ '2026-06-28 00:00:00Z', TIMESTAMPTZ '2026-06-28 00:00:00Z', 'active'
		 FROM generate_series(1, 250) i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 SELECT 'sw-'||lpad(s::text,4,'0')||'-t-'||lpad(g::text,3,'0'), 'sw-'||lpad(s::text,4,'0'), 'push',
		        TIMESTAMPTZ '2026-06-01 00:00:00Z' + (g || ' minutes')::interval,
		        TIMESTAMPTZ '2026-06-01 00:00:00Z' + (g || ' minutes')::interval, 'superseded'
		 FROM generate_series(1, 250) s, generate_series(1, 60) g`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		 SELECT 'projector_sw-'||lpad(s::text,4,'0')||'_t_'||lpad(g::text,3,'0'), 'sw-'||lpad(s::text,4,'0'),
		        'sw-'||lpad(s::text,4,'0')||'-t-'||lpad(g::text,3,'0'), 'projector', 'source_local', 'succeeded', 1,
		        TIMESTAMPTZ '2026-06-01 00:00:00Z' + (g || ' minutes')::interval, '{}'::jsonb,
		        TIMESTAMPTZ '2026-06-01 00:00:00Z' + (g || ' minutes')::interval,
		        TIMESTAMPTZ '2026-06-01 00:00:00Z' + (g || ' minutes')::interval
		 FROM generate_series(1, 250) s, generate_series(1, 60) g`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 SELECT 'sw-'||lpad(s::text,4,'0')||'-pend', 'sw-'||lpad(s::text,4,'0'), 'push',
		        TIMESTAMPTZ '2026-06-28 10:00:00Z' + (s || ' seconds')::interval,
		        TIMESTAMPTZ '2026-06-28 10:00:00Z' + (s || ' seconds')::interval, 'pending'
		 FROM generate_series(1, 250) s`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		 SELECT 'projector_sw-'||lpad(s::text,4,'0')||'_pend', 'sw-'||lpad(s::text,4,'0'),
		        'sw-'||lpad(s::text,4,'0')||'-pend', 'projector', 'source_local', 'pending', 0,
		        TIMESTAMPTZ '2026-06-28 10:00:00Z' + (s || ' seconds')::interval, '{}'::jsonb,
		        TIMESTAMPTZ '2026-06-28 10:00:00Z' + (s || ' seconds')::interval,
		        TIMESTAMPTZ '2026-06-28 10:00:00Z' + (s || ' seconds')::interval
		 FROM generate_series(1, 250) s`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 SELECT 'sw-'||lpad(s::text,4,'0')||'-old', 'sw-'||lpad(s::text,4,'0'), 'push',
		        TIMESTAMPTZ '2026-06-28 09:00:00Z' + (s || ' seconds')::interval,
		        TIMESTAMPTZ '2026-06-28 09:00:00Z' + (s || ' seconds')::interval, 'pending'
		 FROM generate_series(1, 10) s`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		 SELECT 'projector_sw-'||lpad(s::text,4,'0')||'_old', 'sw-'||lpad(s::text,4,'0'),
		        'sw-'||lpad(s::text,4,'0')||'-old', 'projector', 'source_local', 'pending', 0,
		        TIMESTAMPTZ '2026-06-28 09:00:00Z' + (s || ' seconds')::interval, '{}'::jsonb,
		        TIMESTAMPTZ '2026-06-28 09:00:00Z' + (s || ' seconds')::interval,
		        TIMESTAMPTZ '2026-06-28 09:00:00Z' + (s || ' seconds')::interval
		 FROM generate_series(1, 10) s`,
		`VACUUM ANALYZE fact_work_items`,
		`VACUUM ANALYZE scope_generations`,
		`ANALYZE ingestion_scopes`,
		`ANALYZE projector_scope_claim_fences`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sweep plan fixture: %v", err)
		}
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, source := range []string{"", "git"} {
			name := fmt.Sprintf("%s_src_%s", mode, source)
			t.Run(name, func(t *testing.T) {
				plan, text := explainPreparedClaimPlan(t, ctx, database, mode, "sweep_plan_"+mode, claimProjectorWorkQuery, at, source)
				if plan.ActualRows != 1 {
					t.Fatalf("%s claimed %.0f rows, want 1", name, plan.ActualRows)
				}
				var sawLatestIdx, sawHistoricalWorkSweep bool
				var newerWorkRows, newerGenRows float64
				var workSeqScans int
				walkSourceFilterPlan(plan, func(n sourceFilterPlanNode) {
					if n.RelationName == "fact_work_items" && n.NodeType == "Seq Scan" && n.ActualLoops > 0 {
						workSeqScans++
					}
					if n.SubplanName != "CTE supersedable_projector_generations" {
						return
					}
					walkSourceFilterPlan(n, func(sub sourceFilterPlanNode) {
						scanned := (sub.ActualRows + sub.RowsRemovedByFilter + sub.RowsRemovedByIndexRecheck) * sub.ActualLoops
						if sub.Alias == "newer_generation" && sub.IndexName == "scope_generations_scope_latest_lookup_idx" && sub.ActualLoops > 0 {
							sawLatestIdx = true
							newerGenRows += scanned
						}
						if sub.Alias == "newer" && sub.RelationName == "fact_work_items" {
							newerWorkRows += scanned
							if sub.IndexName == "fact_work_items_scope_generation_idx" && scanned > 50 {
								sawHistoricalWorkSweep = true
							}
						}
					})
				})
				t.Logf("%s: sawLatestIdx=%v sawHistoricalWorkSweep=%v newerGenRows=%.0f newerWorkRows=%.0f workSeqScans=%d rootHits=%d",
					name, sawLatestIdx, sawHistoricalWorkSweep, newerGenRows, newerWorkRows, workSeqScans, plan.SharedHitBlocks)
				if workSeqScans != 0 {
					t.Errorf("%s executed %d Seq Scan(s) on fact_work_items, want 0\n%s", name, workSeqScans, text)
				}
				if !sawLatestIdx || newerGenRows <= 0 || newerGenRows > 50 {
					t.Errorf("%s did not execute scope_generations_scope_latest_lookup_idx with bounded rows (sawLatestIdx=%v newerGenRows=%.0f)\n%s",
						name, sawLatestIdx, newerGenRows, text)
				}
				if sawHistoricalWorkSweep || newerWorkRows > 50 {
					t.Errorf("%s swept %.0f historical fact_work_items rows in Branch 1 (threshold <= 50)\n%s", name, newerWorkRows, text)
				}
			})
		}
	}
}
