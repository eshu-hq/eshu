// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"fmt"
	"strconv"
	"strings"
)

// Fragments DeriveBaseQuery swaps in every fact branch of an active reader
// text. The base branch keeps the active text's filters, keyset cursor,
// ordering, and limit, so it is driven by the same indexes as the active read.
// Its generation predicate is a strict superset of deltaUnionBaseQuery: every
// activated full generation of a delta-active scope at the delta's union-base
// commit (COALESCE union base, baseline). It is limited to the candidate base
// generation ids bound at the reader's placeholder, so a read never scans base
// rows of a generation it will not overlay.
const (
	// ActiveScopeJoin is the active-generation scope join replaced by BaseJoin.
	ActiveScopeJoin = "AND scope.active_generation_id = fact.generation_id"
	// BaseJoin replaces ActiveScopeJoin in derived delta-base queries.
	BaseJoin = "AND scope.active_generation_id <> fact.generation_id\nJOIN scope_generations AS active_delta\n  ON active_delta.scope_id = scope.scope_id\n AND active_delta.generation_id = scope.active_generation_id"
	// ActiveGeneration is the active generation status predicate replaced by BaseFull.
	ActiveGeneration = "AND generation.status = 'active'"
	// BaseFullPrefix is the prefix of the derived delta-base generation predicate.
	BaseFullPrefix = "AND generation.activated_at IS NOT NULL\n  AND generation.status IN ('active', 'completed', 'superseded')\n  AND active_delta.is_delta = true\n  AND active_delta.status = 'active'\n  AND fact.generation_id = ANY($"
	// FactBranch marks one fact branch, FROM- or JOIN-shaped.
	FactBranch = "fact_records AS fact"
)

// BaseFull returns the base generation predicate with the candidate base
// generation IDs bound at placeholder $scopeParam.
func BaseFull(scopeParam int) string {
	return BaseFullPrefix + strconv.Itoa(scopeParam) + "::text[])"
}

// DeriveBaseQuery derives the base-candidate query from one active reader
// text, binding the candidate base generation IDs (BaseGenerations) at
// $scopeParam. A fact branch is each fact_records AS fact, whether it follows
// FROM or JOIN. It fails closed unless every branch carries exactly one active
// scope join and one active generation predicate, $scopeParam is unused in the
// active text, and the text does not already use the active_delta alias.
func DeriveBaseQuery(active string, scopeParam int) (string, error) {
	branches := CountFactBranches(active)
	switch {
	case branches == 0,
		strings.Count(active, ActiveScopeJoin) != branches,
		strings.Count(active, ActiveGeneration) != branches:
		return "", fmt.Errorf("delta overlay base query shape is unsupported: %d fact branches", branches)
	case scopeParam < 1:
		return "", fmt.Errorf("delta overlay base query scope placeholder $%d is invalid", scopeParam)
	case PlaceholderUsed(active, scopeParam):
		return "", fmt.Errorf("delta overlay base query scope placeholder $%d is already bound by the active text", scopeParam)
	case strings.Contains(active, "active_delta"):
		return "", fmt.Errorf("delta overlay base query shape is unsupported: the active text already uses the active_delta alias")
	}
	base := strings.ReplaceAll(active, ActiveScopeJoin, BaseJoin)
	return strings.ReplaceAll(base, ActiveGeneration, BaseFull(scopeParam)), nil
}

// CountFactBranches counts fact_records AS fact as a whole token:
// fact_records AS fact_row or AS facts is another alias, not a fact branch.
func CountFactBranches(text string) int {
	count := 0
	for rest := text; ; {
		at := strings.Index(rest, FactBranch)
		if at < 0 {
			return count
		}
		end := at + len(FactBranch)
		before := at == 0 || !IsSQLIdentifierByte(rest[at-1])
		after := end == len(rest) || !IsSQLIdentifierByte(rest[end])
		if before && after {
			count++
		}
		rest = rest[end:]
	}
}

// PlaceholderUsed reports whether text binds $n: $n not followed by another
// digit, so $1 is not found inside $10.
func PlaceholderUsed(text string, n int) bool {
	token := "$" + strconv.Itoa(n)
	for rest := text; ; {
		at := strings.Index(rest, token)
		if at < 0 {
			return false
		}
		end := at + len(token)
		if end == len(rest) || rest[end] < '0' || rest[end] > '9' {
			return true
		}
		rest = rest[end:]
	}
}

// IsSQLIdentifierByte reports whether b can continue an unquoted SQL
// identifier.
func IsSQLIdentifierByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// TargetsQuery returns every scope whose active generation is a delta, with
// the raw baseline and union-base commits that deltachain.CommitsFor resolves.
// It is the reader-side target lookup: a reader reads all active deltas once
// per call, before any base scan, because a scope whose delta touched none of
// the read's rows has base rows but no active row. With no delta-active scope
// the read skips the base scan entirely.
//
// The fifth column is a JSON array of the scope's candidate prior generations:
// for legacy cumulative deltas, every activated full generation at the
// union-base commit; for incremental deltas (delta_incremental = true), every
// activated prior generation [F, D1, ..., D(k-1)] from the newest prior
// activated full up to the active delta. The sixth column reports whether the
// active delta is incremental so Base chooses chain-aware resolution vs
// batched 2-gen resolution.
const TargetsQuery = `
SELECT scope.scope_id,
       active.generation_id,
       COALESCE(active.delta_baseline_commit_sha, ''),
       COALESCE(active.delta_union_base_commit_sha, ''),
       COALESCE((
         SELECT jsonb_agg(base.generation_id ORDER BY base.generation_id)
         FROM scope_generations AS base
         WHERE base.scope_id = scope.scope_id
           AND base.generation_id <> active.generation_id
           AND base.activated_at IS NOT NULL
           AND base.status IN ('active', 'completed', 'superseded')
           AND (
             (
               COALESCE(active.payload ->> 'delta_incremental', '') <> 'true'
               AND base.is_delta = false
               AND base.source_commit_sha = COALESCE(NULLIF(TRIM(active.delta_union_base_commit_sha), ''), NULLIF(TRIM(active.delta_baseline_commit_sha), ''))
             )
             OR (
               COALESCE(active.payload ->> 'delta_incremental', '') = 'true'
               AND (
                 active.activated_at IS NULL
                 OR base.activated_at < active.activated_at
                 OR (base.activated_at = active.activated_at AND base.generation_id < active.generation_id)
               )
               AND base.activated_at >= COALESCE((
                 SELECT root.activated_at
                 FROM scope_generations AS root
                 WHERE root.scope_id = scope.scope_id
                   AND root.is_delta = false
                   AND root.activated_at IS NOT NULL
                   AND root.status IN ('active', 'completed', 'superseded')
                   AND (
                     active.activated_at IS NULL
                     OR root.activated_at < active.activated_at
                     OR (root.activated_at = active.activated_at AND root.generation_id < active.generation_id)
                   )
                   AND (
                     COALESCE(NULLIF(TRIM(active.delta_union_base_commit_sha), ''), NULLIF(TRIM(active.delta_baseline_commit_sha), ''), '') = ''
                     OR root.source_commit_sha = COALESCE(NULLIF(TRIM(active.delta_union_base_commit_sha), ''), NULLIF(TRIM(active.delta_baseline_commit_sha), ''))
                   )
                 ORDER BY root.activated_at DESC, root.generation_id DESC
                 LIMIT 1
               ), 'infinity'::timestamptz)
             )
           )
       ), '[]'::jsonb)::text,
       COALESCE(active.payload ->> 'delta_incremental', '') = 'true'
FROM ingestion_scopes AS scope
JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE active.is_delta = true
  AND active.status = 'active'
ORDER BY scope.scope_id
`

// InputsQuery reads, for each (scope, delta generation) pair, the rows
// facts.OverlayDeltaBase needs from the delta: its repository fact (the
// changed and deleted paths) and every row, tombstones included, whose stable
// key collides with a base candidate. It runs with QueryExecMode so every
// execution gets a custom plan with a hashed Const array.
const InputsQuery = `
SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
       fact.stable_fact_key, fact.schema_version, fact.collector_kind,
       fact.fencing_token, fact.source_confidence, fact.source_system,
       fact.source_fact_key, COALESCE(fact.source_uri, ''),
       COALESCE(fact.source_record_id, ''), fact.observed_at,
       fact.is_tombstone, fact.payload
FROM unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)
JOIN fact_records AS fact
  ON fact.scope_id = target.scope_id
 AND fact.generation_id = target.generation_id
WHERE fact.fact_kind IN ('repository', 'repositoryFact')
   OR fact.stable_fact_key = ANY($3::text[])
`
