// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"crypto/sha1" // #nosec G505 -- non-cryptographic content-addressing digest for stable schema ID generation
	"encoding/hex"
	"fmt"
	"strings"
)

const relationshipSchemaSQL = `
CREATE TABLE IF NOT EXISTS relationship_assertions (
    assertion_id TEXT PRIMARY KEY,
    source_repo_id TEXT NOT NULL,
    target_repo_id TEXT NOT NULL,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    decision TEXT NOT NULL,
    reason TEXT NOT NULL,
    actor TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_assertions_lookup_idx
    ON relationship_assertions (relationship_type, source_repo_id, target_repo_id);

CREATE TABLE IF NOT EXISTS relationship_generations (
    generation_id TEXT PRIMARY KEY,
    scope TEXT NOT NULL,
    run_id TEXT,
    status TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS relationship_generations_scope_idx
    ON relationship_generations (scope, status, created_at DESC);

CREATE TABLE IF NOT EXISTS relationship_evidence_facts (
    evidence_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    evidence_kind TEXT NOT NULL,
    relationship_type TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    confidence DOUBLE PRECISION NOT NULL,
    rationale TEXT NOT NULL,
    details JSONB NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_evidence_generation_idx
    ON relationship_evidence_facts (generation_id, relationship_type);

CREATE TABLE IF NOT EXISTS relationship_candidates (
    candidate_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    confidence DOUBLE PRECISION NOT NULL,
    evidence_count INTEGER NOT NULL,
    rationale TEXT NOT NULL,
    details JSONB NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_candidates_generation_idx
    ON relationship_candidates (generation_id, relationship_type);

CREATE TABLE IF NOT EXISTS resolved_relationships (
    resolved_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    confidence DOUBLE PRECISION NOT NULL,
    evidence_count INTEGER NOT NULL,
    rationale TEXT NOT NULL,
    resolution_source TEXT NOT NULL,
    details JSONB NOT NULL
);

CREATE INDEX IF NOT EXISTS resolved_relationships_generation_idx
    ON resolved_relationships (generation_id, relationship_type);

CREATE INDEX IF NOT EXISTS resolved_relationships_source_repo_idx
    ON resolved_relationships (source_repo_id, generation_id, relationship_type)
    WHERE source_repo_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS resolved_relationships_target_repo_idx
    ON resolved_relationships (target_repo_id, generation_id, relationship_type)
    WHERE target_repo_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS resolved_relationships_identity_idx
    ON resolved_relationships (
        generation_id,
        COALESCE(source_entity_id, source_repo_id),
        COALESCE(target_entity_id, target_repo_id),
        relationship_type
    );
`

// RelationshipSchemaSQL returns the DDL for relationship tables.
func RelationshipSchemaSQL() string {
	return relationshipSchemaSQL
}

const upsertAssertionSQL = `
INSERT INTO relationship_assertions (
    assertion_id, source_repo_id, target_repo_id,
    source_entity_id, target_entity_id,
    relationship_type, decision, reason, actor,
    created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (assertion_id) DO UPDATE
SET source_entity_id = EXCLUDED.source_entity_id,
    target_entity_id = EXCLUDED.target_entity_id,
    decision = EXCLUDED.decision,
    reason = EXCLUDED.reason,
    actor = EXCLUDED.actor,
    updated_at = EXCLUDED.updated_at
`

const listAssertionsSQL = `
SELECT source_repo_id, target_repo_id,
       COALESCE(source_entity_id, source_repo_id),
       COALESCE(target_entity_id, target_repo_id),
       relationship_type, decision, reason, actor
FROM relationship_assertions
ORDER BY updated_at ASC, created_at ASC
`

const listAssertionsByTypeSQL = `
SELECT source_repo_id, target_repo_id,
       COALESCE(source_entity_id, source_repo_id),
       COALESCE(target_entity_id, target_repo_id),
       relationship_type, decision, reason, actor
FROM relationship_assertions
WHERE relationship_type = $1
ORDER BY updated_at ASC, created_at ASC
`

const createGenerationSQL = `
INSERT INTO relationship_generations (generation_id, scope, run_id, status, created_at)
VALUES ($1, $2, $3, 'pending', $4)
`

const activateGenerationSQL = `
WITH deactivate AS (
    UPDATE relationship_generations
    SET status = 'superseded'
    WHERE scope = $3
      AND generation_id <> $2
      AND status = 'active'
)
UPDATE relationship_generations
SET status = 'active', activated_at = $1
WHERE generation_id = $2 AND scope = $3
`

const relationshipGenerationActiveSQL = `
SELECT 1
FROM relationship_generations
WHERE generation_id = $1
  AND status = 'active'
LIMIT 1
`

// incompleteScopeRelationshipGenerationsPredicate matches the active scopes
// holding the corpus fence: a retired-or-pending current generation, or no
// generation row with live deployment_mapping work that could still produce
// one. Shared by the boolean completeness query and the holder-listing query
// below so the two cannot drift apart (#6730).
const incompleteScopeRelationshipGenerationsPredicate = `
  s.status = 'active'
    AND (
      EXISTS (
        SELECT 1
        FROM relationship_generations AS rg
        WHERE rg.scope = s.scope_id
          AND rg.generation_id = s.active_generation_id
          AND rg.status <> 'active'
      )
      OR (
        NOT EXISTS (
          SELECT 1
          FROM relationship_generations AS rg
          WHERE rg.scope = s.scope_id
            AND rg.generation_id = s.active_generation_id
        )
        AND EXISTS (
          SELECT 1
          FROM fact_work_items AS w
          WHERE w.stage = 'reducer'
            AND w.domain = 'deployment_mapping'
            AND w.scope_id = s.scope_id
            AND w.status IN ('pending', 'claimed', 'running', 'retrying')
        )
      )
    )
`

// activeScopeRelationshipGenerationsCompleteSQL reports whether every active
// scope's current relationship generation is active. An active scope holds
// the gate in exactly two shapes:
//
//  1. Its current generation has a row that is not active (retired by
//     refinalize, pending re-resolution): the by-repos resolved read filters
//     on status = 'active', so resolving against that row's partial foreign
//     set would vary run to run (#6184).
//  2. Its current generation has no row yet while resolution work is still
//     outstanding (a live reducer deployment_mapping item for the scope):
//     the row — and its resolved rows — are forthcoming, so the current
//     visible set is partial.
//
// A row-less scope with no live resolution work does NOT hold the gate. No
// row can ever appear for it — generation rows are created only by
// activation inside cross-repo resolution, which runs only from a
// deployment_mapping item — and the by-repos read joins resolved rows to an
// active generation row, so such a scope contributes nothing to the read,
// deterministically (an orphan repo with nothing to resolve delayed every
// workload/deployable-unit derivation corpus-wide forever, #6730). Terminal
// items (succeeded, superseded, dead_letter) are not outstanding: a
// succeeded item already activated its row, and a dead-lettered one is owned
// by dead-letter handling. Only deployment_mapping items count: cross-repo
// resolution is the sole generation-row writer. The live statuses mirror the
// claim paths' non-terminal set. Rows for retired scopes and superseded
// generations are excluded: only the scope's current generation can ever
// resolve, so only it can hold the gate.
const activeScopeRelationshipGenerationsCompleteSQL = `
SELECT NOT EXISTS (
  SELECT 1
  FROM ingestion_scopes AS s
  WHERE` + incompleteScopeRelationshipGenerationsPredicate + `
)
`

// incompleteActiveScopeRelationshipGenerationsSQL lists the scope IDs
// holding the corpus fence, for deferral diagnosability.
const incompleteActiveScopeRelationshipGenerationsSQL = `
SELECT s.scope_id
FROM ingestion_scopes AS s
WHERE` + incompleteScopeRelationshipGenerationsPredicate + `
ORDER BY s.scope_id
`

const activateResolutionGenerationSQL = `
WITH deactivate AS (
    UPDATE relationship_generations
    SET status = 'superseded'
    WHERE scope = $2
      AND generation_id <> $1
      AND status = 'active'
)
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ($1, $2, 'active', $3, $4)
ON CONFLICT (generation_id) DO UPDATE SET status = 'active', activated_at = $4
`

const activateResolutionGenerationForClaimSQL = `
WITH claimant_row AS MATERIALIZED (
    SELECT claim_until FROM fact_work_items
    WHERE work_item_id = $5 AND stage = 'reducer' AND scope_id = $2
      AND generation_id = $1 AND domain = 'deployment_mapping'
      AND status IN ('claimed', 'running') AND last_attempt_at = $6
    FOR UPDATE
),
claimant AS MATERIALIZED (
    SELECT 1 FROM claimant_row WHERE claim_until > clock_timestamp()
),
deactivate AS (
    UPDATE relationship_generations
    SET status = 'superseded'
    WHERE scope = $2
      AND generation_id <> $1
      AND status = 'active'
      AND EXISTS (SELECT 1 FROM claimant)
)
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
SELECT $1, $2, 'active', $3, $4
FROM claimant
ON CONFLICT (generation_id) DO UPDATE SET status = 'active', activated_at = $4
`

// insertEvidenceFactBatchPrefix and insertEvidenceFactBatchSuffix wrap the
// dynamically generated per-row placeholder tuples of a multi-row evidence
// INSERT into relationship_evidence_facts (issue #3704). The column order is
// (evidence_id, generation_id, evidence_kind, relationship_type, source_repo_id,
// target_repo_id, source_entity_id, target_entity_id, confidence, rationale,
// details, observed_at), and the suffix keeps `ON CONFLICT (evidence_id) DO
// NOTHING` so a batched insert is idempotent and writes the identical rows the
// prior per-row path did.
const insertEvidenceFactBatchPrefix = `
INSERT INTO relationship_evidence_facts (
    evidence_id, generation_id, evidence_kind, relationship_type,
    source_repo_id, target_repo_id, source_entity_id, target_entity_id,
    confidence, rationale, details, observed_at
) VALUES `

const insertEvidenceFactBatchSuffix = `
ON CONFLICT (evidence_id) DO NOTHING
`

const insertCandidateSQL = `
INSERT INTO relationship_candidates (
    candidate_id, generation_id, source_repo_id, target_repo_id,
    source_entity_id, target_entity_id, relationship_type,
    confidence, evidence_count, rationale, details
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (candidate_id) DO NOTHING
`

// insertResolvedSQL never updates a stored row (ON CONFLICT DO NOTHING) and
// no other statement UPDATEs resolved_relationships. The deployable-unit
// reopen fingerprint (#8283, backfill.ResolvedInputFingerprintSQL) relies on
// that: it hashes active resolved_id sets, not row content. A future UPDATE
// path must widen that fingerprint to the columns it changes. The resolved_id
// digest (relationships.ResolvedRelationshipID) is a pure function of this
// statement's conflict identity (generation plus COALESCE entity/repo ids
// plus type, #8299), so a re-run with shifted ordinals computes the same ids
// and a new identity cannot reuse a stored id; pre-#8299 rows keep their
// stored ids because nothing rewrites them. Active rows remain immutable and
// leave only through deleteStaleResolvedSQL (#12724), which deletes by this
// conflict identity and so shrinks the hashed resolved_id set as the
// fingerprint expects; the replace wakes both ends of every pruned row, so a
// later re-add of the same identity with new content is compared against a
// fingerprint recorded without it. Under the single-registered-deleter contract
// (#10823 S4), retention deletes only non-active orphan generations via the
// single registered Rule A deleter deleteResolvedQuery in
// retention/relationships/sql.go, which never deletes any row in the active
// resolved_id set (see the guard in resolved_relationships_writers_test.go and
// resolved_relationships_deleter_allowlist_test.go).
const insertResolvedSQL = `
INSERT INTO resolved_relationships (
    resolved_id, generation_id, source_repo_id, target_repo_id,
    source_entity_id, target_entity_id, relationship_type,
    confidence, evidence_count, rationale, resolution_source, details
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (
    generation_id,
    COALESCE(source_entity_id, source_repo_id),
    COALESCE(target_entity_id, target_repo_id),
    relationship_type
) DO NOTHING
`

const listEvidenceFactsByGenerationSQL = `
SELECT evidence_kind, relationship_type,
       COALESCE(source_repo_id, ''),
       COALESCE(target_repo_id, ''),
       COALESCE(source_entity_id, ''),
       COALESCE(target_entity_id, ''),
       confidence, rationale, details
FROM relationship_evidence_facts
WHERE generation_id = $1
ORDER BY observed_at ASC, evidence_id ASC
`

const listResolvedSQL = `
SELECT r.source_repo_id, r.target_repo_id,
       COALESCE(r.source_entity_id, r.source_repo_id),
       COALESCE(r.target_entity_id, r.target_repo_id),
       r.relationship_type, r.confidence, r.evidence_count,
       r.rationale, r.resolution_source, r.details
FROM resolved_relationships AS r
JOIN relationship_generations AS g
  ON g.generation_id = r.generation_id
WHERE g.scope = $1
  AND g.status = 'active'
ORDER BY COALESCE(r.source_entity_id, r.source_repo_id),
         COALESCE(r.target_entity_id, r.target_repo_id),
         r.relationship_type
`

const listResolvedByGenerationSQL = `
SELECT r.source_repo_id, r.target_repo_id,
       COALESCE(r.source_entity_id, r.source_repo_id),
       COALESCE(r.target_entity_id, r.target_repo_id),
       r.relationship_type, r.confidence, r.evidence_count,
       r.rationale, r.resolution_source, r.details
FROM resolved_relationships AS r
JOIN relationship_generations AS g
  ON g.generation_id = r.generation_id
WHERE g.scope = $1
  AND g.generation_id = $2
ORDER BY COALESCE(r.source_entity_id, r.source_repo_id),
         COALESCE(r.target_entity_id, r.target_repo_id),
         r.relationship_type
`

const listResolvedByReposSQL = `
SELECT r.source_repo_id, r.target_repo_id,
       COALESCE(r.source_entity_id, r.source_repo_id),
       COALESCE(r.target_entity_id, r.target_repo_id),
       r.relationship_type, r.confidence, r.evidence_count,
       r.rationale, r.resolution_source, r.details
FROM resolved_relationships AS r
JOIN relationship_generations AS g
  ON g.generation_id = r.generation_id
WHERE g.status = 'active'
  AND (
    r.source_repo_id IN (%s)
    OR r.target_repo_id IN (%s)
  )
ORDER BY COALESCE(r.source_entity_id, r.source_repo_id),
         COALESCE(r.target_entity_id, r.target_repo_id),
         r.relationship_type
`

// listResolvedByReposWithCorpusFenceSQL fuses the corpus-completeness fence
// (incompleteScopeRelationshipGenerationsPredicate) and the by-repos resolved
// read (listResolvedByReposSQL's body) into ONE statement, so the verdict and
// the rows it admits come from one READ COMMITTED statement snapshot (#6740).
// Two separate statements leave a window in which a foreign scope retires its
// generation before the read (the read misses its rows) and re-activates
// before the recheck (both fence checks pass), and the pass succeeds on a
// partial set nothing reopens. The fence is a MATERIALIZED single-row CTE; the
// LEFT JOIN on fence.complete always returns at least that row, carrying NULL
// relationship columns when the corpus is incomplete or no row matches, which
// the scanner drops by the NULL relationship_type (a NOT NULL column).
// confidence and evidence_count are COALESCEd only so the NULL filler row
// scans; real rows are never NULL there. When complete is false the planner
// still evaluates the inner read and the join filter discards it: the same
// cost today's read-then-recheck path pays, measured in
// (#6740) (a LATERAL gate and a
// scalar-subquery gate planned identically).
const listResolvedByReposWithCorpusFenceSQL = `
WITH fence AS MATERIALIZED (
  SELECT NOT EXISTS (
    SELECT 1
    FROM ingestion_scopes AS s
    WHERE` + incompleteScopeRelationshipGenerationsPredicate + `
  ) AS complete
)
SELECT fence.complete,
       r.source_repo_id, r.target_repo_id,
       r.source_key, r.target_key,
       r.relationship_type,
       COALESCE(r.confidence, 0), COALESCE(r.evidence_count, 0),
       COALESCE(r.rationale, ''), COALESCE(r.resolution_source, ''), r.details
FROM fence
LEFT JOIN (
  SELECT r.source_repo_id, r.target_repo_id,
         COALESCE(r.source_entity_id, r.source_repo_id) AS source_key,
         COALESCE(r.target_entity_id, r.target_repo_id) AS target_key,
         r.relationship_type, r.confidence, r.evidence_count,
         r.rationale, r.resolution_source, r.details
  FROM resolved_relationships AS r
  JOIN relationship_generations AS g
    ON g.generation_id = r.generation_id
  WHERE g.status = 'active'
    AND (
      r.source_repo_id IN (%s)
      OR r.target_repo_id IN (%s)
    )
) AS r ON fence.complete
ORDER BY r.source_key, r.target_key, r.relationship_type
`

// relationshipDigest builds a stable short identifier from one or more parts.
func relationshipDigest(prefix string, parts ...string) string {
	normalized := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			normalized[i] = "<none>"
		} else {
			normalized[i] = part
		}
	}
	h := sha1.New() // #nosec G401 -- non-cryptographic stable schema ID digest, not a security primitive
	h.Write([]byte(strings.Join(normalized, "\n")))
	digest := hex.EncodeToString(h.Sum(nil))[:16]
	return fmt.Sprintf("%s_%s", prefix, digest)
}

// coalesceNullable returns the first non-empty value, or nil for SQL NULL.
func coalesceNullable(a, b string) any {
	if a != "" {
		return a
	}
	if b != "" {
		return b
	}
	return nil
}

// init registers the relationship schema in the bootstrap definitions.
