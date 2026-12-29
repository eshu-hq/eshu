// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListActivePackageManifestDependencyFacts loads active, non-tombstoned Git
// manifest dependency entities for the specific ecosystem/name set requested
// by a package-registry reducer intent, overlaying delta-active scopes onto
// their base full generations under one read-only repeatable-read snapshot.
func ListActivePackageManifestDependencyFacts(
	ctx context.Context,
	env Env,
	ecosystems []string,
	packageNames []string,
) ([]facts.Envelope, error) {
	started := time.Now()
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if len(ecosystems) == 0 || len(packageNames) == 0 {
		return nil, nil
	}

	packageManagers, query := ActivePackageManifestDependencyQuery(ecosystems)
	loaded, _, err := ListManifestDependencyFactsWithQuery(ctx, env, started, packageManagers, query, packageNames, false)
	return loaded, err
}

// ListActivePackageManifestDependencyFactsWithRefusals is
// ListActivePackageManifestDependencyFacts for retracting consumers: a reached
// scope whose delta base is refused fails with ManifestDeltaBaseRefusedError
// and refused=true rather than falling back to delta-only rows.
func ListActivePackageManifestDependencyFactsWithRefusals(
	ctx context.Context,
	env Env,
	ecosystems []string,
	packageNames []string,
) ([]facts.Envelope, bool, error) {
	started := time.Now()
	if env.DB == nil {
		return nil, false, fmt.Errorf("fact store database is required")
	}
	if len(ecosystems) == 0 || len(packageNames) == 0 {
		return nil, false, nil
	}

	packageManagers, query := ActivePackageManifestDependencyQuery(ecosystems)
	return ListManifestDependencyFactsWithQuery(ctx, env, started, packageManagers, query, packageNames, true)
}

// ListManifestDependencyFactsWithQuery runs one manifest dependency read for
// query: its active pages, the delta-target lookup, the derived base pages,
// and the delta overlay, all under one read-only repeatable-read snapshot.
func ListManifestDependencyFactsWithQuery(
	ctx context.Context,
	env Env,
	started time.Time,
	packageManagers []string,
	query string,
	packageNames []string,
	refuse bool,
) ([]facts.Envelope, bool, error) {
	rawQuery := query
	baseQuery, err := overlay.DeriveBaseQuery(query, overlay.ManifestDeltaOverlayScopeParam)
	if err != nil {
		return nil, false, err
	}
	if query, err = ProtectedImpactStaticFactSQL(env.StaticSnapshot, query); err != nil {
		return nil, false, err
	}
	if baseQuery, err = ProtectedImpactStaticFactSQL(env.StaticSnapshot, baseQuery); err != nil {
		return nil, false, err
	}
	var loaded []facts.Envelope
	var refusals []overlay.Refusal
	activeRows := 0
	sink := overlay.ManifestDeltaOverlayTelemetry(env.Instruments, overlay.ManifestDependencyReadLabel(rawQuery))
	err = overlay.WithSnapshot(ctx, env.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		snapEnv := snapshot.Env()
		active, err := listPackageManifestDependencyFactPages(ctx, snapEnv.DB, query, packageManagers, packageNames)
		if err != nil {
			return err
		}
		activeRows = len(active)
		targets, err := snapshot.DeltaTargets(ctx)
		if err != nil {
			overlay.RecordFailure(ctx, sink)
			return err
		}
		var base []facts.Envelope
		if baseGenerations, scan := overlay.BaseGenerations(targets); scan {
			base, err = listPackageManifestDependencyFactPages(ctx, snapEnv.DB, baseQuery, packageManagers, packageNames, baseGenerations)
			if err != nil {
				overlay.RecordFailure(ctx, sink)
				return err
			}
		}
		if !refuse {
			loaded, err = overlay.Base(ctx, snapEnv, sink, targets, active, base)
			return err
		}
		loaded, refusals, err = overlay.BaseWithRefusals(ctx, snapEnv, sink, targets, active, base)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	overlay.RecordManifestDependencyRead(ctx, env.Instruments, rawQuery, started, activeRows)
	if !refuse {
		return loaded, false, nil
	}
	if rerr := overlay.ManifestRefusal(overlay.ManifestDependencyReadLabel(rawQuery), refusals); rerr != nil {
		var refusal *overlay.ManifestDeltaBaseRefusedError
		if errors.As(rerr, &refusal) {
			return nil, true, rerr
		}
		return nil, false, rerr
	}
	return loaded, false, nil
}

func listPackageManifestDependencyFactPages(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	packageManagers []string,
	packageNames []string,
	extra ...any,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActivePackageManifestDependencyFactsPage(
			ctx,
			queryer,
			query,
			packageManagers,
			packageNames,
			cursorObservedAt,
			cursorFactID,
			extra...,
		)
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

func listActivePackageManifestDependencyFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	packageManagers []string,
	packageNames []string,
	cursorObservedAt *time.Time,
	cursorFactID string,
	extra ...any,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	args := append([]any{
		overlay.ManifestDependencyQueryExecMode,
		packageManagers,
		packageNames,
		cursor,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	}, extra...)
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active package manifest dependency facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active package manifest dependency facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active package manifest dependency facts: %w", err)
	}
	return loaded, nil
}

// ActivePackageManifestDependencyQuery returns the expanded package_manager
// values and the query text one manifest dependency read uses. Maven selects
// the sbt-aware query; other ecosystems use the plain query.
func ActivePackageManifestDependencyQuery(ecosystems []string) ([]string, string) {
	hasMaven := slices.ContainsFunc(ecosystems, func(ecosystem string) bool {
		return packageidentity.NormalizeEcosystem(packageidentity.Ecosystem(ecosystem)) == packageidentity.EcosystemMaven
	})
	expanded := make([]string, 0, len(ecosystems)+2)
	for _, ecosystem := range ecosystems {
		expanded = append(expanded, packageidentity.ManifestPackageManagersForEcosystem(ecosystem)...)
	}
	slices.Sort(expanded)
	expanded = slices.Compact(expanded)
	if !hasMaven {
		return expanded, overlay.ListActivePackageManifestDependencyFactsQuery
	}
	return expanded, overlay.ListActivePackageManifestDependencyFactsWithSBTQuery
}
