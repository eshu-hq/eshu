// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// The keyed-resweep half of the winners maintainer (#9805): the shared leased
// tick, the keyed tick, and their signals.

// RunKeyedTick claims the resweep lease and runs one keyed resweep, reporting
// what it did. It is RunOnce with the keyed rebuilder: the same lease, the
// same skip and error handling, the same span and signals. The Run loop reads
// Bounded from the result to re-tick immediately while rows are queued.
func (m SupplyChainImpactWinnersMaintainer) RunKeyedTick(ctx context.Context) (SupplyChainImpactWinnersResweep, error) {
	if m.KeyedRebuilder == nil {
		return SupplyChainImpactWinnersResweep{}, fmt.Errorf("supply chain impact winners keyed tick requires a keyed rebuilder")
	}
	result, _, err := m.RunTick(ctx, winnersTickKeyed)
	return result, err
}

// WinnersTick names what one leased tick runs.
type WinnersTick int

const (
	// WinnersTickFull is the unguarded full resweep (RunOnce, the #9774
	// maintainer without a keyed rebuilder).
	WinnersTickFull WinnersTick = iota
	// winnersTickGuardedFull is the contract-guarded full (#11117).
	winnersTickGuardedFull
	// winnersTickKeyed is the keyed tick (#9805).
	winnersTickKeyed
	// winnersTickSupportsReadyFull is the supports-ready full (#10880 PR-C1):
	// it runs on a current contract but stands down under a newer one.
	winnersTickSupportsReadyFull
)

// RunTick is the leased resweep RunOnce, the guarded full and runKeyedTick
// share.
func (m SupplyChainImpactWinnersMaintainer) RunTick(ctx context.Context, tick WinnersTick) (result SupplyChainImpactWinnersResweep, rebuilt bool, err error) {
	if err := m.validate(); err != nil {
		return SupplyChainImpactWinnersResweep{}, false, err
	}
	m.sampleWatermark(ctx)
	m.sampleDirtyLog(ctx)
	if blocked, gateErr := m.SupportsBlocked(ctx, tick.path()); gateErr != nil || blocked {
		return SupplyChainImpactWinnersResweep{SupportsNotReady: blocked}, false, gateErr
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return SupplyChainImpactWinnersResweep{}, false, fmt.Errorf("claim winners lease: %w", ctx.Err())
	}
	claimed, err := m.claimWinnersLease(ctx, 0, 1)
	if err != nil {
		// Release on every claim error: a claim can return granted=true
		// together with an error after committing (#12560).
		claimErr := fmt.Errorf("claim winners lease: %w", err)
		_ = m.releaseWinnersLease(ctx, SupplyChainImpactWinnersDomain, 0, 1, claimErr)
		return SupplyChainImpactWinnersResweep{}, false, claimErr
	}
	if !claimed {
		return SupplyChainImpactWinnersResweep{}, false, nil
	}
	defer func() {
		if relErr := m.releaseWinnersLease(ctx, SupplyChainImpactWinnersDomain, 0, 1, nil); relErr != nil && err == nil {
			err = fmt.Errorf("release winners lease: %w", relErr)
		}
	}()

	ctx, span := m.startResweepSpan(ctx)
	started := time.Now()
	var rbErr error
	switch tick {
	case winnersTickKeyed:
		end := m.Instruments.BeginSupplyChainImpactWinnersResweep(telemetry.SupplyChainImpactWinnersPathKeyed)
		result, rbErr = m.KeyedRebuilder.ResweepWinnersKeyed(ctx)
		end()
	case winnersTickGuardedFull:
		end := m.Instruments.BeginSupplyChainImpactWinnersResweep(telemetry.SupplyChainImpactWinnersPathFull)
		result, rbErr = m.Contract.ResweepWinnersUnlessCurrent(ctx)
		end()
	case winnersTickSupportsReadyFull:
		end := m.Instruments.BeginSupplyChainImpactWinnersResweep(telemetry.SupplyChainImpactWinnersPathFull)
		result, rbErr = m.Contract.ResweepWinnersUnlessNewer(ctx)
		end()
	default:
		end := m.Instruments.BeginSupplyChainImpactWinnersResweep(telemetry.SupplyChainImpactWinnersPathFull)
		result, rbErr = m.Rebuilder.ResweepWinners(ctx)
		end()
	}
	elapsed := time.Since(started)
	if rbErr != nil {
		span.RecordError(rbErr)
		span.SetStatus(codes.Error, "winners resweep failed")
		span.End()
		return SupplyChainImpactWinnersResweep{}, false, fmt.Errorf("resweep winners: %w", rbErr)
	}
	if result.StoodDown {
		span.SetAttributes(attribute.Bool("stood_down", true))
		if m.Logger != nil {
			m.Logger.WarnContext(ctx, "supply chain impact winners tick stood down under the lock: a newer winners contract committed after the decision read",
				"path", tick.path())
		}
		span.End()
		return result, false, nil
	}
	if result.ContractCurrent {
		span.SetAttributes(attribute.Bool("contract_current", true))
		if m.Logger != nil {
			m.Logger.InfoContext(ctx, "supply chain impact winners full resweep not needed: the stored contract is current")
		}
		span.End()
		return result, false, nil
	}
	if result.Skipped {
		m.emitResweepSkipped(ctx, span)
		span.End()
		return result, false, nil
	}
	// The gauge ages the watermark the tick committed, not the Go clock that
	// scheduled it; a rebuilder that predates the committed stamp leaves the
	// maintainer on its own clock as before.
	stamp := result.Watermark
	if stamp.IsZero() {
		stamp = m.now()
	}
	m.emitResweep(ctx, span, stamp, result, elapsed)
	span.End()
	return result, true, nil
}

// sampleDirtyLog feeds the dirty log's depth and oldest-row age to their
// gauges. Like sampleWatermark it runs before the lease claim on every tick, so
// an instance that holds no lease still reports the backlog. A failed read
// keeps the last sample.
func (m SupplyChainImpactWinnersMaintainer) sampleDirtyLog(ctx context.Context) {
	if m.DirtyLogReader == nil || m.Instruments == nil {
		return
	}
	stats, err := m.DirtyLogReader.DirtyLogStats(ctx)
	if err != nil {
		if m.Logger != nil {
			m.Logger.WarnContext(ctx, "supply chain impact winners dirty log stats read failed", "error", err)
		}
		return
	}
	m.Instruments.RecordSupplyChainImpactWinnersDirtyLog(stats.Depth, stats.OldestAge)
	m.Instruments.RecordSupplyChainImpactWinnersStaging(stats.StagingDepth, stats.StagingOldestAge, stats.StagingDepthUpperBound)
	m.Instruments.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(stats.ScopeMarks)
}

// recordKeyedSignals records the keyed tick's counters: keys per sweep and
// identifiers consumed, which are recorded for the keyed path only (a full
// resweep's drained marks are deliberately not counted as consumed), and the capture
// counter for the sources a database trigger owns, which the maintainer can only
// count when it consumes them. fact_upsert and fact_retract are counted by their
// writers once the writer's transaction commits. A tick that started the bounded full sweep past the
// cap reports its trigger-captured rows too, so the trigger sources count on
// either path.
func (m SupplyChainImpactWinnersMaintainer) recordKeyedSignals(ctx context.Context, r SupplyChainImpactWinnersResweep) {
	in := m.Instruments
	if in == nil {
		return
	}
	in.RecordSupplyChainImpactWinnersCapture(ctx, telemetry.SupplyChainImpactWinnersSourceActivation, r.TriggerCaptured.Activation)
	in.RecordSupplyChainImpactWinnersCapture(ctx, telemetry.SupplyChainImpactWinnersSourceOperator, r.TriggerCaptured.Operator)
	in.RecordSupplyChainImpactWinnersCapture(ctx, telemetry.SupplyChainImpactWinnersSourceScanner, r.TriggerCaptured.Scanner)
	if r.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		return
	}
	if in.SupplyChainImpactWinnersKeysPerSweep != nil {
		in.SupplyChainImpactWinnersKeysPerSweep.Record(ctx, r.Keys)
	}
	if in.SupplyChainImpactWinnersIdentifiersConsumed != nil && r.Identifiers > 0 {
		in.SupplyChainImpactWinnersIdentifiersConsumed.Add(ctx, r.Identifiers)
	}
	if r.Bounded && in.SupplyChainImpactWinnersChunkedTicks != nil {
		in.SupplyChainImpactWinnersChunkedTicks.Add(ctx, 1)
	}
}

// WinnersContractAction is what one keyed-maintainer tick runs, decided from
// the persisted winners contract (#11117).
type WinnersContractAction int

const (
	// winnersContractRunFull runs the guarded full: no watermark row, or a
	// NULL or lower stored version. In Postgres the guarded full is the
	// bounded full sweep (#11119): only its final transaction stamps the
	// contract, so while a sweep runs the stored version stays lower, every
	// tick on every pod routes here and resumes the sweep at its persisted
	// cursor, and no keyed tick runs mid-sweep.
	winnersContractRunFull WinnersContractAction = iota
	// WinnersContractRunKeyed runs a keyed tick: the stored version equals
	// this binary's.
	WinnersContractRunKeyed
	// winnersContractStandDown runs nothing: a newer binary's contract is
	// stored, so this binary's statements must not touch the table.
	winnersContractStandDown
)

// DecideWinnersContract maps the stored contract to the tick's action and,
// for a full, its start reason. The decision reads only versions: the hash of
// the covered statements (the rebuild, the keyed build and apply statements and
// the scope-remainder convert) is pinned to the version by a test. A re-pin
// under the same version, allowed only with a byte-identical winners
// differential (#11145), leaves the stored hash stale until the next full;
// that is not a reason to run one. The capture owners, the drains and the
// staged audit are not pinned: a change to them that alters which keys get
// marked or visited needs a version bump by the rule on
// SupplyChainImpactWinnersContractVersion.
func DecideWinnersContract(c SupplyChainImpactWinnersContract) (WinnersContractAction, string) {
	switch {
	case !c.Present:
		return winnersContractRunFull, telemetry.SupplyChainImpactWinnersFullReasonNoWatermark
	case !c.HasVersion || c.StoredVersion < c.BinaryVersion:
		return winnersContractRunFull, telemetry.SupplyChainImpactWinnersFullReasonContractVersion
	case c.StoredVersion == c.BinaryVersion:
		return WinnersContractRunKeyed, ""
	default:
		return winnersContractStandDown, ""
	}
}

// runDecidedContractTick reads the stored contract, records it, and runs what it
// decides. The full-resweep counter and the contract log line mark only a
// guarded full this tick took the lease for and committed (#11177). A tick
// that did not claim the lease, a full skipped behind another instance, and a
// full found already current under the lock all record nothing: that
// instance's commit satisfies them, and the next tick re-reads the row and
// runs keyed. standDown reports a tick that ran nothing because a newer
// contract is stored.
func (m SupplyChainImpactWinnersMaintainer) runDecidedContractTick(ctx context.Context) (result SupplyChainImpactWinnersResweep, contract SupplyChainImpactWinnersContract, standDown bool, err error) {
	contract, err = m.Contract.WinnersContract(ctx)
	if err != nil {
		return SupplyChainImpactWinnersResweep{}, contract, false, fmt.Errorf("read winners contract: %w", err)
	}
	stored := contract.StoredVersion
	if !contract.HasVersion {
		stored = 0
	}
	m.Instruments.RecordSupplyChainImpactWinnersContract(stored, contract.BinaryVersion)
	action, reason := DecideWinnersContract(contract)
	switch action {
	case winnersContractStandDown:
		// The gauges keep reporting the table this binary no longer touches.
		m.sampleWatermark(ctx)
		m.sampleDirtyLog(ctx)
		m.Instruments.RecordSupplyChainImpactWinnersStandDown(ctx)
		return SupplyChainImpactWinnersResweep{}, contract, true, nil
	case WinnersContractRunKeyed:
		result, err = m.RunKeyedTick(ctx)
		if err == nil && result.StoodDown {
			// The next tick's decision read sees the newer version and
			// takes the stand-down branch above, with its edge log.
			m.Instruments.RecordSupplyChainImpactWinnersStandDown(ctx)
			return result, contract, false, nil
		}
		if err == nil && !result.Skipped && result.Path == telemetry.SupplyChainImpactWinnersPathFull {
			m.Instruments.RecordSupplyChainImpactWinnersFullResweep(ctx, fullResweepReason(result, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap))
		}
		return result, contract, false, err
	default:
		var committed bool
		result, committed, err = m.RunTick(ctx, winnersTickGuardedFull)
		if err == nil && committed {
			m.Instruments.RecordSupplyChainImpactWinnersFullResweep(ctx, fullResweepReason(result, reason))
			if m.Logger != nil {
				m.Logger.InfoContext(ctx, "supply chain impact winners full resweep recorded the contract",
					slog.String("reason", fullResweepReason(result, reason)),
					slog.Int64("stored_version", contract.StoredVersion),
					slog.Bool("stored_version_present", contract.HasVersion),
					slog.Int64("binary_version", contract.BinaryVersion),
				)
			}
		}
		return result, contract, false, err
	}
}

// noteStandDown logs the edges of a stand-down, once on entry and once on
// exit, so a stand-down that lasts many ticks logs twice, not every tick. The
// counter records every stand-down tick.
func (m SupplyChainImpactWinnersMaintainer) noteStandDown(ctx context.Context, standingDown *bool, down bool, contract SupplyChainImpactWinnersContract) {
	if down == *standingDown {
		return
	}
	*standingDown = down
	if m.Logger == nil {
		return
	}
	if down {
		m.Logger.WarnContext(ctx, "supply chain impact winners maintainer standing down: a newer winners contract is stored",
			slog.Int64("stored_version", contract.StoredVersion),
			slog.Int64("binary_version", contract.BinaryVersion),
		)
		return
	}
	m.Logger.InfoContext(ctx, "supply chain impact winners maintainer resumed: the stored contract no longer outranks this binary",
		slog.Int64("stored_version", contract.StoredVersion),
		slog.Int64("binary_version", contract.BinaryVersion),
	)
}
