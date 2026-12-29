// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// familyPendingSourcesQuery names the source systems with pending workflow
// work in one collector family, so a pacing consult resolves
// (collector_kind, collector_instance_id) to the sources a grant would
// actually collect for.
const familyPendingSourcesQuery = `
SELECT DISTINCT source_system
FROM workflow_work_items
WHERE collector_kind = $1
  AND collector_instance_id = $2
  AND status = 'pending'
  AND source_system <> ''
ORDER BY source_system
`

// sourceSignalCache holds one grouped claimable-signal observation shared
// by a store's source-backpressure consults under SignalCacheTTL. The
// latch row stays authoritative in shared storage and is always read
// fresh; only the signal numbers may lag by the TTL.
type sourceSignalCache struct {
	at      time.Time
	signals []workflow.SourceQueueSignal
}

// checkSourceBackpressure is the untimed family consult behind
// CheckSourceBackpressure; the exported wrapper times it (#10882).
func (s *WorkflowControlStore) checkSourceBackpressure(
	ctx context.Context,
	selector workflow.ClaimSelector,
	cfg workflow.SourceBackpressureConfig,
	now time.Time,
) (workflow.ClaimPacingDecision, error) {
	if err := s.validateSourceBackpressure(cfg); err != nil {
		return workflow.ClaimPacingDecision{}, err
	}
	if !cfg.Enabled() {
		return workflow.ClaimPacingDecision{}, nil
	}
	sources, err := s.familyPendingSources(ctx, selector)
	if err != nil {
		return workflow.ClaimPacingDecision{}, fmt.Errorf("source backpressure family sources: %w", err)
	}
	if len(sources) == 0 {
		return workflow.ClaimPacingDecision{}, nil
	}
	verdicts, err := s.evaluateSources(ctx, sources, cfg, now, true)
	if err != nil {
		return workflow.ClaimPacingDecision{}, err
	}
	for _, source := range sources {
		if !verdicts[source].Slowed {
			return workflow.ClaimPacingDecision{}, nil
		}
	}
	first := verdicts[sources[0]]
	decision := workflow.ClaimPacingDecision{
		Paced:      true,
		Signal:     workflow.ClaimPacingSignalReducerSource,
		Domain:     first.SourceSystem,
		RetryAfter: first.RetryAfter,
		Stuck:      first.Stuck,
	}
	s.recordSourceBackpressureDelay(ctx, decision)
	return decision, nil
}

// checkSourceBackpressureForSource is the untimed per-source consult behind
// CheckSourceBackpressureForSource; the exported wrapper times it (#10882).
func (s *WorkflowControlStore) checkSourceBackpressureForSource(
	ctx context.Context,
	sourceSystem string,
	cfg workflow.SourceBackpressureConfig,
	now time.Time,
) (workflow.SourceBackpressureDecision, error) {
	sourceSystem = strings.TrimSpace(sourceSystem)
	if sourceSystem == "" {
		return workflow.SourceBackpressureDecision{}, fmt.Errorf("source backpressure source system is required")
	}
	if err := s.validateSourceBackpressure(cfg); err != nil {
		return workflow.SourceBackpressureDecision{SourceSystem: sourceSystem}, err
	}
	if !cfg.Enabled() {
		return workflow.SourceBackpressureDecision{SourceSystem: sourceSystem}, nil
	}
	verdicts, err := s.evaluateSources(ctx, []string{sourceSystem}, cfg, now, true)
	if err != nil {
		return workflow.SourceBackpressureDecision{SourceSystem: sourceSystem}, err
	}
	return verdicts[sourceSystem], nil
}

// SourcePacingStates publishes every signalled source's slowed state and
// the observation behind it (#10882 AC6), including sources whose latch is
// engaged but whose claimable queue has drained. It never advances the
// latch: publication is a read, and the consult paths own transitions.
func (s *WorkflowControlStore) SourcePacingStates(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	now time.Time,
) ([]workflow.SourcePacingState, error) {
	if err := s.validateSourceBackpressure(cfg); err != nil {
		return nil, err
	}
	signals, err := s.sourceClaimableSignals(ctx, cfg, now)
	if err != nil {
		return nil, fmt.Errorf("source pacing signals: %w", err)
	}
	latchReadAt := time.Now()
	latches, err := s.sourceBackpressureLatches(ctx)
	if err != nil {
		return nil, fmt.Errorf("source pacing latches: %w", err)
	}
	s.observeSourcePacingLatches(ctx, latches, latchReadAt)
	bySource := make(map[string]workflow.SourceQueueSignal, len(signals))
	for _, signal := range signals {
		bySource[signal.SourceSystem] = signal
	}
	sources := make([]string, 0, len(bySource)+len(latches))
	for source := range bySource {
		sources = append(sources, source)
	}
	for source, latch := range latches {
		if latch.Engaged {
			if _, seen := bySource[source]; !seen {
				sources = append(sources, source)
			}
		}
	}
	slices.Sort(sources)
	states := make([]workflow.SourcePacingState, 0, len(sources))
	for _, source := range sources {
		signal := bySource[source]
		signal.SourceSystem = source
		latch := latches[source]
		verdict := workflow.DecideSourceSlowed(
			cfg, signal, workflow.SourceBackpressureLatch{Engaged: latch.Engaged},
			pgshared.EngagedFor(latch, now))
		state := workflow.SourcePacingState{
			SourceSystem:       source,
			Slowed:             verdict.Slowed,
			Reason:             verdict.Reason,
			OldestClaimableAge: signal.OldestClaimableAge,
			ClaimableDepth:     signal.ClaimableDepth,
			Stuck:              verdict.Stuck,
		}
		if latch.Engaged {
			state.EngagedSince = latch.EngagedAt
		}
		states = append(states, state)
	}
	return states, nil
}

// validateSourceBackpressure checks the store and config preconditions
// shared by every source-backpressure consult.
func (s *WorkflowControlStore) validateSourceBackpressure(cfg workflow.SourceBackpressureConfig) error {
	if s.database == nil {
		return fmt.Errorf("workflow control store database is required")
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("source backpressure config: %w", err)
	}
	return nil
}

// evaluateSources computes the slowed verdict per source from the grouped
// signal and shared latches. When advance is set it writes latch
// transitions and records the transition telemetry; steady-state consults
// write nothing, so coordinators racing a transition converge on the same
// row through the shared upsert.
func (s *WorkflowControlStore) evaluateSources(
	ctx context.Context,
	sources []string,
	cfg workflow.SourceBackpressureConfig,
	now time.Time,
	advance bool,
) (map[string]workflow.SourceBackpressureDecision, error) {
	// The consult probes only the family's sources (S0 verdict): one
	// bounded per-source read each, never a whole-backlog grouped
	// scan on the claim hot path. The grouped read stays for the
	// publication path, which needs every source at once.
	bySource, err := s.sourceSignalsForSources(ctx, cfg, sources, now)
	if err != nil {
		return nil, fmt.Errorf("source backpressure signals: %w", err)
	}
	latchReadAt := time.Now()
	latches, err := s.sourceBackpressureLatches(ctx)
	if err != nil {
		return nil, fmt.Errorf("source backpressure latches: %w", err)
	}
	s.observeSourcePacingLatches(ctx, latches, latchReadAt)
	verdicts := make(map[string]workflow.SourceBackpressureDecision, len(sources))
	for _, source := range sources {
		signal := bySource[source]
		latch := latches[source]
		verdict := workflow.DecideSourceSlowed(
			cfg, signal, workflow.SourceBackpressureLatch{Engaged: latch.Engaged},
			pgshared.EngagedFor(latch, now))
		verdicts[source] = verdict
		if !advance || verdict.Slowed == latch.Engaged {
			if advance {
				s.recordSourceBackpressureStuck(ctx, verdict)
			}
			continue
		}
		if err := s.writeClaimPacingLatch(ctx,
			pacingLatchKey{signal: workflow.ClaimPacingSignalReducerSource, domain: source},
			verdict.Slowed, now); err != nil {
			return nil, fmt.Errorf("source backpressure latch advance: %w", err)
		}
	}
	return verdicts, nil
}

// familyPendingSources resolves one claiming family to the source systems
// with pending workflow work in it.
func (s *WorkflowControlStore) familyPendingSources(
	ctx context.Context,
	selector workflow.ClaimSelector,
) ([]string, error) {
	rows, err := s.database.QueryContext(ctx, familyPendingSourcesQuery,
		string(selector.CollectorKind), selector.CollectorInstanceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var sources []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sources, nil
}

// sourceClaimableSignals reads the grouped per-source claimable reducer
// signal, reusing a cached observation younger than SignalCacheTTL. A zero
// TTL reads every time, which is what the proofs use for determinism.
func (s *WorkflowControlStore) sourceClaimableSignals(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	now time.Time,
) ([]workflow.SourceQueueSignal, error) {
	if cfg.SignalCacheTTL > 0 {
		s.pacingMu.Lock()
		cached := s.sourceSignals
		s.pacingMu.Unlock()
		if cached != nil && !now.Before(cached.at) && now.Sub(cached.at) < cfg.SignalCacheTTL {
			return cached.signals, nil
		}
	}
	rows, err := s.database.QueryContext(ctx, pgshared.SourceClaimableSignalQuery, pgshared.UnpreparedSignalArgs(
		now.UTC(), now.UTC().Add(-cfg.EngageAge), now.UTC().Add(-cfg.ReleaseAge))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var signals []workflow.SourceQueueSignal
	for rows.Next() {
		var source string
		var ageSeconds float64
		var depth, pastEngage, pastRelease int64
		if err := rows.Scan(&source, &ageSeconds, &depth, &pastEngage, &pastRelease); err != nil {
			return nil, err
		}
		age := time.Duration(ageSeconds * float64(time.Second))
		if age < 0 {
			age = 0
		}
		signals = append(signals, workflow.SourceQueueSignal{
			SourceSystem:       source,
			OldestClaimableAge: age,
			ClaimableDepth:     depth,
			RowsPastEngageAge:  pastEngage,
			RowsPastReleaseAge: pastRelease,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cfg.SignalCacheTTL > 0 {
		s.pacingMu.Lock()
		s.sourceSignals = &sourceSignalCache{at: now, signals: signals}
		s.pacingMu.Unlock()
	}
	return signals, nil
}

// sourceBackpressureLatches reads every reducer-source latch row. Each
// missing row reads as disengaged.
func (s *WorkflowControlStore) sourceBackpressureLatches(
	ctx context.Context,
) (map[string]pgshared.SourceLatchState, error) {
	return pgshared.ReadSourceBackpressureLatches(ctx, s.database)
}

// recordSourceBackpressureStuck keeps an overdue engagement loud: the stuck
// counter fires on every consult that finds the source still behind past
// its engagement bound. Nil instruments are a no-op.
func (s *WorkflowControlStore) recordSourceBackpressureStuck(
	ctx context.Context,
	verdict workflow.SourceBackpressureDecision,
) {
	if s.Instruments == nil || !verdict.Stuck {
		return
	}
	if s.Instruments.WorkflowClaimPacingStuckTotal == nil {
		return
	}
	s.Instruments.WorkflowClaimPacingStuckTotal.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrPacingSignal(string(workflow.ClaimPacingSignalReducerSource)),
		telemetry.AttrDomain(verdict.SourceSystem),
	))
}

// recordSourceBackpressureDelay records every paced family grant on the
// pacing delay histogram, labelled with the slowed source. Nil instruments
// are a no-op.
func (s *WorkflowControlStore) recordSourceBackpressureDelay(
	ctx context.Context,
	decision workflow.ClaimPacingDecision,
) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimPacingDelayDuration == nil {
		return
	}
	s.Instruments.WorkflowClaimPacingDelayDuration.Record(ctx, decision.RetryAfter.Seconds(),
		metric.WithAttributes(
			telemetry.AttrPacingSignal(string(workflow.ClaimPacingSignalReducerSource)),
			telemetry.AttrDomain(decision.Domain),
		))
}
