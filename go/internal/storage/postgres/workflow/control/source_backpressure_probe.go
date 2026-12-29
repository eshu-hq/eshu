// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// sourceClaimableSignalForSource reads one source's claimable reducer
// signal through the bounded probe, reusing a cached observation younger
// than the configured TTL. A zero TTL reads every time, which is what
// the proofs use for determinism.
func (s *WorkflowControlStore) sourceClaimableSignalForSource(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	sourceSystem string,
	now time.Time,
) (workflow.SourceQueueSignal, error) {
	if cached, ok := s.cachedBoundedSignal(cfg, sourceSystem, now); ok {
		return cached, nil
	}
	rows, err := s.database.QueryContext(ctx, pgshared.BoundedSourceSignalQuery(), pgshared.UnpreparedSignalArgs(
		now.UTC(), now.UTC().Add(-cfg.EngageAge), now.UTC().Add(-cfg.ReleaseAge), sourceSystem)...)
	if err != nil {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, err
	}
	signal := workflow.SourceQueueSignal{SourceSystem: sourceSystem}
	if rows.Next() {
		var ageSeconds float64
		var depth, pastEngage, pastRelease int64
		if err := rows.Scan(&ageSeconds, &depth, &pastEngage, &pastRelease); err != nil {
			_ = rows.Close()
			return signal, err
		}
		age := time.Duration(ageSeconds * float64(time.Second))
		if age < 0 {
			age = 0
		}
		signal.OldestClaimableAge = age
		signal.ClaimableDepth = depth
		signal.RowsPastEngageAge = pastEngage
		signal.RowsPastReleaseAge = pastRelease
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return signal, err
	}
	_ = rows.Close()
	s.cacheBoundedSignal(cfg, signal, now)
	return signal, nil
}

// sourceSignalsForSources resolves one signal per consult source through
// the bounded probe. A source with no claimable rows reads as zero age
// and zero depth, which never slows on its own (the depth floor).
func (s *WorkflowControlStore) sourceSignalsForSources(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	sources []string,
	now time.Time,
) (map[string]workflow.SourceQueueSignal, error) {
	signals := make(map[string]workflow.SourceQueueSignal, len(sources))
	for _, source := range sources {
		signal, err := s.sourceClaimableSignalForSource(ctx, cfg, source, now)
		if err != nil {
			return nil, fmt.Errorf("source backpressure signal for %s: %w", source, err)
		}
		signals[source] = signal
	}
	return signals, nil
}

// cachedBoundedSignal serves a per-source observation younger than the
// configured TTL. A zero TTL never serves: the proofs need determinism.
func (s *WorkflowControlStore) cachedBoundedSignal(
	cfg workflow.SourceBackpressureConfig,
	sourceSystem string,
	now time.Time,
) (workflow.SourceQueueSignal, bool) {
	if cfg.SignalCacheTTL <= 0 {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, false
	}
	s.pacingMu.Lock()
	defer s.pacingMu.Unlock()
	entry, ok := s.sourceSingleSignals[sourceSystem]
	if !ok || now.Before(entry.at) || now.Sub(entry.at) >= cfg.SignalCacheTTL {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, false
	}
	return entry.signal, true
}

// cacheBoundedSignal records one per-source observation under the
// configured TTL. A zero TTL records nothing.
func (s *WorkflowControlStore) cacheBoundedSignal(
	cfg workflow.SourceBackpressureConfig,
	signal workflow.SourceQueueSignal,
	now time.Time,
) {
	if cfg.SignalCacheTTL <= 0 {
		return
	}
	s.pacingMu.Lock()
	defer s.pacingMu.Unlock()
	if s.sourceSingleSignals == nil {
		s.sourceSingleSignals = make(map[string]sourceSignalCacheEntry)
	}
	s.sourceSingleSignals[signal.SourceSystem] = sourceSignalCacheEntry{at: now, signal: signal}
}

// sourceSignalCacheEntry is one cached per-source claimable-signal
// observation for the bounded consult probe.
type sourceSignalCacheEntry struct {
	at     time.Time
	signal workflow.SourceQueueSignal
}
