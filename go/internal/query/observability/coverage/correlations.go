// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

const observabilityCoverageCorrelationFactKind = "reducer_observability_coverage_correlation"

// ObservabilityCorrelationStore reads reducer-owned observability
// coverage correlations: which monitored cloud resources or services have
// observability coverage (alarms, dashboards, log groups, traces) versus which
// are gaps.
type ObservabilityCorrelationStore interface {
	ListObservabilityCoverageCorrelations(context.Context, CorrelationFilter) ([]CorrelationRow, error)
}

// CorrelationFilter bounds coverage reads to a concrete
// scope, provider, coverage signal class, observability object, monitored
// target resource, or target service. At least one anchor is required so reads
// never fan out across the whole fact store.
type CorrelationFilter struct {
	ScopeID                string
	Provider               string
	CoverageSignal         string
	ObservabilityObjectRef string
	TargetUID              string
	TargetServiceRef       string
	Outcome                string
	CoverageStatus         string
	SourceClass            string
	ResourceClass          string
	AfterCorrelationID     string
	Limit                  int
	// AllScopes, AllowedRepositoryIDs, and AllowedScopeIDs carry the #5167
	// access-scoping bound. reducer_observability_coverage_correlation facts
	// are keyed by ingestion scope_id; hasScope() only requires SOME anchor
	// (provider, coverage_signal, target_uid, ...), so an unscoped filter
	// would otherwise fan out across every tenant's scope. When AllScopes is
	// false, rows are additionally restricted to
	// fact.scope_id = ANY(AllowedRepositoryIDs) OR
	// fact.scope_id = ANY(AllowedScopeIDs); listCorrelations short-circuits to
	// an empty page without a query when a scoped caller holds no grants,
	// matching the #5137 LiveActivityStore precedent.
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// CorrelationRow is one durable observability coverage
// correlation fact. It carries IDs, classifications, and the six-outcome
// decision only; no metric values or dashboard body JSON are surfaced, so the
// "no health assertions from telemetry values" contract holds structurally.
type CorrelationRow struct {
	CorrelationID          string
	Provider               string
	CoverageSignal         string
	ObservabilityObjectRef string
	ObservabilityUID       string
	TargetUID              string
	TargetServiceRef       string
	Outcome                string
	Reason                 string
	CoverageStatus         string
	ProvenanceOnly         bool
	ResolutionMode         string
	SourceClass            string
	SourceClasses          []string
	SourceKind             string
	SourceKinds            []string
	SourceOutcome          string
	SourceOutcomes         []string
	ResourceClass          string
	FreshnessState         string
	CandidateTargetUIDs    []string
	EvidenceFactIDs        []string
}

// CorrelationQueryer is the database/sql surface PostgresCorrelationStore
// reads through; *sql.DB satisfies it.
type CorrelationQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// PostgresCorrelationStore reads active observability
// coverage correlation facts from Postgres using bounded payload predicates.
type PostgresCorrelationStore struct {
	DB     CorrelationQueryer
	reader db.Queryer
}

// NewPostgresCorrelationStore creates the Postgres-backed
// observability coverage correlation read model.
func NewPostgresCorrelationStore(
	db CorrelationQueryer,
) PostgresCorrelationStore {
	return PostgresCorrelationStore{DB: db}
}

// NewPostgresCorrelationStoreWithReadStore routes correlation reads through a
// guarded query-only connection.
func NewPostgresCorrelationStoreWithReadStore(reader db.Queryer) PostgresCorrelationStore {
	return PostgresCorrelationStore{reader: reader}
}

type sqlCorrelationQueryer struct{ inner CorrelationQueryer }

func (q sqlCorrelationQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.inner.QueryContext(ctx, query, args...)
}

func (s PostgresCorrelationStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return sqlCorrelationQueryer{inner: s.DB}
}

// ListObservabilityCoverageCorrelations returns one bounded page of active
// reducer observability coverage correlation facts.
func (s PostgresCorrelationStore) ListObservabilityCoverageCorrelations(
	ctx context.Context,
	filter CorrelationFilter,
) ([]CorrelationRow, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("observability coverage correlation database is required")
	}
	if !filter.hasScope() {
		return nil, fmt.Errorf("scope_id, provider, coverage_signal, observability_object_ref, target_uid, or target_service_ref is required")
	}
	if filter.Limit <= 0 || filter.Limit > observabilityCoverageCorrelationMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d", observabilityCoverageCorrelationMaxLimit)
	}
	// Defense in depth (#5167, mirrors #5137 ReadLiveActivity): a scoped
	// caller with no granted repository or ingestion scope gets zero rows
	// without a query, even if a caller forgot the empty-grant short-circuit
	// in listCorrelations.
	if !filter.AllScopes && len(filter.AllowedRepositoryIDs) == 0 && len(filter.AllowedScopeIDs) == 0 {
		return nil, nil
	}

	query := listObservabilityCoverageCorrelationsQuery
	args := []any{
		observabilityCoverageCorrelationFactKind,
		filter.ScopeID,
		filter.Provider,
		filter.CoverageSignal,
		filter.ObservabilityObjectRef,
		filter.TargetUID,
		filter.TargetServiceRef,
		filter.Outcome,
		filter.CoverageStatus,
		filter.SourceClass,
		filter.ResourceClass,
		filter.AfterCorrelationID,
		filter.Limit,
	}
	if !filter.AllScopes {
		query = listObservabilityCoverageCorrelationsScopedQuery
		args = append(args, array.Of(filter.AllowedRepositoryIDs), array.Of(filter.AllowedScopeIDs))
	}
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list observability coverage correlations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]CorrelationRow, 0, filter.Limit)
	for rows.Next() {
		var factID string
		var payloadBytes []byte
		if err := rows.Scan(&factID, &payloadBytes); err != nil {
			return nil, fmt.Errorf("list observability coverage correlations: %w", err)
		}
		row, err := decodeObservabilityCoverageCorrelationRow(factID, payloadBytes)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list observability coverage correlations: %w", err)
	}
	return out, nil
}

const listObservabilityCoverageCorrelationsQuery = `
SELECT fact.fact_id, fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = $1
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND ($2 = '' OR fact.scope_id = $2)
  AND ($3 = '' OR fact.payload->>'provider' = $3)
  AND ($4 = '' OR fact.payload->>'coverage_signal' = $4)
  AND ($5 = '' OR fact.payload->>'observability_object_ref' = $5)
  AND ($6 = '' OR fact.payload->>'target_uid' = $6)
  AND ($7 = '' OR fact.payload->>'target_service_ref' = $7)
  AND ($8 = '' OR fact.payload->>'outcome' = $8)
  AND ($9 = '' OR fact.payload->>'coverage_status' = $9)
  AND ($10 = '' OR fact.payload->>'source_class' = $10 OR fact.payload->'source_classes' ? $10)
  AND ($11 = '' OR fact.payload->>'resource_class' = $11)
  AND ($12 = '' OR fact.fact_id > $12)
ORDER BY fact.fact_id ASC
LIMIT $13
`

// listObservabilityCoverageCorrelationsScopedQuery is
// listObservabilityCoverageCorrelationsQuery with an additional #5167
// access-scoping predicate: rows are restricted to the scoped caller's
// granted repositories/ingestion scopes. Bound only when filter.AllScopes is
// false (see CorrelationFilter's doc comment).
const listObservabilityCoverageCorrelationsScopedQuery = `
SELECT fact.fact_id, fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = $1
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND ($2 = '' OR fact.scope_id = $2)
  AND ($3 = '' OR fact.payload->>'provider' = $3)
  AND ($4 = '' OR fact.payload->>'coverage_signal' = $4)
  AND ($5 = '' OR fact.payload->>'observability_object_ref' = $5)
  AND ($6 = '' OR fact.payload->>'target_uid' = $6)
  AND ($7 = '' OR fact.payload->>'target_service_ref' = $7)
  AND ($8 = '' OR fact.payload->>'outcome' = $8)
  AND ($9 = '' OR fact.payload->>'coverage_status' = $9)
  AND ($10 = '' OR fact.payload->>'source_class' = $10 OR fact.payload->'source_classes' ? $10)
  AND ($11 = '' OR fact.payload->>'resource_class' = $11)
  AND ($12 = '' OR fact.fact_id > $12)
  AND (fact.scope_id = ANY($14) OR fact.scope_id = ANY($15))
ORDER BY fact.fact_id ASC
LIMIT $13
`

func (f CorrelationFilter) hasScope() bool {
	return f.ScopeID != "" ||
		f.Provider != "" ||
		f.CoverageSignal != "" ||
		f.ObservabilityObjectRef != "" ||
		f.TargetUID != "" ||
		f.TargetServiceRef != ""
}

func decodeObservabilityCoverageCorrelationRow(
	factID string,
	payloadBytes []byte,
) (CorrelationRow, error) {
	payload, err := payloadstore.UnmarshalFactPayload(payloadBytes)
	if err != nil {
		return CorrelationRow{}, fmt.Errorf("decode observability coverage correlation: %w", err)
	}
	return CorrelationRow{
		CorrelationID:          factID,
		Provider:               querycontract.StringVal(payload, "provider"),
		CoverageSignal:         querycontract.StringVal(payload, "coverage_signal"),
		ObservabilityObjectRef: querycontract.StringVal(payload, "observability_object_ref"),
		ObservabilityUID:       querycontract.StringVal(payload, "observability_resource_uid"),
		TargetUID:              querycontract.StringVal(payload, "target_uid"),
		TargetServiceRef:       querycontract.StringVal(payload, "target_service_ref"),
		Outcome:                querycontract.StringVal(payload, "outcome"),
		Reason:                 querycontract.StringVal(payload, "reason"),
		CoverageStatus:         querycontract.StringVal(payload, "coverage_status"),
		ProvenanceOnly:         querycontract.BoolVal(payload, "provenance_only"),
		ResolutionMode:         querycontract.StringVal(payload, "resolution_mode"),
		SourceClass:            querycontract.StringVal(payload, "source_class"),
		SourceClasses:          querycontract.StringSliceVal(payload, "source_classes"),
		SourceKind:             querycontract.StringVal(payload, "source_kind"),
		SourceKinds:            querycontract.StringSliceVal(payload, "source_kinds"),
		SourceOutcome:          querycontract.StringVal(payload, "source_outcome"),
		SourceOutcomes:         querycontract.StringSliceVal(payload, "source_outcomes"),
		ResourceClass:          querycontract.StringVal(payload, "resource_class"),
		FreshnessState:         querycontract.StringVal(payload, "freshness_state"),
		CandidateTargetUIDs:    querycontract.StringSliceVal(payload, "candidate_target_uids"),
		EvidenceFactIDs:        querycontract.StringSliceVal(payload, "evidence_fact_ids"),
	}, nil
}
