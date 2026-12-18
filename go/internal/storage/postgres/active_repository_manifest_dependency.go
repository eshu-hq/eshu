// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// RepositoryManifestFreshness is the generation state behind one
// repository-scoped manifest dependency read. A repository with an active
// generation but no manifest rows returns an empty page with ScopeFound true
// and the active generation identified, not an error; an unknown scope
// returns the same empty page shape with ScopeFound false.
type RepositoryManifestFreshness struct {
	ScopeFound           bool
	ActiveGenerationID   string
	GenerationStatus     string
	GenerationObservedAt time.Time
}

// repositoryManifestFreshnessQuery resolves the freshness behind one
// repository-scoped read: the scope's active generation and that
// generation's status. It runs inside the read's snapshot, so the freshness
// and the rows observe the same generations.
const repositoryManifestFreshnessQuery = `
SELECT COALESCE(scope.active_generation_id, ''),
       COALESCE(generation.status, ''),
       generation.observed_at
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
WHERE scope.scope_id = $1
`

// ListActiveRepositoryManifestDependencyFacts loads one bounded page of the
// active, non-tombstoned git manifest dependency entities of one repository
// (#10660), for query serving. It reads the same active-generation rows
// through the same delta-overlay snapshot as the reducer's pair-probe read:
// the active page and the derived base pages share the caller's keyset
// cursor and fetch bound, overlay with the refusal-aware rule, and merge in
// (observed_at, fact_id) order.
//
// includeDev selects the dependency scope: false (the default) returns only
// runtime dependencies; true also returns dev and test dependencies (#10660
// arbiter ruling). The filter is a SQL predicate, so the bounded page and
// keyset cursor stay correct under either flag.
//
// fetchLimit is the store's +1 lookahead bound: the caller passes its page
// limit plus one and derives truncation from the raw fetched count, never
// refetching. The read is refusal-aware like the retracting consumers'
// (#10109): a refused base fails with ManifestDeltaBaseRefusedError and
// refused true, never a silent delta-only page. A failed retention-probe
// statement fails with refused false so the caller retries.
func (s FactStore) ListActiveRepositoryManifestDependencyFacts(
	ctx context.Context,
	scopeID string,
	cursorObservedAt *time.Time,
	cursorFactID string,
	fetchLimit int,
	includeDev bool,
) ([]facts.Envelope, RepositoryManifestFreshness, bool, error) {
	var freshness RepositoryManifestFreshness
	if s.database == nil {
		return nil, freshness, false, fmt.Errorf("fact store database is required")
	}
	if scopeID == "" {
		return nil, freshness, false, nil
	}
	if fetchLimit < 1 {
		return nil, freshness, false, fmt.Errorf("repository manifest dependency fetch limit is required")
	}

	rawQuery := listActiveRepositoryManifestDependencyFactsQuery
	baseQuery, err := deriveDeltaOverlayBaseQuery(rawQuery, repositoryManifestDeltaOverlayScopeParam)
	if err != nil {
		return nil, freshness, false, err
	}
	if rawQuery, err = s.protectedImpactStaticFactSQL(rawQuery); err != nil {
		return nil, freshness, false, err
	}
	if baseQuery, err = s.protectedImpactStaticFactSQL(baseQuery); err != nil {
		return nil, freshness, false, err
	}
	// One read-only repeatable-read snapshot keeps the active page, the
	// delta-target lookup, the base page, the freshness lookup, and the
	// overlay inputs on the same active generations (#9991).
	started := time.Now()
	var loaded []facts.Envelope
	var refusals []deltaOverlayRefusal
	activeRows := 0
	sink := s.manifestDeltaOverlayTelemetry(manifestDependencyReadLabel(rawQuery))
	err = s.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		reader := snapshot.store
		active, err := reader.listActiveRepositoryManifestDependencyFactsPage(
			ctx, rawQuery, scopeID, cursorObservedAt, cursorFactID, fetchLimit, includeDev)
		if err != nil {
			return err
		}
		activeRows = len(active)
		targets, err := snapshot.deltaTargets(ctx)
		if err != nil {
			reader.recordDeltaOverlayFailure(ctx, sink)
			return err
		}
		var base []facts.Envelope
		if baseGenerations, scan := deltaOverlayBaseGenerations(targets); scan {
			base, err = reader.listActiveRepositoryManifestDependencyFactsPage(
				ctx, baseQuery, scopeID, cursorObservedAt, cursorFactID, fetchLimit, includeDev, baseGenerations)
			if err != nil {
				reader.recordDeltaOverlayFailure(ctx, sink)
				return err
			}
		}
		freshness, err = reader.repositoryManifestFreshness(ctx, scopeID)
		if err != nil {
			return err
		}
		loaded, refusals, err = reader.overlayDeltaBaseWithRefusals(ctx, sink, targets, active, base)
		return err
	})
	if err != nil {
		return nil, freshness, false, err
	}
	s.recordManifestDependencyRead(ctx, rawQuery, started, activeRows)
	// The refusing read never serves delta-only rows: a retracting consumer
	// must fail before its retract, and a serving read must not present a
	// partial union as the repository's complete manifest. A retryable probe
	// failure returns refused false so the caller retries instead of
	// treating it as a lost base.
	if rerr := manifestDeltaOverlayRefusal(manifestDependencyReadLabel(rawQuery), refusals); rerr != nil {
		var refusal *ManifestDeltaBaseRefusedError
		if errors.As(rerr, &refusal) {
			return nil, freshness, true, rerr
		}
		return nil, freshness, false, rerr
	}
	if len(loaded) > fetchLimit {
		loaded = loaded[:fetchLimit]
	}
	return loaded, freshness, false, nil
}

// ListActivePackageManifestDependencyFactsByScopes loads all active,
// non-tombstoned git manifest dependency facts (including dev/test
// dependencies) for the named repository scopes (#12989).
//
// It reuses listActiveRepositoryManifestDependencyFactsQuery (the #10660
// scope-first indexed query) with includeDev=true and keyset pagination across
// each deduplicated scope under one repeatable-read delta-overlay snapshot.
// Like ListActivePackageManifestDependencyFacts (and unlike the serving
// ListActiveRepositoryManifestDependencyFacts), a refused delta base is
// counted and logged while keeping delta-only rows rather than failing the
// caller (#10193).
func (s FactStore) ListActivePackageManifestDependencyFactsByScopes(
	ctx context.Context,
	scopeIDs []string,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	uniqueScopes := uniqueSortedNonBlankStrings(scopeIDs)
	if len(uniqueScopes) == 0 {
		return nil, nil
	}

	rawQuery := listActiveRepositoryManifestDependencyFactsQuery
	baseQuery, err := deriveDeltaOverlayBaseQuery(rawQuery, repositoryManifestDeltaOverlayScopeParam)
	if err != nil {
		return nil, err
	}
	activeQuery, err := s.protectedImpactStaticFactSQL(rawQuery)
	if err != nil {
		return nil, err
	}
	if baseQuery, err = s.protectedImpactStaticFactSQL(baseQuery); err != nil {
		return nil, err
	}

	scopeSet := make(map[string]struct{}, len(uniqueScopes))
	for _, scopeID := range uniqueScopes {
		scopeSet[scopeID] = struct{}{}
	}

	started := time.Now()
	var loaded []facts.Envelope
	activeRows := 0
	sink := s.manifestDeltaOverlayTelemetry(manifestDependencyReadLabel(rawQuery))
	err = s.withDeltaOverlaySnapshot(ctx, func(snapshot *deltaOverlaySnapshot) error {
		reader := snapshot.store
		var active []facts.Envelope
		for _, scopeID := range uniqueScopes {
			scopeActive, err := reader.listActiveRepositoryManifestDependencyFactPages(ctx, activeQuery, scopeID)
			if err != nil {
				return err
			}
			active = append(active, scopeActive...)
		}
		activeRows = len(active)
		targets, err := snapshot.deltaTargets(ctx)
		if err != nil {
			reader.recordDeltaOverlayFailure(ctx, sink)
			return err
		}
		scopedTargets := make([]deltaOverlayTarget, 0, len(uniqueScopes))
		for _, target := range targets {
			if _, ok := scopeSet[target.scopeID]; ok {
				scopedTargets = append(scopedTargets, target)
			}
		}
		var base []facts.Envelope
		if baseGenerations, scan := deltaOverlayBaseGenerations(scopedTargets); scan {
			deltaScopes := make([]string, 0, len(scopedTargets))
			for _, target := range scopedTargets {
				if target.commits.Baseline != "" {
					deltaScopes = append(deltaScopes, target.scopeID)
				}
			}
			slices.Sort(deltaScopes)
			deltaScopes = slices.Compact(deltaScopes)
			for _, scopeID := range deltaScopes {
				scopeBase, err := reader.listActiveRepositoryManifestDependencyFactPages(ctx, baseQuery, scopeID, baseGenerations)
				if err != nil {
					reader.recordDeltaOverlayFailure(ctx, sink)
					return err
				}
				base = append(base, scopeBase...)
			}
		}
		loaded, err = reader.overlayDeltaBase(ctx, sink, scopedTargets, active, base)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.recordManifestDependencyRead(ctx, rawQuery, started, activeRows)
	if len(loaded) > 1 {
		slices.SortFunc(loaded, compareFactEnvelopeOrder)
	}
	return loaded, nil
}

// listActiveRepositoryManifestDependencyFactPages drains every keyset page of
// one repository scope's active (or derived-base) manifest dependency facts.
func (s FactStore) listActiveRepositoryManifestDependencyFactPages(
	ctx context.Context,
	query string,
	scopeID string,
	extra ...any,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := s.listActiveRepositoryManifestDependencyFactsPage(
			ctx,
			query,
			scopeID,
			cursorObservedAt,
			cursorFactID,
			listFactsByKindPageSize,
			true,
			extra...,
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

func uniqueSortedNonBlankStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func compareFactEnvelopeOrder(a, b facts.Envelope) int {
	if a.ObservedAt.Before(b.ObservedAt) {
		return -1
	}
	if a.ObservedAt.After(b.ObservedAt) {
		return 1
	}
	return strings.Compare(a.FactID, b.FactID)
}

// listActiveRepositoryManifestDependencyFactsPage runs one repository-scoped
// manifest dependency page: the active text's own cursor and fetch bound,
// the dev-inclusion flag at $5, and the candidate base generation ids as $6
// onward. The caller caps the overlay-merged rows at its fetch bound.
func (s FactStore) listActiveRepositoryManifestDependencyFactsPage(
	ctx context.Context,
	query string,
	scopeID string,
	cursorObservedAt *time.Time,
	cursorFactID string,
	fetchLimit int,
	includeDev bool,
	extra ...any,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	args := append([]any{
		manifestDependencyQueryExecMode,
		scopeID,
		cursor,
		cursorFactID,
		fetchLimit,
		includeDev,
	}, extra...)
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active repository manifest dependency facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, fetchLimit)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active repository manifest dependency facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
		if len(loaded) >= fetchLimit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active repository manifest dependency facts: %w", err)
	}
	return loaded, nil
}

// repositoryManifestFreshness resolves the freshness behind one
// repository-scoped read on the read's snapshot. An unknown scope returns
// the zero freshness with ScopeFound false.
func (s FactStore) repositoryManifestFreshness(ctx context.Context, scopeID string) (RepositoryManifestFreshness, error) {
	var freshness RepositoryManifestFreshness
	rows, err := s.database.QueryContext(ctx, repositoryManifestFreshnessQuery, manifestDependencyQueryExecMode, scopeID)
	if err != nil {
		return freshness, fmt.Errorf("repository manifest freshness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return freshness, rows.Err()
	}
	var observedAt sql.NullTime
	if err := rows.Scan(&freshness.ActiveGenerationID, &freshness.GenerationStatus, &observedAt); err != nil {
		return freshness, fmt.Errorf("repository manifest freshness: %w", err)
	}
	if err := rows.Err(); err != nil {
		return freshness, fmt.Errorf("repository manifest freshness: %w", err)
	}
	freshness.ScopeFound = true
	if observedAt.Valid {
		freshness.GenerationObservedAt = observedAt.Time
	}
	return freshness, nil
}
