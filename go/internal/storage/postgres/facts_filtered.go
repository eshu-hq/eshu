// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/filters"
)

// listFactsByKindPageSize matches factBatchSize so reducer handlers avoid
// thousands of tiny Postgres round trips while still bounding each hydration
// chunk or cursor page.
const listFactsByKindPageSize = factBatchSize

// allDomainFamilies is the closed 8-family fallback for
// domainFamiliesForFactKinds: when any requested fact kind has no registered
// domain family, the read binds every family so it never errors and never
// drops rows. Order matches allEightFactRecordPartitions.
var allDomainFamilies = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// allDomainFamiliesPredicateLiteral is the SQL literal rendering of
// allDomainFamilies, baked into every facts_filtered.go statement as its
// default partition predicate. The shipped consts must stay valid,
// executable SQL as written: sibling readers reuse them raw, so a format
// verb or empty predicate would be a runtime syntax error outside this
// file. Per-call narrowing replaces exactly this text with the derived
// closed-enum list (unknown kinds keep the full 8, a no-op filter).
const allDomainFamiliesPredicateLiteral = "'code','documentation','cloud_infra','identity_secrets','kubernetes_runtime','supply_chain','operations','reducer_derived'"

// domainFamiliesForFactKinds resolves the distinct domain families for
// cleaned fact kinds in first-seen order, for the facts_filtered partition
// pruning predicate. Any blank or unregistered kind fails closed to the
// full allDomainFamilies slice: the read binds every partition instead of
// erroring, and no second query text is needed.
func domainFamiliesForFactKinds(factKinds []string) []string {
	seen := make(map[string]struct{}, len(factKinds))
	var out []string
	for _, kind := range factKinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			return allDomainFamilies
		}
		if _, dup := seen[family]; !dup {
			seen[family] = struct{}{}
			out = append(out, family)
		}
	}
	if len(out) == 0 {
		return allDomainFamilies
	}
	return out
}

// domainFamilyListLiteral renders families as a closed-enum SQL literal list
// for the facts_filtered partition predicate (#13040): `domain_family IN
// ('code')`. A generic-plan `domain_family = ANY($N::text[])` parameter does
// NOT prune at execution time on Postgres 18 (proven live: all 8 leaves
// scanned), while the baked-in literal prunes at plan time under both auto
// and force_generic_plan. Every value originates from
// facts.DomainFamilyForFactKind or allDomainFamilies, so interpolation is
// injection-safe by construction; anything else fails closed to the full
// 8-family list on the same single query shape.
func domainFamilyListLiteral(families []string) string {
	allowed := func(family string) bool {
		for _, known := range allDomainFamilies {
			if family == known {
				return true
			}
		}
		return false
	}
	quoted := make([]string, 0, len(families))
	for _, family := range families {
		if !allowed(family) {
			return domainFamilyListLiteral(allDomainFamilies)
		}
		quoted = append(quoted, "'"+family+"'")
	}
	if len(quoted) == 0 {
		return domainFamilyListLiteral(allDomainFamilies)
	}
	return strings.Join(quoted, ",")
}

// listFactsByKindQuery loads the first bounded page in one round trip so small
// scope generations (< listFactsByKindPageSize rows) finish in a single query.
const listFactsByKindQuery = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = ANY($3::text[])
  AND domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
LIMIT $4
`

// listFactsByKindTailKeysQuery reads every remaining fact_id after a full
// first page in one scan + sort over fact_records_scope_generation_idx without
// touching TOAST payload columns.
//
// Repeating 500-row keyset cursor pages over (observed_at, fact_id) caused
// PostgreSQL to pick fact_records_scope_generation_idx (descending on
// observed_at and omitting fact_id) plus a top-N heapsort over every matching
// row on every page -- O(N^2 / 500) heap and TOAST reads (#12963). Collecting
// the tail keys once and hydrating bounded chunks via fact_records_pkey keeps
// small generations at one query while making large generations O(N) with exact
// (observed_at ASC, fact_id ASC) order and pre-524 / post-524 compatibility.
const listFactsByKindTailKeysQuery = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = ANY($3::text[])
  AND (observed_at, fact_id) > ($4::timestamptz, $5::text)
  AND domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
`

// hydrateFactsByIDsQuery loads one bounded chunk of fact envelopes by primary
// key. fact_kind is omitted and scope_id/generation_id use empty-string
// concatenation guards (#13013) so PostgreSQL keeps probing fact_records_pkey
// via fact_id = ANY($1::text[]) even under prepared generic plans instead of
// rescanning fact_records_scope_generation_idx on skewed scopes. Sorting each
// chunk by (observed_at ASC, fact_id ASC) preserves global ordering across
// chunks.
const hydrateFactsByIDsQuery = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM fact_records
WHERE fact_id = ANY($1::text[])
  AND (scope_id || '') = $2
  AND (generation_id || '') = $3
  AND domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
`

// The protected impact loader obtains advisory facts from published public
// receipts and derived scan facts from result receipts in the same snapshot.
// This predicate is evaluated on both key discovery and chunk hydration as
// well as direct-scope payload-value pages.
const protectedStaticScopeFactPredicate = `scope_id NOT LIKE 'image://derived/%'
  AND fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package',
                        'vulnerability.affected_product', 'vulnerability.epss_score',
                        'vulnerability.known_exploited')`

var (
	protectedStaticFactsByKindQuery = strings.Replace(listFactsByKindQuery,
		"WHERE scope_id =", "WHERE "+protectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
	protectedStaticFactsByKindTailKeysQuery = strings.Replace(listFactsByKindTailKeysQuery,
		"WHERE scope_id =", "WHERE "+protectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
	protectedStaticHydrateFactsByIDsQuery = strings.Replace(hydrateFactsByIDsQuery,
		"WHERE fact_id =", "WHERE "+protectedStaticScopeFactPredicate+"\n  AND fact_id =", 1)
)

// The first page and the cursor pages are separate statements on purpose.
//
// Every fact in a generation carries the same observed_at, so a page can only
// be bounded by fact_id, and that bound is only usable as an index qual when
// the row comparison is a plain predicate. Folding both cases into one
// statement with `$6::timestamptz IS NULL OR (observed_at, fact_id) > (...)`
// demotes the comparison to a filter under a generic plan -- where prepared
// database/sql statements land -- and makes pagination quadratic (#6154).
const listFactsByKindAndPayloadValueQuery = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = $3
  AND payload ->> $4 = ANY($5::text[])
  AND domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
LIMIT $6
`

const listFactsByKindAndPayloadValueCursorQuery = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = $3
  AND payload ->> $4 = ANY($5::text[])
  AND (observed_at, fact_id) > ($6::timestamptz, $7::text)
  AND domain_family IN (` + allDomainFamiliesPredicateLiteral + `)
ORDER BY observed_at ASC, fact_id ASC
LIMIT $8
`

var (
	protectedStaticFactsByPayloadQuery = strings.Replace(listFactsByKindAndPayloadValueQuery,
		"WHERE scope_id =", "WHERE "+protectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
	protectedStaticFactsByPayloadCursorQuery = strings.Replace(listFactsByKindAndPayloadValueCursorQuery,
		"WHERE scope_id =", "WHERE "+protectedStaticScopeFactPredicate+"\n  AND scope_id =", 1)
)

// ListFactsByKind loads fact envelopes for one scope generation and a bounded
// set of fact kinds, preserving the same stable ordering as ListFacts.
func (s FactStore) ListFactsByKind(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKinds []string,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	factKinds = filters.CleanFactKinds(factKinds)
	if len(factKinds) == 0 {
		return nil, nil
	}
	families := domainFamiliesForFactKinds(factKinds)

	firstPage, err := s.listFactsByKindFirstPage(ctx, scopeID, generationID, factKinds, families)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < listFactsByKindPageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := s.listFactsByKindTailKeys(
		ctx,
		scopeID,
		generationID,
		factKinds,
		last.ObservedAt.UTC(),
		last.FactID,
		families,
	)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := make([]facts.Envelope, 0, len(firstPage)+len(tailIDs))
	loaded = append(loaded, firstPage...)
	for start := 0; start < len(tailIDs); start += listFactsByKindPageSize {
		end := start + listFactsByKindPageSize
		if end > len(tailIDs) {
			end = len(tailIDs)
		}
		chunk, err := s.hydrateFactsByIDs(ctx, tailIDs[start:end], scopeID, generationID, families)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}

	return loaded, nil
}

// ListFactsByKindAndPayloadValue loads one fact kind filtered by a top-level
// JSON payload key whose text value is in the provided allowlist.
func (s FactStore) ListFactsByKindAndPayloadValue(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKind string,
	payloadKey string,
	payloadValues []string,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	factKind = strings.TrimSpace(factKind)
	if s.impactStaticSnapshot && (factKind == "scanner_worker.analysis" || factKind == "scanner_worker.warning" ||
		factKind == "vulnerability.os_package" || factKind == "vulnerability.warning") {
		return nil, fmt.Errorf("protected impact coverage unavailable: target-scoped payload-value read has no scan receipt authority")
	}
	payloadKey = strings.TrimSpace(payloadKey)
	payloadValues = filters.CleanFactKinds(payloadValues)
	if factKind == "" || payloadKey == "" || len(payloadValues) == 0 {
		return nil, nil
	}
	families := domainFamiliesForFactKinds([]string{factKind})

	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := s.listFactsByKindAndPayloadValuePage(
			ctx,
			scopeID,
			generationID,
			factKind,
			payloadKey,
			payloadValues,
			cursorObservedAt,
			cursorFactID,
			families,
		)
		if err != nil {
			return nil, err
		}

		loaded = append(loaded, page...)
		if len(page) < listFactsByKindPageSize {
			return loaded, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

// listFactsByKindFirstPage loads the first bounded page so small scope
// generations finish in a single query without a separate key pass.
func (s FactStore) listFactsByKindFirstPage(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKinds []string,
	families []string,
) ([]facts.Envelope, error) {
	query := listFactsByKindQuery
	if s.impactStaticSnapshot {
		query = protectedStaticFactsByKindQuery
	}

	rows, err := s.database.QueryContext(ctx, strings.Replace(query, allDomainFamiliesPredicateLiteral, domainFamilyListLiteral(families), 1), scopeID, generationID, factKinds, listFactsByKindPageSize)
	if err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, listFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list facts by kind: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}

	return loaded, nil
}

// listFactsByKindTailKeys reads all remaining fact_ids after a full first page
// in stable (observed_at ASC, fact_id ASC) order in one pass without reading
// payload columns.
func (s FactStore) listFactsByKindTailKeys(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKinds []string,
	cursorObservedAt time.Time,
	cursorFactID string,
	families []string,
) ([]string, error) {
	query := listFactsByKindTailKeysQuery
	if s.impactStaticSnapshot {
		query = protectedStaticFactsByKindTailKeysQuery
	}

	rows, err := s.database.QueryContext(
		ctx,
		strings.Replace(query, allDomainFamiliesPredicateLiteral, domainFamilyListLiteral(families), 1),
		scopeID,
		generationID,
		factKinds,
		cursorObservedAt.UTC(),
		cursorFactID,
	)
	if err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var factIDs []string
	for rows.Next() {
		var factID string
		if scanErr := rows.Scan(&factID); scanErr != nil {
			return nil, fmt.Errorf("list facts by kind: %w", scanErr)
		}
		factIDs = append(factIDs, factID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}

	return factIDs, nil
}

// hydrateFactsByIDs loads one bounded chunk of fact envelopes by primary key
// so large reducer inputs avoid both quadratic rescans and long-lived cursors.
func (s FactStore) hydrateFactsByIDs(
	ctx context.Context,
	factIDs []string,
	scopeID string,
	generationID string,
	families []string,
) ([]facts.Envelope, error) {
	query := hydrateFactsByIDsQuery
	if s.impactStaticSnapshot {
		query = protectedStaticHydrateFactsByIDsQuery
	}

	rows, err := s.database.QueryContext(ctx, strings.Replace(query, allDomainFamiliesPredicateLiteral, domainFamilyListLiteral(families), 1), factIDs, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, len(factIDs))
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list facts by kind: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list facts by kind: %w", err)
	}

	return loaded, nil
}

func (s FactStore) listFactsByKindAndPayloadValuePage(
	ctx context.Context,
	scopeID string,
	generationID string,
	factKind string,
	payloadKey string,
	payloadValues []string,
	cursorObservedAt *time.Time,
	cursorFactID string,
	families []string,
) ([]facts.Envelope, error) {
	query := listFactsByKindAndPayloadValueQuery
	if s.impactStaticSnapshot {
		query = protectedStaticFactsByPayloadQuery
	}
	args := []any{
		scopeID,
		generationID,
		factKind,
		payloadKey,
		payloadValues,
		listFactsByKindPageSize,
	}
	if cursorObservedAt != nil {
		query = listFactsByKindAndPayloadValueCursorQuery
		if s.impactStaticSnapshot {
			query = protectedStaticFactsByPayloadCursorQuery
		}
		args = []any{
			scopeID,
			generationID,
			factKind,
			payloadKey,
			payloadValues,
			cursorObservedAt.UTC(),
			cursorFactID,
			listFactsByKindPageSize,
		}
	}

	rows, err := s.database.QueryContext(ctx, strings.Replace(query, allDomainFamiliesPredicateLiteral, domainFamilyListLiteral(families), 1), args...)
	if err != nil {
		return nil, fmt.Errorf("list facts by kind and payload value: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, listFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list facts by kind and payload value: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list facts by kind and payload value: %w", err)
	}

	return loaded, nil
}
