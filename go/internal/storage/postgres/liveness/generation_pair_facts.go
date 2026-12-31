// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"
	"fmt"
	"strings"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

const (
	allDomainFamiliesPredicateLiteral = pgshared.AllDomainFamiliesPredicateLiteral
	protectedStaticScopeFactPredicate = pgshared.ProtectedStaticScopeFactPredicate
)

func domainFamiliesForFactKinds(factKinds []string) []string {
	return pgshared.DomainFamiliesForFactKinds(factKinds)
}

func narrowDomainFamilyPredicate(query string, families []string) string {
	return pgshared.NarrowDomainFamilyPredicate(query, families)
}

func scanFactEnvelopeRows(rows db.Rows, capacity int, errPrefix string) ([]facts.Envelope, error) {
	loaded := make([]facts.Envelope, 0, capacity)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", errPrefix, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", errPrefix, err)
	}
	return loaded, nil
}

// listFactsByKindForScopeGenerationsQuery reads one fact kind for many
// (scope, generation) pairs in a single statement (#13036). The pairs arrive
// as two ordinality-tagged text arrays; each pair probes fact_records through
// the scope-generation index on the one partition leaf the closed-enum
// domain_family literal leaves standing (narrowDomainFamilyPredicate, the
// facts_filtered.go contract: known kinds narrow to their single family,
// unknown kinds keep all eight). Ordering by pair ordinality, then the
// ListFactsByKind stable (observed_at, fact_id) order, keeps each pair's
// rows contiguous in pair order so the caller can walk groups exactly as it
// walked the serial per-pair reads this replaces. There is deliberately no
// LIMIT — a pair with more rows than one ListFactsByKind page returns them
// all, matching that read's unbounded tail — and no tombstone filter, and an
// empty generation_id matches by empty-string equality, all like
// ListFactsByKind.
const listFactsByKindForScopeGenerationsQuery = `
SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
       fact.stable_fact_key, fact.schema_version, fact.collector_kind,
       fact.fencing_token, fact.source_confidence, fact.source_system,
       fact.source_fact_key, COALESCE(fact.source_uri, ''),
       COALESCE(fact.source_record_id, ''), fact.observed_at,
       fact.is_tombstone, fact.payload
FROM UNNEST($1::text[], $2::text[]) WITH ORDINALITY AS pair(scope_id, generation_id, ord)
CROSS JOIN LATERAL (
    SELECT fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
           schema_version, collector_kind, fencing_token, source_confidence,
           source_system, source_fact_key, source_uri, source_record_id,
           observed_at, is_tombstone, payload
    FROM fact_records
    WHERE domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
      AND scope_id = pair.scope_id
      AND generation_id = pair.generation_id
      AND fact_kind = $3
) AS fact
ORDER BY pair.ord ASC, fact.observed_at ASC, fact.fact_id ASC
`

// ListFactsByKindForScopeGenerationsQuery is the shipped batched pair-read SQL.
const ListFactsByKindForScopeGenerationsQuery = listFactsByKindForScopeGenerationsQuery

// AllDomainFamiliesPredicateLiteral is the closed 8-family SQL literal used by
// the batched pair read.
const AllDomainFamiliesPredicateLiteral = allDomainFamiliesPredicateLiteral

// protectedStaticFactsByScopeGenerationsQuery splices the protected static
// scope predicate inside the lateral subquery, mirroring
// protectedStaticFactsByKindQuery: under the impact static snapshot the
// batched read carries the same derived-scope and advisory-kind exclusions
// as the per-pair read, with no payload-value refusal (this read has no
// payload predicate to refuse).
var protectedStaticFactsByScopeGenerationsQuery = strings.Replace(
	listFactsByKindForScopeGenerationsQuery,
	"WHERE domain_family IN",
	"WHERE "+protectedStaticScopeFactPredicate+"\n      AND domain_family IN",
	1,
)

// ListFactsByKindForScopeGenerations loads one fact kind for many scope
// generations in one statement, returning rows grouped by pair in the order
// pairs were given, each group in the stable (observed_at, fact_id) order
// ListFactsByKind returns — so concatenating the groups is byte-identical to
// calling ListFactsByKind once per pair and appending. Empty pairs or a
// blank fact kind return (nil, nil) without querying.
func ListFactsByKindForScopeGenerations(
	ctx context.Context,
	database db.ExecQueryer,
	impactStaticSnapshot bool,
	pairs []factload.ScopeGenerationPair,
	factKind string,
) ([]facts.Envelope, error) {
	factKind = strings.TrimSpace(factKind)
	if len(pairs) == 0 || factKind == "" {
		return nil, nil
	}
	if database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	scopeIDs := make([]string, 0, len(pairs))
	generationIDs := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		scopeIDs = append(scopeIDs, pair.ScopeID)
		generationIDs = append(generationIDs, pair.GenerationID)
	}

	query := listFactsByKindForScopeGenerationsQuery
	if impactStaticSnapshot {
		query = protectedStaticFactsByScopeGenerationsQuery
	}
	families := domainFamiliesForFactKinds([]string{factKind})

	rows, err := database.QueryContext(ctx, narrowDomainFamilyPredicate(query, families), scopeIDs, generationIDs, factKind)
	if err != nil {
		return nil, fmt.Errorf("list facts by kind for scope generations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanFactEnvelopeRows(rows, len(pairs), "list facts by kind for scope generations")
}

// allDomainFamiliesForTest is the closed family list used by live plan proofs.
var allDomainFamiliesForTest = pgshared.AllDomainFamilies
