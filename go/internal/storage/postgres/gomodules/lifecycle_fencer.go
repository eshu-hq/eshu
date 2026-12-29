// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	scannercomponent "github.com/eshu-hq/eshu/go/internal/contract/scanner"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
)

// GoModuleRepositoryLookup reads one git repository's active commit, Go
// evidence state, and fleet candidate count. Store implements it via
// GetGoModuleRepository.
type GoModuleRepositoryLookup interface {
	GetGoModuleRepository(ctx context.Context, repositoryID string) (GoModuleRepositoryRead, error)
}

// GoModuleRotationPageReader reads one bounded rotation page of git
// repository candidates. Store implements it via ListGoModuleRepositories.
type GoModuleRotationPageReader interface {
	ListGoModuleRepositories(
		ctx context.Context,
		filter scannercomponent.GoModuleRepositoryFilter,
	) (scannercomponent.GoModuleRepositoryPage, error)
}

// StaleGoEvidenceWriter retracts commit-skew stale go-reachability generations
// and reopens cross-scope supply-chain impact holders atomically. Store
// implements it via FenceStaleGoEvidence.
type StaleGoEvidenceWriter interface {
	FenceStaleGoEvidence(
		ctx context.Context,
		fences []scannercomponent.StaleEvidenceFence,
		observedAt time.Time,
	) (scannercomponent.StaleEvidenceFenceResult, error)
}

// StaleEvidenceFenceObserver records retracted stale-evidence counts in the
// caller's telemetry surface. Nil records nothing.
type StaleEvidenceFenceObserver func(ctx context.Context, fenced int)

// StaleEvidenceLifecycleResult reports what one core lifecycle stale-evidence
// evaluation inspected and retracted. It stays valid alongside an error.
type StaleEvidenceLifecycleResult struct {
	Evaluated       int
	FencesRequested int
	Fenced          int
	HoldersReopened int
	SkippedNoCommit int
	HistoryPruned   int
}

// StaleEvidenceLifecycleFencer evaluates the commit-skew stale-evidence rule
// (reachability.StaleEvidence) and applies atomic retractions through
// FenceStaleGoEvidence in the core ingest/projection lifecycle.
//
// Lock order: callers MUST invoke FenceRepository,
// FenceStaleGoEvidenceForRepository, and SweepRotationPage strictly outside
// any repository-scope transaction so FenceStaleGoEvidence acquires the
// exclusive go-evidence advisory lock first (#11327), then the derived
// go-reachability scope row, then the generation row, then holders in
// work_item_id COLLATE "C" order.
type StaleEvidenceLifecycleFencer struct {
	Lookup       GoModuleRepositoryLookup
	Pages        GoModuleRotationPageReader
	Writer       StaleGoEvidenceWriter
	ScanInterval time.Duration
	Observer     StaleEvidenceFenceObserver
}

// NewStaleEvidenceLifecycleFencer returns a lifecycle fencer backed by store
// using reachability.DefaultScanInterval.
func NewStaleEvidenceLifecycleFencer(store Store) StaleEvidenceLifecycleFencer {
	return StaleEvidenceLifecycleFencer{
		Lookup:       store,
		Pages:        store,
		Writer:       store,
		ScanInterval: reachability.DefaultScanInterval,
	}
}

// WithScanInterval returns a copy of the fencer with the given rotation
// interval. Non-positive values fall back to reachability.DefaultScanInterval.
func (f StaleEvidenceLifecycleFencer) WithScanInterval(interval time.Duration) StaleEvidenceLifecycleFencer {
	f.ScanInterval = interval
	return f
}

// WithObserver returns a copy of the fencer with the given telemetry observer.
func (f StaleEvidenceLifecycleFencer) WithObserver(observer StaleEvidenceFenceObserver) StaleEvidenceLifecycleFencer {
	f.Observer = observer
	return f
}

// FenceStaleGoEvidenceForRepository implements postgres.GoStaleEvidenceFencer
// for post-Ack repository activation hooks.
func (f StaleEvidenceLifecycleFencer) FenceStaleGoEvidenceForRepository(
	ctx context.Context,
	repositoryID string,
	observedAt time.Time,
) (scannercomponent.StaleEvidenceFenceResult, error) {
	result, err := f.FenceRepository(ctx, repositoryID, observedAt)
	return scannercomponent.StaleEvidenceFenceResult{
		Fenced:          result.Fenced,
		HoldersReopened: result.HoldersReopened,
	}, err
}

// FenceRepository evaluates commit-skew staleness for one canonical git
// repository and retracts its active go-reachability generation if the
// repository left the evidence commit beyond two rotation periods ago (or
// retention pruned that history). Unknown or generation-less repositories and
// non-canonical repository IDs are safe no-ops.
func (f StaleEvidenceLifecycleFencer) FenceRepository(
	ctx context.Context,
	repositoryID string,
	observedAt time.Time,
) (StaleEvidenceLifecycleResult, error) {
	if f.Lookup == nil {
		return StaleEvidenceLifecycleResult{}, errors.New("stale evidence lifecycle fencer lookup is required")
	}
	if f.Writer == nil {
		return StaleEvidenceLifecycleResult{}, errors.New("stale evidence lifecycle fencer writer is required")
	}
	trimmedID := strings.TrimSpace(repositoryID)
	if _, err := scannercomponent.GoReachabilityScopeID(trimmedID); err != nil {
		return StaleEvidenceLifecycleResult{}, nil
	}
	now := normalizeObservedAt(observedAt)
	read, err := f.Lookup.GetGoModuleRepository(ctx, trimmedID)
	if err != nil {
		if errors.Is(err, ErrGoModuleRepositoryNotFound) || errors.Is(err, ErrGoModuleRepositoryNoActiveGeneration) {
			return StaleEvidenceLifecycleResult{}, nil
		}
		return StaleEvidenceLifecycleResult{}, fmt.Errorf("load go module repository for stale evidence fence: %w", err)
	}
	_, slotCount := scannercomponent.GoModulePageWindow(0, read.TotalCandidates, scannercomponent.GoModulePageSize)
	return f.applyDecision(ctx, []scannercomponent.GoModuleRepository{read.Repository}, now, slotCount)
}

// SweepRotationPage evaluates commit-skew staleness across one bounded
// rotation page (at most scannercomponent.GoModulePageSize candidates) using
// core Postgres tables only (RunID is always blank so workflow_runs is never
// queried).
func (f StaleEvidenceLifecycleFencer) SweepRotationPage(
	ctx context.Context,
	rotationBucket int64,
	observedAt time.Time,
) (StaleEvidenceLifecycleResult, error) {
	if f.Pages == nil {
		return StaleEvidenceLifecycleResult{}, errors.New("stale evidence lifecycle fencer page reader is required")
	}
	if f.Writer == nil {
		return StaleEvidenceLifecycleResult{}, errors.New("stale evidence lifecycle fencer writer is required")
	}
	now := normalizeObservedAt(observedAt)
	page, err := f.Pages.ListGoModuleRepositories(ctx, scannercomponent.GoModuleRepositoryFilter{
		RunID:          "",
		RotationBucket: max(rotationBucket, 0),
		PageSize:       scannercomponent.GoModulePageSize,
	})
	if err != nil {
		return StaleEvidenceLifecycleResult{}, fmt.Errorf("read go module repository page for stale evidence sweep: %w", err)
	}
	return f.applyDecision(ctx, page.Repositories, now, page.SlotCount)
}

func (f StaleEvidenceLifecycleFencer) applyDecision(
	ctx context.Context,
	repositories []scannercomponent.GoModuleRepository,
	observedAt time.Time,
	slotCount int,
) (StaleEvidenceLifecycleResult, error) {
	decision := reachability.StaleEvidence(repositories, observedAt, f.scanInterval(), slotCount)
	result := StaleEvidenceLifecycleResult{
		Evaluated:       len(repositories),
		FencesRequested: len(decision.Fences),
		SkippedNoCommit: decision.SkippedNoCommit,
		HistoryPruned:   decision.HistoryPruned,
	}
	if len(decision.Fences) == 0 {
		return result, nil
	}
	fenced, err := f.Writer.FenceStaleGoEvidence(ctx, decision.Fences, observedAt)
	result.Fenced = fenced.Fenced
	result.HoldersReopened = fenced.HoldersReopened
	if fenced.Fenced > 0 && f.Observer != nil {
		f.Observer(ctx, fenced.Fenced)
	}
	if err != nil {
		return result, fmt.Errorf("apply stale go evidence fence: %w", err)
	}
	return result, nil
}

func (f StaleEvidenceLifecycleFencer) scanInterval() time.Duration {
	if f.ScanInterval > 0 {
		return f.ScanInterval
	}
	return reachability.DefaultScanInterval
}

func normalizeObservedAt(observedAt time.Time) time.Time {
	if observedAt.IsZero() {
		return time.Now().UTC()
	}
	return observedAt.UTC()
}

// StaleEvidenceCatchUpBucket derives a restart-safe rotation bucket from UTC
// wall-clock time plus a caller phase offset so restarts resume across the
// fleet instead of resetting to bucket 0 and sibling catch-up sweepers
// (ingester vs projector) sweep distinct pages instead of lockstep duplicates.
func StaleEvidenceCatchUpBucket(
	observedAt time.Time,
	interval time.Duration,
	callerPhaseOffset int64,
) int64 {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	step := normalizeObservedAt(observedAt).UnixNano() / int64(interval)
	return max(step+callerPhaseOffset, 0)
}
