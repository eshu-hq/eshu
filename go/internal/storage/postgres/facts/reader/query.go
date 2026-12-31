// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// factColumns is pgshared.FactEnvelopeSelectColumns, alias-qualified. The
// column order is the one backfill.ScanFactEnvelope scans.
const factColumns = `
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload`

// liveKindPredicate is shared by every statement: the baked-in family literal
// lets Postgres prune fact_records to one partition at plan time (a bound
// domain_family = ANY($n) does not prune on generic plans), and the literal
// is_tombstone = FALSE is what makes fact_records_active_fact_kind_idx
// eligible.
const liveKindPredicate = `fact.domain_family IN (` + pgshared.AllDomainFamiliesPredicateLiteral + `)
  AND fact.fact_kind = $1
  AND fact.is_tombstone = FALSE`

// activeFactsByKindQuery reads one fact_kind from the active generation of
// every scope, one keyset page at a time. fact_records_active_fact_kind_idx
// drives the read in (scope_id, generation_id, observed_at, fact_id) order,
// which is the ORDER BY, so a page needs no sort when the planner keeps the
// index order. The scope's active pointer and the generation's active status
// are checked per candidate row by primary-key subqueries: a join form lets
// the planner start from the scopes and probe fact_records_scope_generation_idx
// per scope, which leaves the new index unused.
//
// Every page, including the first, binds a cursor: the first page binds the
// empty sentinel, which sorts before every real key, so one statement serves
// all pages and the row-compare bound is always an index condition.
const activeFactsByKindQuery = `
SELECT` + factColumns + `
FROM fact_records AS fact
WHERE ` + liveKindPredicate + `
  AND (fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id)
      > ($2::text, $3::text, $4::timestamptz, $5::text)
  AND fact.generation_id = (
      SELECT scope.active_generation_id
      FROM ingestion_scopes AS scope
      WHERE scope.scope_id = fact.scope_id)
  AND 'active' = (
      SELECT generation.status
      FROM scope_generations AS generation
      WHERE generation.generation_id = fact.generation_id
        AND generation.scope_id = fact.scope_id)
ORDER BY fact.scope_id ASC, fact.generation_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $6
`

// baseFactsByKindQuery reads one fact_kind from the candidate delta-base
// generations of delta-active scopes, with the same keyset and ordering as the
// active read. $7 and $8 are parallel arrays of (scope_id, generation_id)
// candidate pairs taken from overlay.Target.BaseCandidates, which the delta
// target lookup already limited to activated full generations at the union-base
// commit, so no further generation predicate is needed.
const baseFactsByKindQuery = `
SELECT` + factColumns + `
FROM unnest($7::text[], $8::text[]) AS candidate(scope_id, generation_id)
JOIN fact_records AS fact
  ON fact.scope_id = candidate.scope_id
 AND fact.generation_id = candidate.generation_id
WHERE ` + liveKindPredicate + `
  AND (fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id)
      > ($2::text, $3::text, $4::timestamptz, $5::text)
ORDER BY fact.scope_id ASC, fact.generation_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $6
`

// scopeFactsByKindQuery reads one fact_kind of one scope generation, one
// keyset page at a time, in (observed_at, fact_id) order, which is the index
// order once fact_kind, scope_id and generation_id are fixed.
const scopeFactsByKindQuery = `
SELECT` + factColumns + `
FROM fact_records AS fact
WHERE ` + liveKindPredicate + `
  AND fact.scope_id = $2
  AND fact.generation_id = $3
  AND (fact.observed_at, fact.fact_id) > ($4::timestamptz, $5::text)
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $6
`

func narrowed(query string, kind string) string {
	return pgshared.NarrowDomainFamilyPredicate(query, pgshared.DomainFamiliesForFactKinds([]string{kind}))
}

// activeQuery, baseQuery and scopeQuery return the page statements with the
// partition predicate narrowed to kind's family.
func activeQuery(kind string) string { return narrowed(activeFactsByKindQuery, kind) }
func baseQuery(kind string) string   { return narrowed(baseFactsByKindQuery, kind) }
func scopeQuery(kind string) string  { return narrowed(scopeFactsByKindQuery, kind) }
