// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ListActiveCrossplaneXRDFactsQuery loads active content_entity facts whose
// entity_type or entity_kind is CrossplaneXRD across every scope's currently
// active generation.
const ListActiveCrossplaneXRDFactsQuery = `
SELECT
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
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND (
    fact.payload->>'entity_type' = 'CrossplaneXRD'
    OR fact.payload->>'entity_kind' = 'CrossplaneXRD'
  )
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    $1::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// ListActiveCrossplaneClaimCandidateFactsQuery loads one scope's active
// K8sResource content_entity facts: the Claim candidates of the Crossplane
// SATISFIED_BY correlation.
const ListActiveCrossplaneClaimCandidateFactsQuery = `
SELECT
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
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.scope_id = $1
  AND fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND (
    fact.payload->>'entity_type' = 'K8sResource'
    OR fact.payload->>'entity_kind' = 'K8sResource'
  )
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    $2::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($2::timestamptz, $3::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// Placeholders where derived Crossplane base-candidate texts bind candidate
// base generation IDs.
const (
	// CrossplaneXRDDeltaOverlayScopeParam binds candidate base generation IDs on the XRD base query.
	CrossplaneXRDDeltaOverlayScopeParam = 4
	// CrossplaneClaimDeltaOverlayScopeParam binds candidate base generation IDs on the claim base query.
	CrossplaneClaimDeltaOverlayScopeParam = 5
	// CrossplaneCompositionDeltaOverlayScopeParam binds candidate base generation IDs on the composition base query.
	CrossplaneCompositionDeltaOverlayScopeParam = 5
)

// CrossplaneClaimQueryExecMode pins a custom plan on every page of the claim
// and composition texts so PostgreSQL keeps partial/keyset index plans.
const CrossplaneClaimQueryExecMode = pgx.QueryExecModeCacheDescribe

// Closed read label values for eshu_dp_crossplane_satisfied_by_read_delta_union_total.
const (
	// CrossplaneSatisfiedByReadXRD labels the cross-scope XRD leg.
	CrossplaneSatisfiedByReadXRD = "xrd"
	// CrossplaneSatisfiedByReadClaim labels the scope-local Claim leg.
	CrossplaneSatisfiedByReadClaim = "claim"
	// CrossplaneSatisfiedByReadComposition labels the scope-local Composition leg.
	CrossplaneSatisfiedByReadComposition = "composition"
)

// CrossplaneCompositionOverlayFunc loads one scope's delta-overlaid
// CrossplaneComposition candidates inside an existing overlay Snapshot.
type CrossplaneCompositionOverlayFunc func(ctx context.Context, snapshot *overlay.Snapshot, scopeID string) ([]facts.Envelope, error)

// ListActiveCrossplaneXRDFacts loads active CrossplaneXRD content_entity facts
// with refusal-aware delta overlay under one read-only repeatable-read
// snapshot.
func ListActiveCrossplaneXRDFacts(ctx context.Context, env Env) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	var loaded []facts.Envelope
	err := overlay.WithSnapshot(ctx, env.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		var err error
		loaded, err = ListCrossplaneXRDOverlay(ctx, snapshot)
		return err
	})
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

// ListActiveCrossplaneSatisfiedByFacts loads everything one Crossplane
// SATISFIED_BY materialization of scopeID resolves (Claims, Compositions via
// loadCompositions, and cross-scope XRDs) under one read-only repeatable-read
// snapshot sharing a single delta-target lookup.
func ListActiveCrossplaneSatisfiedByFacts(
	ctx context.Context,
	env Env,
	scopeID string,
	loadCompositions CrossplaneCompositionOverlayFunc,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	var loaded []facts.Envelope
	err := overlay.WithSnapshot(ctx, env.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		claims, err := ListCrossplaneClaimOverlay(ctx, snapshot, scopeID)
		if err != nil {
			return err
		}
		var compositions []facts.Envelope
		if loadCompositions != nil {
			compositions, err = loadCompositions(ctx, snapshot, scopeID)
			if err != nil {
				return err
			}
		}
		xrds, err := ListCrossplaneXRDOverlay(ctx, snapshot)
		if err != nil {
			return err
		}
		loaded = append(claims, compositions...)
		loaded = append(loaded, xrds...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

// ListCrossplaneXRDOverlay reads every scope's active XRDs plus, for each
// delta-active scope with a baseline, the XRDs of its base the delta did not
// override, delete, or touch.
func ListCrossplaneXRDOverlay(ctx context.Context, snapshot *overlay.Snapshot) ([]facts.Envelope, error) {
	snapEnv := snapshot.Env()
	sink := CrossplaneDeltaOverlayTelemetry(snapEnv.Instruments, CrossplaneSatisfiedByReadXRD)
	baseQuery, err := overlay.DeriveBaseQuery(ListActiveCrossplaneXRDFactsQuery, CrossplaneXRDDeltaOverlayScopeParam)
	if err != nil {
		return nil, err
	}
	active, err := ListCrossplaneFactPages(ctx, snapEnv.DB, "list active crossplane xrd facts", ListActiveCrossplaneXRDFactsQuery, nil, nil)
	if err != nil {
		return nil, err
	}
	targets, err := snapshot.DeltaTargets(ctx)
	if err != nil {
		overlay.RecordFailure(ctx, sink)
		return nil, err
	}
	var base []facts.Envelope
	if baseGenerations, scan := overlay.BaseGenerations(targets); scan {
		base, err = ListCrossplaneFactPages(ctx, snapEnv.DB, "list delta base crossplane xrd facts", baseQuery, nil, nil, baseGenerations)
		if err != nil {
			overlay.RecordFailure(ctx, sink)
			return nil, err
		}
	}
	loaded, refusals, err := overlay.BaseWithRefusals(ctx, snapEnv, sink, targets, active, base)
	if err != nil {
		return nil, err
	}
	if err := overlay.CrossplaneRefusal(CrossplaneSatisfiedByReadXRD, refusals); err != nil {
		return nil, err
	}
	return loaded, nil
}

// ListCrossplaneClaimOverlay reads scopeID's active Claim candidates plus,
// when scopeID itself is delta-active with a baseline, the candidates of its
// base the delta did not override, delete, or touch.
func ListCrossplaneClaimOverlay(ctx context.Context, snapshot *overlay.Snapshot, scopeID string) ([]facts.Envelope, error) {
	snapEnv := snapshot.Env()
	sink := CrossplaneDeltaOverlayTelemetry(snapEnv.Instruments, CrossplaneSatisfiedByReadClaim)
	baseQuery, err := overlay.DeriveBaseQuery(ListActiveCrossplaneClaimCandidateFactsQuery, CrossplaneClaimDeltaOverlayScopeParam)
	if err != nil {
		return nil, err
	}
	execMode := []any{CrossplaneClaimQueryExecMode}
	scopeArgs := []any{scopeID}
	active, err := ListCrossplaneFactPages(ctx, snapEnv.DB, "list active crossplane claim facts", ListActiveCrossplaneClaimCandidateFactsQuery, execMode, scopeArgs)
	if err != nil {
		return nil, err
	}
	targets, err := snapshot.DeltaTargets(ctx)
	if err != nil {
		overlay.RecordFailure(ctx, sink)
		return nil, err
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(target overlay.Target) bool {
		return target.ScopeID != scopeID
	})
	var base []facts.Envelope
	if baseGenerations, scan := overlay.BaseGenerations(targets); scan {
		base, err = ListCrossplaneFactPages(ctx, snapEnv.DB, "list delta base crossplane claim facts", baseQuery, execMode, scopeArgs, baseGenerations)
		if err != nil {
			overlay.RecordFailure(ctx, sink)
			return nil, err
		}
	}
	loaded, refusals, err := overlay.BaseWithRefusals(ctx, snapEnv, sink, targets, active, base)
	if err != nil {
		return nil, err
	}
	if err := overlay.CrossplaneRefusal(CrossplaneSatisfiedByReadClaim, refusals); err != nil {
		return nil, err
	}
	return loaded, nil
}

// ListCrossplaneFactPages runs one Crossplane reader text through every keyset
// page. mode, when set, is the pgx exec mode argument; lead binds before the
// cursor and page size; extra binds after them on every page.
func ListCrossplaneFactPages(
	ctx context.Context,
	queryer db.Queryer,
	label string,
	query string,
	mode []any,
	lead []any,
	extra ...any,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listCrossplaneFactsPage(ctx, queryer, label, query, slices.Concat(mode, lead), cursorObservedAt, cursorFactID, extra)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func listCrossplaneFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	label string,
	query string,
	lead []any,
	cursorObservedAt *time.Time,
	cursorFactID string,
	extra []any,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	args := slices.Concat(lead, []any{cursor, cursorFactID, pgshared.ListFactsByKindPageSize}, extra)
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("%s: %w", label, scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}

	return loaded, nil
}

// CrossplaneDeltaOverlayTelemetry builds the overlay Telemetry sink for one
// Crossplane SATISFIED_BY leg (xrd, claim, or composition).
func CrossplaneDeltaOverlayTelemetry(instruments *telemetry.Instruments, read string) overlay.Telemetry {
	sink := overlay.Telemetry{
		Read:      read,
		Subject:   "crossplane satisfied-by read",
		SpanEvent: "crossplane_satisfied_by_read.delta_union",
	}
	if instruments != nil {
		sink.Counter = instruments.CrossplaneSatisfiedByReadDeltaUnion
	}
	return sink
}

// CrossplaneRedriveDeltaBaseGenerations returns the candidate base generation
// IDs the Crossplane redrive sweep's delta-base leg can reach.
func CrossplaneRedriveDeltaBaseGenerations(ctx context.Context, env Env) ([]string, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	targets, err := overlay.ReadTargets(ctx, env.DB)
	if err != nil {
		return nil, err
	}
	baseGenerations, _ := overlay.BaseGenerations(targets)
	return baseGenerations, nil
}

// ListCrossplaneRedriveDeltaBaseTargetScopes runs one page of the Crossplane
// redrive delta-base leg derived from crossplanestore.ListCrossplaneRedriveTargetScopesQuery.
func ListCrossplaneRedriveDeltaBaseTargetScopes(
	ctx context.Context,
	env Env,
	page crossplanestore.CrossplaneRedriveTargetPage,
	baseGenerations []string,
) ([]crossplanestore.CrossplaneRedriveTargetScope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if len(baseGenerations) == 0 {
		return nil, nil
	}
	query, err := overlay.DeriveBaseQuery(crossplanestore.ListCrossplaneRedriveTargetScopesQuery, crossplanestore.CrossplaneRedriveDeltaBaseGenerationParam)
	if err != nil {
		return nil, err
	}
	return crossplanestore.QueryCrossplaneRedriveTargetScopes(ctx, env.DB,
		"list crossplane redrive delta base target scopes", query,
		slices.Concat(page.QueryArgs(), []any{baseGenerations})...)
}
