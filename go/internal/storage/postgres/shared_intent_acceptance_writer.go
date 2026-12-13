// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SharedIntentAcceptanceWriter atomically persists shared projection intents
// and their authoritative bounded-unit acceptance rows when the backing
// database supports transactions.
type SharedIntentAcceptanceWriter struct {
	database    db.ExecQueryer
	beginner    db.Beginner
	instruments *telemetry.Instruments
}

// NewSharedIntentAcceptanceWriter creates a writer backed by the provided
// database handle.
func NewSharedIntentAcceptanceWriter(database db.ExecQueryer) *SharedIntentAcceptanceWriter {
	return NewSharedIntentAcceptanceWriterWithInstruments(database, nil)
}

// NewSharedIntentAcceptanceWriterWithInstruments creates a writer backed by
// the provided database handle and optional metrics instruments.
func NewSharedIntentAcceptanceWriterWithInstruments(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
) *SharedIntentAcceptanceWriter {
	writer := &SharedIntentAcceptanceWriter{
		database:    database,
		instruments: instruments,
	}
	if beginner, ok := database.(db.Beginner); ok {
		writer.beginner = beginner
	}
	return writer
}

// UpsertIntents persists shared intents and acceptance rows together.
func (w *SharedIntentAcceptanceWriter) UpsertIntents(
	ctx context.Context,
	rows []sharedintent.Row,
) error {
	if len(rows) == 0 {
		return nil
	}

	acceptanceRows, err := buildSharedProjectionAcceptanceRows(rows)
	if err != nil {
		return err
	}
	repoLockKeys := repoDependencyAcceptanceUnitIDs(rows)

	if w.beginner == nil {
		if len(repoLockKeys) > 0 {
			return fmt.Errorf("repo-dependency shared intent acceptance requires transactions")
		}
		return upsertSharedIntentArtifacts(ctx, w.database, rows, acceptanceRows, w.instruments)
	}

	tx, err := w.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin shared intent transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, repoKey := range lockstore.SortedUniqueRepoKeys(repoLockKeys) {
		if err := lockstore.AcquireDeferredMaintenanceRepoSharedLock(ctx, tx, repoKey); err != nil {
			return fmt.Errorf("lock repo-dependency acceptance unit %q: %w", repoKey, err)
		}
	}
	if err := upsertSharedIntentArtifacts(ctx, tx, rows, acceptanceRows, w.instruments); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit shared intent transaction: %w", err)
	}
	return nil
}

func repoDependencyAcceptanceUnitIDs(rows []sharedintent.Row) []string {
	repoIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ProjectionDomain != reducercontract.DomainRepoDependency {
			continue
		}
		key, ok := sharedProjectionAcceptanceKey(row)
		if !ok {
			continue
		}
		repoIDs = append(repoIDs, key.AcceptanceUnitID)
	}
	return repoIDs
}

func upsertSharedIntentArtifacts(
	ctx context.Context,
	database db.ExecQueryer,
	intentRows []sharedintent.Row,
	acceptanceRows []SharedProjectionAcceptance,
	instruments *telemetry.Instruments,
) error {
	if err := NewSharedIntentStore(database).UpsertIntents(ctx, intentRows); err != nil {
		return fmt.Errorf("upsert shared intents: %w", err)
	}

	start := time.Now()
	stale, err := NewSharedProjectionAcceptanceStore(database).UpsertReportingStale(ctx, acceptanceRows)
	if err != nil {
		return fmt.Errorf("upsert shared projection acceptance: %w", err)
	}
	recordSharedAcceptanceUpsertMetrics(ctx, instruments, len(acceptanceRows), time.Since(start))
	recordSharedAcceptanceStaleWrites(ctx, instruments, intentRows, stale)
	return nil
}

// sharedAcceptanceStaleUnknownDomain labels a stale acceptance write whose key
// maps to no intent domain, so the counter's domain label stays bounded.
const sharedAcceptanceStaleUnknownDomain = "unknown"

// recordSharedAcceptanceStaleWrites counts acceptance rows the advance-only
// guard skipped (#6679), labeled by projection domain, and emits one bounded
// WARN line per write call naming the first skipped key and the total. The
// skip itself is correct behavior — the newer generation was kept — so the
// transaction still commits; the signal exists so operators can see
// out-of-order acceptance writers.
func recordSharedAcceptanceStaleWrites(
	ctx context.Context,
	instruments *telemetry.Instruments,
	intentRows []sharedintent.Row,
	stale []SharedProjectionAcceptance,
) {
	if len(stale) == 0 {
		return
	}
	if instruments != nil {
		domainByKey := make(map[sharedintent.AcceptanceKey]string, len(intentRows))
		for _, row := range intentRows {
			key, ok := sharedProjectionAcceptanceKey(row)
			if !ok {
				continue
			}
			if _, seen := domainByKey[key]; !seen {
				domainByKey[key] = row.ProjectionDomain
			}
		}
		countByDomain := make(map[string]int64, 1)
		for _, row := range stale {
			domain, ok := domainByKey[sharedintent.AcceptanceKey{
				ScopeID:          row.ScopeID,
				AcceptanceUnitID: row.AcceptanceUnitID,
				SourceRunID:      row.SourceRunID,
			}]
			if !ok || strings.TrimSpace(domain) == "" {
				// Unreachable while every acceptance row is built from these
				// intents; keeps the label set closed if that ever breaks.
				domain = sharedAcceptanceStaleUnknownDomain
			}
			countByDomain[domain]++
		}
		for domain, count := range countByDomain {
			instruments.SharedAcceptanceStaleWrites.Add(
				ctx,
				count,
				metric.WithAttributes(telemetry.AttrDomain(domain)),
			)
		}
	}

	first := stale[0]
	slog.WarnContext(
		ctx,
		"shared acceptance stale write skipped; stored generation is newer",
		slog.String(telemetry.LogKeyAcceptanceScopeID, first.ScopeID),
		slog.String(telemetry.LogKeyAcceptanceUnitID, first.AcceptanceUnitID),
		slog.String(telemetry.LogKeyAcceptanceSourceRunID, first.SourceRunID),
		slog.String(telemetry.LogKeyAcceptanceGenerationID, first.GenerationID),
		telemetry.AcceptanceStaleCountAttr(len(stale)),
		telemetry.PhaseAttr(telemetry.PhaseShared),
	)
}

func buildSharedProjectionAcceptanceRows(
	rows []sharedintent.Row,
) ([]SharedProjectionAcceptance, error) {
	byKey := make(map[sharedintent.AcceptanceKey]SharedProjectionAcceptance, len(rows))

	for _, row := range rows {
		key, ok := sharedProjectionAcceptanceKey(row)
		if !ok {
			return nil, fmt.Errorf("shared intent %q is missing acceptance identity", row.IntentID)
		}
		generationID := strings.TrimSpace(row.GenerationID)
		if generationID == "" {
			return nil, fmt.Errorf("shared intent %q is missing generation_id", row.IntentID)
		}

		acceptedAt := row.CreatedAt.UTC()
		if acceptedAt.IsZero() {
			acceptedAt = time.Now().UTC()
		}

		current, exists := byKey[key]
		if exists {
			if current.GenerationID != generationID {
				return nil, fmt.Errorf(
					"acceptance key %q/%q/%q has mixed generations %q and %q",
					key.ScopeID,
					key.AcceptanceUnitID,
					key.SourceRunID,
					current.GenerationID,
					generationID,
				)
			}
			if acceptedAt.After(current.UpdatedAt) {
				current.AcceptedAt = acceptedAt
				current.UpdatedAt = acceptedAt
				byKey[key] = current
			}
			continue
		}

		byKey[key] = SharedProjectionAcceptance{
			ScopeID:          key.ScopeID,
			AcceptanceUnitID: key.AcceptanceUnitID,
			SourceRunID:      key.SourceRunID,
			GenerationID:     generationID,
			AcceptedAt:       acceptedAt,
			UpdatedAt:        acceptedAt,
		}
	}

	acceptanceRows := make([]SharedProjectionAcceptance, 0, len(byKey))
	for _, row := range byKey {
		acceptanceRows = append(acceptanceRows, row)
	}
	// Sort by the acceptance primary key so every writer locks conflicting
	// rows in one global order. Map iteration is random, and two concurrent
	// batches that lock the same keys in opposite orders deadlock (40P01),
	// aborting the whole intents+acceptance transaction (#6679).
	slices.SortFunc(acceptanceRows, compareSharedProjectionAcceptanceKeys)
	return acceptanceRows, nil
}

// compareSharedProjectionAcceptanceKeys orders acceptance rows by
// (scope_id, acceptance_unit_id, source_run_id), the table's primary key and
// the lock order the upsert statement enforces with its ORDER BY.
func compareSharedProjectionAcceptanceKeys(a, b SharedProjectionAcceptance) int {
	return cmp.Or(
		strings.Compare(a.ScopeID, b.ScopeID),
		strings.Compare(a.AcceptanceUnitID, b.AcceptanceUnitID),
		strings.Compare(a.SourceRunID, b.SourceRunID),
	)
}

func sharedProjectionAcceptanceKey(
	row sharedintent.Row,
) (sharedintent.AcceptanceKey, bool) {
	if key, ok := row.AcceptanceKey(); ok {
		return key, true
	}

	scopeID := sharedIntentScopeID(row)
	acceptanceUnitID := sharedIntentAcceptanceUnitID(row)
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(acceptanceUnitID) == "" {
		return sharedintent.AcceptanceKey{}, false
	}

	return sharedintent.AcceptanceKey{
		ScopeID:          scopeID,
		AcceptanceUnitID: acceptanceUnitID,
		SourceRunID:      row.SourceRunID,
	}, strings.TrimSpace(row.SourceRunID) != ""
}

// repoDependencyReplaceAttempts bounds the widen-and-retry loop of
// ReplaceRepoDependencyGenerationIntents. A retry happens only when a
// concurrent writer of the same generation added a row for an acceptance unit
// after the pre-lock read; each retry locks the wider set from the start.
const repoDependencyReplaceAttempts = 3

var _ crossrepo.RepoDependencyIntentWriter = (*SharedIntentAcceptanceWriter)(nil)

// errRepoDependencyReplaceWiden reports that a replace attempt pruned a row of
// an acceptance unit it had not locked. The attempt rolls back and retries.
var errRepoDependencyReplaceWiden = errors.New("repo-dependency replace pruned an unlocked acceptance unit")

// ReplaceRepoDependencyGenerationIntents makes one resolution's write of its
// generation authoritative (#12724); see crossrepo.RepoDependencyGenerationReplace.
// Every advisory repo lock is taken, in sorted order, before any statement
// that locks a shared_projection_intents row. If a delete reports a unit
// outside the locked set, the transaction rolls back and retries with the
// wider set; it never locks incrementally.
func (w *SharedIntentAcceptanceWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	if w.beginner == nil {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace requires transactions")
	}
	if strings.TrimSpace(req.ScopeID) == "" || strings.TrimSpace(req.GenerationID) == "" || strings.TrimSpace(req.SourceRunID) == "" {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace requires scope, generation, and source run")
	}
	extra := map[string]struct{}{}
	for attempt := 1; ; attempt++ {
		result, widen, err := w.replaceRepoDependencyGenerationOnce(ctx, req, extra)
		if !errors.Is(err, errRepoDependencyReplaceWiden) {
			return result, err
		}
		if attempt >= repoDependencyReplaceAttempts {
			return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace after %d attempts: %w", attempt, err)
		}
		for _, unit := range widen {
			extra[unit] = struct{}{}
		}
	}
}

func (w *SharedIntentAcceptanceWriter) replaceRepoDependencyGenerationOnce(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
	extra map[string]struct{},
) (crossrepo.RepoDependencyGenerationReplaceResult, []string, error) {
	var result crossrepo.RepoDependencyGenerationReplaceResult
	rows := deduplicateSharedIntentRows(req.Rows)
	retractRows := make(map[string]sharedintent.Row, len(req.RetractRows))
	keepIntentIDs := make([]string, 0, len(rows)+len(req.RetractRows))
	for _, row := range rows {
		keepIntentIDs = append(keepIntentIDs, row.IntentID)
	}
	for _, row := range req.RetractRows {
		retractRows[sharedIntentAcceptanceUnitID(row)] = row
		keepIntentIDs = append(keepIntentIDs, row.IntentID)
	}
	keptSources, keptTargets, keptTypes := resolvedIdentityArrays(req.Resolved)
	keepCandidateIDs := make([]string, 0, len(req.Candidates))
	for i, candidate := range req.Candidates {
		keepCandidateIDs = append(keepCandidateIDs, relationshipCandidateID(req.GenerationID, i, candidate))
	}
	domain := reducercontract.DomainRepoDependency

	tx, err := w.beginner.Begin(ctx)
	if err != nil {
		return result, nil, fmt.Errorf("begin repo-dependency replace transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	lockUnits := repoDependencyAcceptanceUnitIDs(rows)
	for unit := range retractRows {
		lockUnits = append(lockUnits, unit)
	}
	for unit := range extra {
		lockUnits = append(lockUnits, unit)
	}
	orphanUnits, err := queryReplaceStrings(ctx, tx, listRepoDependencyOrphanUnitsSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID, keepIntentIDs)
	if err != nil {
		return result, nil, fmt.Errorf("list repo-dependency orphan units: %w", err)
	}
	staleSources, err := queryReplaceStrings(ctx, tx, listStaleResolvedSourcesSQL,
		req.GenerationID, keptSources, keptTargets, keptTypes)
	if err != nil {
		return result, nil, fmt.Errorf("list stale resolved sources: %w", err)
	}
	lockUnits = append(append(lockUnits, orphanUnits...), staleSources...)
	locked := make(map[string]struct{}, len(lockUnits))
	for _, repoKey := range lockstore.SortedUniqueRepoKeys(lockUnits) {
		if err := lockstore.AcquireDeferredMaintenanceRepoSharedLock(ctx, tx, repoKey); err != nil {
			return result, nil, fmt.Errorf("lock repo-dependency acceptance unit %q: %w", repoKey, err)
		}
		locked[repoKey] = struct{}{}
	}

	prunedByUnit := map[string]map[string]struct{}{}
	// A pruned row's unit (its source repository) is recorded with its target:
	// correlation items keyed on either end read the row, and no kept row may
	// name the source once its only edge is gone, so the wake must cover both.
	notePruned := func(unit, target string) {
		if prunedByUnit[unit] == nil {
			prunedByUnit[unit] = map[string]struct{}{unit: {}}
		}
		if target != "" {
			prunedByUnit[unit][target] = struct{}{}
		}
	}
	intentPairs, err := queryReplaceStringPairs(ctx, tx, deleteRepoDependencyOrphanIntentsSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID, keepIntentIDs)
	if err != nil {
		return result, nil, fmt.Errorf("prune repo-dependency intents: %w", err)
	}
	resolvedPairs, err := queryReplaceStringPairs(ctx, tx, deleteStaleResolvedSQL,
		req.GenerationID, keptSources, keptTargets, keptTypes)
	if err != nil {
		return result, nil, fmt.Errorf("prune resolved relationships: %w", err)
	}
	var widen []string
	for _, pair := range append(intentPairs, resolvedPairs...) {
		if pair[0] == "" {
			continue
		}
		if _, ok := locked[pair[0]]; !ok {
			widen = append(widen, pair[0])
		}
		notePruned(pair[0], pair[1])
	}
	if len(widen) > 0 {
		return result, widen, errRepoDependencyReplaceWiden
	}
	candidateResult, err := tx.ExecContext(ctx, deleteStaleCandidatesSQL, req.GenerationID, keepCandidateIDs)
	if err != nil {
		return result, nil, fmt.Errorf("prune relationship candidates: %w", err)
	}
	result.PrunedIntents = int64(len(intentPairs))
	result.PrunedResolved = int64(len(resolvedPairs))
	result.PrunedCandidates, _ = candidateResult.RowsAffected()

	writeRows := rows
	for unit := range prunedByUnit {
		if _, ok := retractRows[unit]; !ok && req.RetractRow != nil {
			retractRows[unit] = req.RetractRow(unit)
		}
	}
	if err := NewSharedIntentStore(tx).UpsertIntents(ctx, writeRows); err != nil {
		return result, nil, fmt.Errorf("upsert shared intents: %w", err)
	}
	allRows := append([]sharedintent.Row(nil), writeRows...)
	for _, unit := range slices.Sorted(maps.Keys(retractRows)) {
		row := retractRows[unit]
		targets, reopen := prunedByUnit[unit]
		if err := upsertRepoDependencyRetractIntent(ctx, tx, row, slices.Sorted(maps.Keys(targets)), reopen); err != nil {
			return result, nil, err
		}
		if reopen {
			result.ReopenedRetractUnits = append(result.ReopenedRetractUnits, unit)
		}
		allRows = append(allRows, row)
	}
	if len(allRows) > 0 {
		acceptanceRows, err := buildSharedProjectionAcceptanceRows(allRows)
		if err != nil {
			return result, nil, err
		}
		start := time.Now()
		stale, err := NewSharedProjectionAcceptanceStore(tx).UpsertReportingStale(ctx, acceptanceRows)
		if err != nil {
			return result, nil, fmt.Errorf("upsert shared projection acceptance: %w", err)
		}
		recordSharedAcceptanceUpsertMetrics(ctx, w.instruments, len(acceptanceRows), time.Since(start))
		recordSharedAcceptanceStaleWrites(ctx, w.instruments, allRows, stale)
	}
	result.PrunedRepoIDs, err = queryReplaceStrings(ctx, tx, listRepoDependencyPrunedReposSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID)
	if err != nil {
		return result, nil, fmt.Errorf("list repo-dependency pruned repositories: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, nil, fmt.Errorf("commit repo-dependency replace transaction: %w", err)
	}
	return result, nil, nil
}
