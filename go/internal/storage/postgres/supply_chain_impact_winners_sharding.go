// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// SupplyChainImpactWinnersShardCount is the sharded worker count for the
// supply-chain impact canonical winners maintainer (#11940).
const SupplyChainImpactWinnersShardCount = 16

// SupplyChainImpactWinnersShardID deterministically maps one canonical winners
// five-tuple identifier (package_id, repository_id, subject_digest, c0,
// advisory_id) to a shard in [0, 15]. The encoding (UTF-8 byte-length-prefixed
// fields joined by '|', SHA-256 first byte masked to 0x0f) matches the
// immutable SQL function eshu_supply_chain_impact_winners_shard (migration 383)
// bit for bit across all inputs.
func SupplyChainImpactWinnersShardID(pkg, repo, digest, c0, advisory string) int16 {
	var b strings.Builder
	b.Grow(len(pkg) + len(repo) + len(digest) + len(c0) + len(advisory) + 64)
	_, _ = fmt.Fprintf(&b, "%d:%s|%d:%s|%d:%s|%d:%s|%d:%s",
		len(pkg), pkg,
		len(repo), repo,
		len(digest), digest,
		len(c0), c0,
		len(advisory), advisory,
	)
	sum := sha256.Sum256([]byte(b.String()))
	return int16(sum[0] & 0x0f)
}

// selectWinnersGlobalWatermarkSQL computes the global read watermark across all
// active shards (0..MAX(shard_count)-1). It returns one row with
// MIN(materialized_at) only when every expected shard row is present; if the
// table is empty or any active shard is missing, it returns zero rows so
// readers fail safe (#11940).
const selectWinnersGlobalWatermarkSQL = `
WITH target AS (
    SELECT MAX(shard_count) AS k
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1
)
SELECT MIN(m.materialized_at)
FROM supply_chain_impact_winners_materialization AS m
CROSS JOIN target AS t
WHERE m.singleton = 1
  AND t.k IS NOT NULL
  AND m.shard_id >= 0
  AND m.shard_id < t.k
GROUP BY t.k
HAVING COUNT(*) = t.k
`

// selectWinnersShardWatermarkSQL reads the committed watermark of a single
// shard row ($1 is shard_id).
const selectWinnersShardWatermarkSQL = `
SELECT materialized_at
FROM supply_chain_impact_winners_materialization
WHERE singleton = 1 AND shard_id = $1::smallint
`

// tryClaimSupplyChainImpactWinnersShardSQL claims the shared global resweep
// lock (compatible across all 16 concurrent shards, mutually exclusive with the
// exclusive lock held by full sweeps, K=1 ticks, and audits) together with the
// exclusive per-shard advisory lock for $1 (#11940).
const tryClaimSupplyChainImpactWinnersShardSQL = `
SELECT CASE
    WHEN pg_try_advisory_xact_lock_shared(hashtext('supply_chain_impact_winners'), hashtext('resweep'))
    THEN pg_try_advisory_xact_lock(hashtext('winners_shard'), $1::integer)
    ELSE false
END
`

// tryClaimSupplyChainImpactWinnersScopeFanoutSQL serializes scope-mark fan-out
// from dirty_staging into dirty_log across shards while staying mutually
// exclusive with exclusive full sweeps (#11940).
const tryClaimSupplyChainImpactWinnersScopeFanoutSQL = `
SELECT CASE
    WHEN pg_try_advisory_xact_lock_shared(hashtext('supply_chain_impact_winners'), hashtext('resweep'))
    THEN pg_try_advisory_xact_lock(hashtext('winners_shard'), -1)
    ELSE false
END
`

// hasWinnersStagingScopeMarksSQL probes the partial scope staging index
// (migration 387) with an Index Only Scan so steady-state shard ticks skip the
// fan-out transaction in ~0.02 ms when no scope marks are staged.
const hasWinnersStagingScopeMarksSQL = `
SELECT EXISTS (SELECT 1 FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'scope')
`

// selectWinnersStagingScopeBoundSQL reads the bounded seq window for pending
// staged scope marks ($1 is maxRows).
const selectWinnersStagingScopeBoundSQL = `
SELECT count(*), COALESCE(min(seq), 0), COALESCE(max(seq) FILTER (WHERE n <= $1), 0)
FROM (SELECT seq, row_number() OVER (ORDER BY seq) AS n
      FROM supply_chain_impact_winners_dirty_staging
      WHERE kind = 'scope'
      ORDER BY seq LIMIT $1 + 1) AS head
`

// fanOutWinnersStagingScopeSQL atomically folds staged scope marks in seq range
// [$1, $2] into supply_chain_impact_winners_dirty_log across all shards
// 0..($3-1) in global (shard_id, scope_id, generation_id) lock order and
// deletes the folded staging rows in the same statement (#11940).
const fanOutWinnersStagingScopeSQL = `
WITH staged AS (
    SELECT scope_id, generation_id,
           count(*)::bigint AS marks, min(captured_at) AS first_mark,
           (array_agg(source ORDER BY seq))[1] AS first_source,
           array_agg(seq) AS seqs
    FROM supply_chain_impact_winners_dirty_staging
    WHERE kind = 'scope' AND seq >= $1 AND seq <= $2
    GROUP BY scope_id, generation_id
),
fanned AS (
    SELECT gs.shard_id::smallint AS shard_id, s.first_source, s.scope_id, s.generation_id, s.first_mark, s.marks
    FROM staged AS s
    CROSS JOIN generate_series(0, $3::integer - 1) AS gs(shard_id)
),
merged AS (
    INSERT INTO supply_chain_impact_winners_dirty_log
        (shard_id, kind, source, scope_id, generation_id, captured_at, dirty_version)
    SELECT shard_id, 'scope', first_source, scope_id, generation_id, first_mark, marks
    FROM fanned
    ORDER BY shard_id, scope_id, generation_id
    ON CONFLICT (shard_id, scope_id, generation_id) WHERE kind = 'scope'
    DO UPDATE SET
        dirty_version = supply_chain_impact_winners_dirty_log.dirty_version + EXCLUDED.dirty_version,
        captured_at = LEAST(supply_chain_impact_winners_dirty_log.captured_at, EXCLUDED.captured_at)
    RETURNING 1
),
deleted AS (
    DELETE FROM supply_chain_impact_winners_dirty_staging AS s
    USING (SELECT unnest(seqs) AS seq FROM staged) AS u
    WHERE s.kind = 'scope' AND s.seq = u.seq AND s.seq >= $1 AND s.seq <= $2
    RETURNING 1
)
SELECT (SELECT count(*) FROM staged), (SELECT count(*) FROM deleted)
`

// selectWinnersStagingShardFactBoundSQL reads the bounded seq window for one
// shard's staged fact marks ($1 is shard_id, $2 is maxRows), served by
// supply_chain_impact_winners_dirty_staging_shard_seq_idx (migration 385).
const selectWinnersStagingShardFactBoundSQL = `
SELECT count(*), COALESCE(min(seq), 0), COALESCE(max(seq) FILTER (WHERE n <= $2), 0)
FROM (SELECT seq, row_number() OVER (ORDER BY seq) AS n
      FROM supply_chain_impact_winners_dirty_staging
      WHERE kind = 'fact' AND shard_id = $1::smallint
      ORDER BY seq LIMIT $2 + 1) AS head
`

// collapseWinnersStagingShardFactSelectSQL is the read-only grouping arm for
// per-shard fact staging collapse ($1 shard_id, $2 lo, $3 bound).
const collapseWinnersStagingShardFactSelectSQL = `
SELECT package_id, repository_id, subject_digest, c0, advisory_id,
       count(*)::bigint AS marks, min(captured_at) AS first_mark,
       (array_agg(source ORDER BY seq))[1] AS first_source,
       array_agg(seq) AS seqs
FROM supply_chain_impact_winners_dirty_staging
WHERE kind = 'fact' AND shard_id = $1::smallint AND seq >= $2 AND seq <= $3
GROUP BY package_id, repository_id, subject_digest, c0, advisory_id
`

// collapseWinnersStagingShardFactSQL folds one shard's staged fact marks in
// [$2, $3] into supply_chain_impact_winners_dirty_log and deletes those exact
// staging rows (#11940).
var collapseWinnersStagingShardFactSQL = `
WITH staged AS (` + collapseWinnersStagingShardFactSelectSQL + `),
merged AS (
    INSERT INTO supply_chain_impact_winners_dirty_log
        (shard_id, kind, source, package_id, repository_id, subject_digest, c0, advisory_id, captured_at, dirty_version)
    SELECT eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id),
           'fact', first_source, package_id, repository_id, subject_digest, c0, advisory_id, first_mark, marks
    FROM staged
    ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
    ON CONFLICT (package_id, repository_id, subject_digest, c0, advisory_id) WHERE kind = 'fact'
    DO UPDATE SET
        dirty_version = supply_chain_impact_winners_dirty_log.dirty_version + EXCLUDED.dirty_version,
        shard_id = EXCLUDED.shard_id,
        captured_at = LEAST(supply_chain_impact_winners_dirty_log.captured_at, EXCLUDED.captured_at)
    RETURNING 1
),
deleted AS (
    DELETE FROM supply_chain_impact_winners_dirty_staging AS s
    USING (SELECT unnest(seqs) AS seq FROM staged) AS u
    WHERE s.kind = 'fact' AND s.shard_id = $1::smallint AND s.seq = u.seq AND s.seq >= $2 AND s.seq <= $3
    RETURNING 1
)
SELECT (SELECT count(*) FROM staged), (SELECT count(*) FROM deleted)
`

// admitWinnersKeyedWindowShardSQL copies the oldest $2 dirty-log rows of shard
// $1 into winners_keyed_consumed, served by
// supply_chain_impact_winners_dirty_log_shard_captured_seq_idx (migration 388).
const admitWinnersKeyedWindowShardSQL = `
INSERT INTO ` + winnersKeyedConsumedTable + `
SELECT seq, kind, source, package_id, repository_id, subject_digest, c0, advisory_id, scope_id, generation_id, captured_at, dirty_version
FROM supply_chain_impact_winners_dirty_log
WHERE shard_id = $1::smallint
ORDER BY captured_at, seq
LIMIT $2
`

// insertWinnersKeyedScopePairIdentsShardSQL expands one scope pair ($1 scope_id,
// $2 generation_id) restricted strictly to shard $3 so each shard touches only
// its own disjoint 5-tuple partition of canonical winners (#11940).
const insertWinnersKeyedScopePairIdentsShardSQL = `
INSERT INTO ` + winnersKeyedScopeIdentsTable + `
SELECT fact.scope_id, fact.generation_id,
       fact.package_id, fact.repository_id, fact.subject_digest,
       COALESCE(NULLIF(fact.cve_id, ''), NULLIF(fact.advisory_id, ''), ''),
       fact.advisory_id
FROM ` + winnersSupportsTable + ` AS fact
WHERE fact.scope_id = $1 AND fact.generation_id = $2
  AND eshu_supply_chain_impact_winners_shard(
      fact.package_id, fact.repository_id, fact.subject_digest,
      COALESCE(NULLIF(fact.cve_id, ''), NULLIF(fact.advisory_id, ''), ''),
      fact.advisory_id
  ) = $3::smallint
`

// winnersDirtyTallyShardedCTEs records drained NVD/GHSA inflow without
// cross-shard deadlocks (ORDER BY 1 on bucket upsert, SKIP LOCKED on prune)
// and counts each fanned-out scope activation once (shard_id = 0).
const winnersDirtyTallyShardedCTEs = `,
tallied AS (
    INSERT INTO supply_chain_impact_winners_dirty_tally AS t (bucket, nvd_proxy_rows, nvd_scope_rows, ghsa_proxy_rows)
    SELECT date_trunc('minute', captured_at),
           COALESCE(sum(dirty_version) FILTER (WHERE ` + winnersNVDProxyRowPredicate + `), 0)::bigint,
           COALESCE(sum(dirty_version) FILTER (WHERE shard_id = 0 AND ` + winnersNVDScopeRowPredicate + `), 0)::bigint,
           COALESCE(sum(dirty_version) FILTER (WHERE ` + winnersGHSAProxyRowPredicate + `), 0)::bigint
    FROM deleted
    WHERE captured_at > clock_timestamp() - interval '2 hours'
      AND ((` + winnersNVDProxyRowPredicate + `) OR (shard_id = 0 AND ` + winnersNVDScopeRowPredicate + `) OR (` + winnersGHSAProxyRowPredicate + `))
    GROUP BY 1
    ORDER BY 1
    ON CONFLICT (bucket) DO UPDATE
    SET nvd_proxy_rows = t.nvd_proxy_rows + EXCLUDED.nvd_proxy_rows,
        nvd_scope_rows = t.nvd_scope_rows + EXCLUDED.nvd_scope_rows,
        ghsa_proxy_rows = t.ghsa_proxy_rows + EXCLUDED.ghsa_proxy_rows
),
pruned AS (
    DELETE FROM supply_chain_impact_winners_dirty_tally
    WHERE bucket IN (
        SELECT bucket FROM supply_chain_impact_winners_dirty_tally
        WHERE bucket < clock_timestamp() - interval '3 hours'
        ORDER BY bucket
        FOR UPDATE SKIP LOCKED
    )
)
`

// deleteWinnersKeyedAppliedDirtyShardSQL lock-then-deletes only the applied
// admitted rows belonging to shard $1, ordered by global lock order so it
// cannot deadlock with concurrent scope fan-out (#11940).
var deleteWinnersKeyedAppliedDirtyShardSQL = `
WITH locked AS (
    SELECT d.seq AS seq
    FROM supply_chain_impact_winners_dirty_log AS d
    JOIN ` + winnersKeyedConsumedTable + ` AS c ON c.seq = d.seq
    WHERE d.shard_id = $1::smallint
      AND d.dirty_version = c.dirty_version
      AND ` + winnersKeyedAppliedPredicate("c") + `
    ORDER BY d.shard_id, ` + winnersDirtyKeyOrderClause("c") + `
    FOR UPDATE OF d
),
deleted AS (
    DELETE FROM supply_chain_impact_winners_dirty_log AS d
    USING locked AS l
    WHERE d.seq = l.seq
    RETURNING d.shard_id, d.source, d.dirty_version, d.kind, d.captured_at, d.advisory_id, d.scope_id
)` + winnersDirtyTallyShardedCTEs + `
SELECT source, sum(dirty_version)::bigint FROM deleted WHERE kind = 'fact' OR shard_id = 0 GROUP BY source
`

// selectWinnersShardResidualSQL reads shard $1's dirty_log residual, shard
// $1's staged fact residual (bounded by $2), and any un-fanned staged scope
// marks in ONE single MVCC snapshot so a concurrent scope fan-out commit can
// never slip between log and staging reads (#11940).
const selectWinnersShardResidualSQL = `
WITH log_res AS (
    SELECT count(*) AS c, min(captured_at) AS m
    FROM supply_chain_impact_winners_dirty_log
    WHERE shard_id = $1::smallint
),
fact_head AS (
    SELECT seq
    FROM supply_chain_impact_winners_dirty_staging
    WHERE kind = 'fact' AND shard_id = $1::smallint
    ORDER BY seq LIMIT $2 + 1
),
scope_res AS (
    SELECT count(*) AS c, min(captured_at) AS m
    FROM supply_chain_impact_winners_dirty_staging
    WHERE kind = 'scope'
)
SELECT log_res.c, log_res.m,
       (SELECT count(*) FROM fact_head),
       (SELECT min(seq) FROM fact_head),
       (SELECT max(seq) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND shard_id = $1::smallint),
       (SELECT min(captured_at) FROM supply_chain_impact_winners_dirty_staging WHERE kind = 'fact' AND shard_id = $1::smallint),
       scope_res.c, scope_res.m
FROM log_res, scope_res
`

// collapseWinnersStagingScopeShardedSQL folds staged scope marks in [$1, $2]
// into dirty_log across all shards 0..($3-1) for sharded full-sweep steps so
// mid-sweep scope activations reach every shard (#11940).
var collapseWinnersStagingScopeShardedSQL = `
WITH staged AS (` + collapseWinnersStagingScopeSelectSQL + `),
fanned AS (
    SELECT gs.shard_id::smallint AS shard_id, s.first_source, s.scope_id, s.generation_id, s.first_mark, s.marks
    FROM staged AS s
    CROSS JOIN generate_series(0, $3::integer - 1) AS gs(shard_id)
),
merged AS (
    INSERT INTO supply_chain_impact_winners_dirty_log
        (shard_id, kind, source, scope_id, generation_id, captured_at, dirty_version)
    SELECT shard_id, 'scope', first_source, scope_id, generation_id, first_mark, marks
    FROM fanned
    ORDER BY shard_id, scope_id, generation_id
    ON CONFLICT (shard_id, scope_id, generation_id) WHERE kind = 'scope'
    DO UPDATE SET
        dirty_version = supply_chain_impact_winners_dirty_log.dirty_version + EXCLUDED.dirty_version,
        captured_at = LEAST(supply_chain_impact_winners_dirty_log.captured_at, EXCLUDED.captured_at)
    RETURNING 1
),
deleted AS (
    DELETE FROM supply_chain_impact_winners_dirty_staging AS s
    USING (SELECT unnest(seqs) AS seq FROM staged) AS u
    WHERE s.seq = u.seq AND s.seq >= $1 AND s.seq <= $2
    RETURNING 1
)
SELECT (SELECT count(*) FROM staged), (SELECT count(*) FROM deleted)
`

// needsWinnersShardCutoverSQL probes in ~0.01 ms whether a K=1 -> K=16 cutover
// reconciliation is required before sharded ticks run (#11940). In steady-state
// K=16 shard 0 carries shard_count = 16, short-circuiting both branches on a
// single PK lookup.
const needsWinnersShardCutoverSQL = `
SELECT EXISTS (
    SELECT 1 FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1 AND shard_id = 0 AND shard_count < $1::smallint
) OR (
    NOT EXISTS (SELECT 1 FROM supply_chain_impact_winners_materialization WHERE singleton = 1)
    AND (
        EXISTS (
            SELECT 1 FROM supply_chain_impact_winners_dirty_log AS d
            WHERE d.kind = 'scope' AND d.shard_id = 0
              AND NOT EXISTS (
                  SELECT 1 FROM supply_chain_impact_winners_dirty_log AS d2
                  WHERE d2.kind = 'scope' AND d2.scope_id = d.scope_id AND d2.generation_id = d.generation_id AND d2.shard_id > 0
              )
        )
        OR EXISTS (
            SELECT 1 FROM supply_chain_impact_winners_dirty_log
            WHERE kind = 'fact' AND shard_id = 0
              AND shard_id <> eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
        )
        OR EXISTS (
            SELECT 1 FROM supply_chain_impact_winners_dirty_staging
            WHERE kind = 'fact' AND shard_id = 0
              AND shard_id <> eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
        )
    )
)
`

const cloneWinnersShardWatermarkCutoverSQL = `
WITH base AS (
    SELECT materialized_at, contract_version, contract_hash
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1 AND shard_id = 0 AND shard_count < $1::smallint
)
INSERT INTO supply_chain_impact_winners_materialization
    (singleton, shard_id, shard_count, materialized_at, contract_version, contract_hash)
SELECT 1, gs.shard_id::smallint, $1::smallint, base.materialized_at, base.contract_version, base.contract_hash
FROM base
CROSS JOIN generate_series(0, $1::integer - 1) AS gs(shard_id)
ON CONFLICT (singleton, shard_id) DO UPDATE SET
    shard_count = EXCLUDED.shard_count,
    materialized_at = GREATEST(supply_chain_impact_winners_materialization.materialized_at, EXCLUDED.materialized_at),
    contract_version = COALESCE(supply_chain_impact_winners_materialization.contract_version, EXCLUDED.contract_version),
    contract_hash = COALESCE(supply_chain_impact_winners_materialization.contract_hash, EXCLUDED.contract_hash)
`

const fanOutWinnersDirtyLogScopeCutoverSQL = `
INSERT INTO supply_chain_impact_winners_dirty_log
    (shard_id, kind, source, scope_id, generation_id, captured_at, dirty_version)
SELECT gs.shard_id::smallint, 'scope', d.source, d.scope_id, d.generation_id, d.captured_at, d.dirty_version
FROM supply_chain_impact_winners_dirty_log AS d
CROSS JOIN generate_series(1, $1::integer - 1) AS gs(shard_id)
WHERE d.kind = 'scope' AND d.shard_id = 0
ORDER BY gs.shard_id, d.scope_id, d.generation_id
ON CONFLICT (shard_id, scope_id, generation_id) WHERE kind = 'scope'
DO UPDATE SET
    dirty_version = GREATEST(supply_chain_impact_winners_dirty_log.dirty_version, EXCLUDED.dirty_version),
    captured_at = LEAST(supply_chain_impact_winners_dirty_log.captured_at, EXCLUDED.captured_at)
`

const rehashWinnersDirtyStagingFactCutoverSQL = `
UPDATE supply_chain_impact_winners_dirty_staging
SET shard_id = eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
WHERE kind = 'fact'
  AND shard_id <> eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
`

const rehashWinnersDirtyLogFactCutoverSQL = `
UPDATE supply_chain_impact_winners_dirty_log
SET shard_id = eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
WHERE kind = 'fact'
  AND shard_id <> eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
`

func claimSupplyChainImpactWinnersShard(ctx context.Context, tx db.Transaction, shardID int) (bool, error) {
	return queryWinnersAdvisoryClaim(ctx, tx, tryClaimSupplyChainImpactWinnersShardSQL, "claim supply chain impact winners shard resweep", shardID)
}

func claimSupplyChainImpactWinnersScopeFanout(ctx context.Context, tx db.Transaction) (bool, error) {
	return queryWinnersAdvisoryClaim(ctx, tx, tryClaimSupplyChainImpactWinnersScopeFanoutSQL, "claim supply chain impact winners scope fanout")
}

func queryWinnersAdvisoryClaim(ctx context.Context, tx db.Transaction, query, what string, args ...any) (bool, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var claimed bool
	if rows.Next() {
		if err := rows.Scan(&claimed); err != nil {
			return false, fmt.Errorf("scan %s: %w", what, err)
		}
	} else if err := rows.Err(); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	} else {
		return false, fmt.Errorf("%s: statement returned no row", what)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return claimed, nil
}

func readWinnersShardResidual(ctx context.Context, q db.Queryer, shardID int) (int64, sql.NullTime, bool, error) {
	var logCount, walked, scopeCount int64
	var lo, hi sql.NullInt64
	var logMin, factMin, scopeMin sql.NullTime
	if err := scanWinnersStagingRow(ctx, q, selectWinnersShardResidualSQL, "read winners shard residual",
		[]any{shardID, int64(winnersStagingExactCountCap)},
		&logCount, &logMin, &walked, &lo, &hi, &factMin, &scopeCount, &scopeMin); err != nil {
		return 0, sql.NullTime{}, false, err
	}
	factCount, upperBound := winnersStagingDepth(walked, lo, hi)
	remaining, oldest := stagingUnionRemaining(logCount, logMin, winnersStagingResidual{count: factCount, oldest: factMin})
	remaining, oldest = stagingUnionRemaining(remaining, oldest, winnersStagingResidual{count: scopeCount, oldest: scopeMin})
	return remaining, oldest, upperBound, nil
}

func readWinnersPreStampShardWatermark(ctx context.Context, tx db.Transaction, shardID int) (time.Time, error) {
	var at time.Time
	err := scanWinnersStagingRow(ctx, tx, selectWinnersShardWatermarkSQL, "read pre-stamp supply chain impact winners shard watermark", []any{shardID}, &at)
	if err != nil {
		if strings.Contains(err.Error(), "statement returned no row") {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	return at.UTC(), nil
}

func readWinnersOptionalGlobalWatermark(ctx context.Context, q db.Queryer) (time.Time, error) {
	at, err := scanWinnersTime(ctx, q, selectWinnersGlobalWatermarkSQL, "read supply chain impact winners global watermark")
	if err != nil {
		if strings.Contains(err.Error(), "statement returned no row") {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	return at, nil
}
