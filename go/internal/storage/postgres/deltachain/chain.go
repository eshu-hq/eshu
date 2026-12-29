// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
)

// MaxDepth is the maximum number of incremental delta generations
// [D1, ..., Dk] permitted over one base full generation F before a collector
// must re-root with a full snapshot and readers fail closed.
const MaxDepth = 32

// TargetQuery reads one generation's live delta identity, status, incremental
// flag, and scope active generation pointer by primary key.
const TargetQuery = `
SELECT g.is_delta,
       COALESCE(g.delta_baseline_commit_sha, ''),
       COALESCE(g.delta_union_base_commit_sha, ''),
       COALESCE(g.payload ->> 'delta_incremental', '') = 'true',
       g.status,
       COALESCE(s.active_generation_id, '')
FROM scope_generations AS g
LEFT JOIN ingestion_scopes AS s
  ON s.scope_id = g.scope_id
WHERE g.scope_id = $1
  AND g.generation_id = $2
`

// ChainQuery resolves the chronological lineage [F, D1, ..., Dk] of one
// incremental delta generation ($1 scope_id, $2 generation_id) with a hard hop
// cap ($3 = MaxDepth, yielding at most MaxDepth + 1 = 33 nodes). Predecessor
// edges step strictly backward in activation chronology (activated_at,
// generation_id) — or from a pending target (activated_at IS NULL) to the
// active / newest activated predecessor — and guard against commit-SHA cycles
// via a visited generation_id array. Fenced links always step via
// baseline_sha -> source_commit_sha (including inside mixed fenced->unfenced
// chains F(A) -> D1(B, fenced) -> D2(dirty, unfenced)); unfenced links walk
// backward by activation chronology when both target union_base_sha and
// cur.baseline_sha are empty.
const ChainQuery = `
WITH RECURSIVE target AS (
    SELECT scope_id,
           generation_id,
           is_delta,
           status,
           activated_at,
           COALESCE(source_commit_sha, '') AS source_commit_sha,
           COALESCE(NULLIF(BTRIM(delta_baseline_commit_sha), ''), '') AS baseline_sha,
           COALESCE(NULLIF(BTRIM(delta_union_base_commit_sha), ''), NULLIF(BTRIM(delta_baseline_commit_sha), ''), '') AS union_base_sha
    FROM scope_generations
    WHERE scope_id = $1
      AND generation_id = $2
),
root_floor AS (
    SELECT g.activated_at AS floor_activated_at
    FROM scope_generations AS g
    JOIN target AS t ON t.scope_id = g.scope_id
    WHERE g.is_delta = false
      AND g.activated_at IS NOT NULL
      AND g.status IN ('active', 'completed', 'superseded')
      AND (
          t.activated_at IS NULL
          OR g.activated_at < t.activated_at
          OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
      )
      AND (t.union_base_sha = '' OR COALESCE(g.source_commit_sha, '') = t.union_base_sha)
    ORDER BY g.activated_at DESC, g.generation_id DESC
    LIMIT 1
),
candidates AS MATERIALIZED (
    SELECT
        g.generation_id,
        g.is_delta,
        g.status,
        g.activated_at,
        COALESCE(g.source_commit_sha, '') AS source_commit_sha,
        COALESCE(NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') AS baseline_sha
    FROM scope_generations AS g
    JOIN target AS t ON t.scope_id = g.scope_id
    WHERE g.generation_id = t.generation_id
       OR (
           g.activated_at IS NOT NULL
           AND g.status IN ('active', 'completed', 'superseded')
           AND (
               t.activated_at IS NULL
               OR g.activated_at < t.activated_at
               OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
           )
           AND g.activated_at >= COALESCE((SELECT floor_activated_at FROM root_floor), 'infinity'::timestamptz)
       )
),
edges AS MATERIALIZED (
    SELECT
        cur.generation_id,
        prev.generation_id AS prev_generation_id,
        prev.is_delta AS prev_is_delta,
        prev.status AS prev_status,
        prev.source_commit_sha AS prev_source_commit_sha
    FROM candidates AS cur
    CROSS JOIN target AS t
    JOIN LATERAL (
        SELECT
            g.generation_id,
            g.is_delta,
            g.status,
            g.source_commit_sha
        FROM candidates AS g
        WHERE g.generation_id <> cur.generation_id
          AND g.activated_at IS NOT NULL
          AND g.status IN ('active', 'completed', 'superseded')
          AND (
              cur.activated_at IS NULL
              OR g.activated_at < cur.activated_at
              OR (g.activated_at = cur.activated_at AND g.generation_id < cur.generation_id)
          )
          AND (
              (cur.baseline_sha <> '' AND g.source_commit_sha = cur.baseline_sha)
              OR (t.union_base_sha = '' AND cur.baseline_sha = '')
          )
        ORDER BY
            CASE WHEN cur.activated_at IS NULL THEN (g.status = 'active') ELSE false END DESC,
            g.activated_at DESC,
            g.generation_id DESC
        LIMIT 1
    ) AS prev ON true
    WHERE cur.is_delta = true
),
chain AS (
    SELECT
        t.generation_id,
        t.is_delta,
        t.status,
        t.source_commit_sha,
        0 AS depth,
        ARRAY[t.generation_id]::text[] AS visited
    FROM target AS t
    UNION ALL
    SELECT
        e.prev_generation_id,
        e.prev_is_delta,
        e.prev_status,
        e.prev_source_commit_sha,
        cur.depth + 1,
        cur.visited || e.prev_generation_id
    FROM chain AS cur
    JOIN edges AS e
      ON e.generation_id = cur.generation_id
    WHERE cur.is_delta = true
      AND cur.depth < $3
      AND NOT (e.prev_generation_id = ANY(cur.visited))
)
SELECT generation_id, is_delta, status, source_commit_sha
FROM chain
ORDER BY depth DESC
`

// BatchChainQuery resolves the chronological chains [F, D1, ..., Dk] for any
// number of distinct (scope_id, generation_id) targets ($1 scope_ids,
// $2 generation_ids, $3 = MaxDepth) in a single recursive statement.
const BatchChainQuery = `
WITH RECURSIVE targets AS MATERIALIZED (
    SELECT g.scope_id,
           g.generation_id,
           g.is_delta,
           g.status,
           g.activated_at,
           COALESCE(g.source_commit_sha, '') AS source_commit_sha,
           COALESCE(NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') AS baseline_sha,
           COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') AS union_base_sha
    FROM unnest($1::text[], $2::text[]) AS req(scope_id, generation_id)
    JOIN scope_generations AS g
      ON g.scope_id = req.scope_id
     AND g.generation_id = req.generation_id
),
root_floors AS (
    SELECT t.scope_id,
           rf.floor_activated_at
    FROM targets AS t
    LEFT JOIN LATERAL (
        SELECT g.activated_at AS floor_activated_at
        FROM scope_generations AS g
        WHERE g.scope_id = t.scope_id
          AND g.is_delta = false
          AND g.activated_at IS NOT NULL
          AND g.status IN ('active', 'completed', 'superseded')
          AND (
              t.activated_at IS NULL
              OR g.activated_at < t.activated_at
              OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
          )
          AND (t.union_base_sha = '' OR COALESCE(g.source_commit_sha, '') = t.union_base_sha)
        ORDER BY g.activated_at DESC, g.generation_id DESC
        LIMIT 1
    ) AS rf ON true
),
candidates AS MATERIALIZED (
    SELECT
        t.scope_id,
        g.generation_id,
        g.is_delta,
        g.status,
        g.activated_at,
        COALESCE(g.source_commit_sha, '') AS source_commit_sha,
        COALESCE(NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') AS baseline_sha
    FROM targets AS t
    JOIN root_floors AS rf ON rf.scope_id = t.scope_id
    JOIN scope_generations AS g ON g.scope_id = t.scope_id
    WHERE g.generation_id = t.generation_id
       OR (
           g.activated_at IS NOT NULL
           AND g.status IN ('active', 'completed', 'superseded')
           AND (
               t.activated_at IS NULL
               OR g.activated_at < t.activated_at
               OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
           )
           AND g.activated_at >= COALESCE(rf.floor_activated_at, 'infinity'::timestamptz)
       )
),
edges AS MATERIALIZED (
    SELECT
        cur.scope_id,
        cur.generation_id,
        prev.generation_id AS prev_generation_id,
        prev.is_delta AS prev_is_delta,
        prev.status AS prev_status,
        prev.source_commit_sha AS prev_source_commit_sha
    FROM candidates AS cur
    JOIN targets AS t ON t.scope_id = cur.scope_id
    JOIN LATERAL (
        SELECT
            g.generation_id,
            g.is_delta,
            g.status,
            g.source_commit_sha
        FROM candidates AS g
        WHERE g.scope_id = cur.scope_id
          AND g.generation_id <> cur.generation_id
          AND g.activated_at IS NOT NULL
          AND g.status IN ('active', 'completed', 'superseded')
          AND (
              cur.activated_at IS NULL
              OR g.activated_at < cur.activated_at
              OR (g.activated_at = cur.activated_at AND g.generation_id < cur.generation_id)
          )
          AND (
              (cur.baseline_sha <> '' AND g.source_commit_sha = cur.baseline_sha)
              OR (t.union_base_sha = '' AND cur.baseline_sha = '')
          )
        ORDER BY
            CASE WHEN cur.activated_at IS NULL THEN (g.status = 'active') ELSE false END DESC,
            g.activated_at DESC,
            g.generation_id DESC
        LIMIT 1
    ) AS prev ON true
    WHERE cur.is_delta = true
),
chain AS (
    SELECT
        t.scope_id,
        t.generation_id,
        t.is_delta,
        t.status,
        t.source_commit_sha,
        0 AS depth,
        ARRAY[t.generation_id]::text[] AS visited
    FROM targets AS t
    UNION ALL
    SELECT
        cur.scope_id,
        e.prev_generation_id,
        e.prev_is_delta,
        e.prev_status,
        e.prev_source_commit_sha,
        cur.depth + 1,
        cur.visited || e.prev_generation_id
    FROM chain AS cur
    JOIN edges AS e
      ON e.scope_id = cur.scope_id
     AND e.generation_id = cur.generation_id
    WHERE cur.is_delta = true
      AND cur.depth < $3
      AND NOT (e.prev_generation_id = ANY(cur.visited))
)
SELECT scope_id, generation_id, is_delta, status, source_commit_sha
FROM chain
ORDER BY scope_id, depth DESC
`

// BaseQuery is the #7797 base rule batched over (scope_id, union_base_commit_sha)
// pairs: for each pair, the newest projected full generation at that commit,
// active/completed before superseded.
const BaseQuery = `
SELECT target.scope_id, base.generation_id, base.status
FROM unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)
CROSS JOIN LATERAL (
    SELECT generation_id, status
    FROM scope_generations
    WHERE scope_id = target.scope_id
      AND is_delta = false
      AND activated_at IS NOT NULL
      AND status IN ('active', 'completed', 'superseded')
      AND source_commit_sha = target.union_base_commit_sha
    ORDER BY (status IN ('active', 'completed')) DESC, ingested_at DESC, generation_id DESC
    LIMIT 1
) AS base
`

// BasePrunedQuery probes whether retention ever pruned each superseded
// generation by the hashed identities recorded in generation_retention_events.
const BasePrunedQuery = `
SELECT target.scope_id_hash
FROM unnest($1::text[], $2::text[]) AS target(scope_id_hash, generation_id_hash)
WHERE EXISTS (
    SELECT 1
    FROM generation_retention_events AS event
    WHERE event.scope_id_hash = target.scope_id_hash
      AND event.generation_id_hash = target.generation_id_hash
)
`

// Commits names the two commits a delta records (#8780): Baseline (the #7319
// fence commit) and UnionBase (the root full commit, COALESCEd to Baseline).
type Commits struct {
	Baseline  string
	UnionBase string
}

// CommitsFor builds Commits from raw column values, resolving UnionBase at
// COALESCE(unionBase, baseline).
func CommitsFor(baseline, unionBase string) Commits {
	baseline, unionBase = strings.TrimSpace(baseline), strings.TrimSpace(unionBase)
	if unionBase == "" {
		unionBase = baseline
	}
	return Commits{Baseline: baseline, UnionBase: unionBase}
}

// Chained reports whether the delta was diffed over a prior delta in a chain.
func (c Commits) Chained() bool {
	return c.UnionBase != "" && c.UnionBase != c.Baseline
}

// Target is one generation's live delta metadata read via TargetQuery.
type Target struct {
	IsDelta            bool
	DeltaIncremental   bool
	Commits            Commits
	Status             string
	ActiveGenerationID string
}

// NeedsChainResolution reports whether target requires base or chain
// resolution (any incremental delta, or any legacy delta with a baseline).
func (t Target) NeedsChainResolution() bool {
	return t.IsDelta && (t.DeltaIncremental || t.Commits.Baseline != "")
}

// Link is one generation in a resolved chronological chain [F, D1, ..., Dk],
// where index 0 is the root full generation F and the last element is the
// target delta Dk.
type Link struct {
	GenerationID    string
	IsDelta         bool
	Status          string
	SourceCommitSHA string
}

// RetentionHashID computes the SHA-256 hash used by generation_retention_events.
func RetentionHashID(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

// BaseMissing builds the fail-closed refusal for a delta with no usable base.
func BaseMissing(scopeID, generationID string, commits Commits) *projector.DeltaBaseMissingError {
	return &projector.DeltaBaseMissingError{
		ScopeID:            scopeID,
		GenerationID:       generationID,
		BaselineCommitSHA:  commits.Baseline,
		UnionBaseCommitSHA: commits.UnionBase,
	}
}

// Valid validates that links form a sound chronological chain [F, D1, ..., Dk]
// rooted at a non-delta generation matching commits.UnionBase (when fenced),
// ending at targetGenerationID, within MaxDepth+1 nodes, with no duplicates.
func Valid(links []Link, targetGenerationID string, commits Commits) bool {
	if len(links) < 2 || len(links) > MaxDepth+1 {
		return false
	}
	root := links[0]
	if root.IsDelta || root.GenerationID == "" {
		return false
	}
	if commits.UnionBase != "" && root.SourceCommitSHA != commits.UnionBase {
		return false
	}
	if links[len(links)-1].GenerationID != targetGenerationID {
		return false
	}
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		if link.GenerationID == "" {
			return false
		}
		if _, dup := seen[link.GenerationID]; dup {
			return false
		}
		seen[link.GenerationID] = struct{}{}
	}
	return true
}
