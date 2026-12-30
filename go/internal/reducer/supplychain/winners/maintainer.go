// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
)

// SupplyChainImpactWinnersDomain defines a supply-chain domain constant in the winners package.
const

// SupplyChainImpactWinnersDomain names the maintainer's single-owner lease
// partition. It is not a shared-projection edge domain; it only scopes the
// lease so one instance resweeps at a time.
SupplyChainImpactWinnersDomain = "supply_chain_impact_winners"

const defaultSupplyChainImpactWinnersLeaseOwner = "supply-chain-impact-winners-maintainer"

const defaultSupplyChainImpactWinnersInterval = 30 * time.Second

const defaultSupplyChainImpactWinnersLeaseTTL = 60 * time.Second

const maxSupplyChainImpactWinnersBackoff = 5 * time.Minute

// SupplyChainImpactWinnersRebuilder reconciles the winners table to the current
// active impact-fact set and reports what the resweep wrote. Implemented by
// supplywinners.SupplyChainImpactWinnersStore.ResweepWinners.
type SupplyChainImpactWinnersRebuilder = contractsupply.SupplyChainImpactWinnersRebuilder

// SupplyChainImpactWinnersWatermarkReader reads the committed read watermark. ok
// is false until the first resweep commits.
type SupplyChainImpactWinnersWatermarkReader = contractsupply.SupplyChainImpactWinnersWatermarkReader

// WinnersChunkTruncatedByIdentifiers defines a supply-chain domain constant in the winners package.
const

// WinnersChunkTruncatedByIdentifiers means the post-expansion
// identifier bound stopped admission.
WinnersChunkTruncatedByIdentifiers = contractsupply.WinnersChunkTruncatedByIdentifiers

// WinnersChunkTruncatedByScannedCopies defines a supply-chain domain constant in the winners package.
const

// WinnersChunkTruncatedByScannedCopies means the scanned-copies budget
// stopped admission.
WinnersChunkTruncatedByScannedCopies = contractsupply.WinnersChunkTruncatedByScannedCopies

// WinnersChunkTruncatedByBoth defines a supply-chain domain constant in the winners package.
const

// WinnersChunkTruncatedByBoth means the identifier set passed the
// identifier bound and the budgeted prefix then spent the
// scanned-copies budget too.
WinnersChunkTruncatedByBoth = contractsupply.WinnersChunkTruncatedByBoth

// WinnersChunkTruncatedByScannedVolume defines a supply-chain domain constant in the winners package.
const

// WinnersChunkTruncatedByScannedVolume means the first admitted
// identifier alone held more pre-filter copies than the scanned-volume
// escape threshold (#11442): the tick admitted nothing on the keyed
// path and handed the table to the bounded full sweep. It reaches a
// result only on the prefold tick that defers the sweep start; a tick
// that starts the sweep reports the sweep's own result instead.
WinnersChunkTruncatedByScannedVolume = contractsupply.WinnersChunkTruncatedByScannedVolume

// WinnersProbeVariantTop1 defines a supply-chain domain constant in the winners package.
const

// WinnersProbeVariantTop1 means the tick probed with the marker-gated
// TOP-1 text over the covering winner index: narrow ranking rows,
// index-only, no heap fetch per copy.
WinnersProbeVariantTop1 = contractsupply.WinnersProbeVariantTop1

// WinnersProbeVariantFallback defines a supply-chain domain constant in the winners package.
const

// WinnersProbeVariantFallback means the tick probed with the shipped
// payload-expression text: the key-presence fill marker was incomplete,
// so the tick ran the pre-marker fallback that is correct on
// unfilled rows.
WinnersProbeVariantFallback = contractsupply.WinnersProbeVariantFallback

// SupplyChainImpactWinnersResweep is what one resweep did. Inserted, Updated and
// Deleted are the rows it wrote a version for; Unchanged is the count of current
// winners it compared and skipped.
type SupplyChainImpactWinnersResweep = contractsupply.SupplyChainImpactWinnersResweep

// WinnersTriggerCaptured is the dirty-log marks one keyed tick consumed
// (dirty_version sums since #10827: one consumed row counts every mark it
// collapsed), by the capture sources a database trigger owns (#9805). It is
// a plain struct so a resweep result stays comparable.
type WinnersTriggerCaptured = contractsupply.WinnersTriggerCaptured

// SupplyChainImpactWinnersLeaseManager is the single-owner lease seam, satisfied
// by the existing shared-intent partition lease store.
type SupplyChainImpactWinnersLeaseManager interface {
	ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error)
	ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error
}

// SupplyChainImpactWinnersMaintainer runs the periodic atomic resweep.
type SupplyChainImpactWinnersMaintainer struct {
	Rebuilder    SupplyChainImpactWinnersRebuilder
	LeaseManager SupplyChainImpactWinnersLeaseManager
	// WatermarkReader is optional. When set, every tick feeds the committed
	// watermark to the age gauge, whatever the tick then does, so the gauge keeps
	// climbing on an instance that holds no lease or has a failing resweep.
	WatermarkReader SupplyChainImpactWinnersWatermarkReader
	// Now defaults to time.Now (UTC stamped at use). Injected in tests.
	Now func() time.Time
	// Sleep waits d or returns early when ctx is cancelled; defaults to a
	// timer wait. Injected in tests to observe cadence: a Bounded keyed tick
	// re-ticks immediately instead of waiting out the interval (#10706).
	Sleep func(context.Context, time.Duration) error
	// Interval is the resweep cadence; defaults to 30s.
	Interval time.Duration
	// LeaseOwner identifies this instance; defaults to a stable owner name.
	LeaseOwner string
	// LeaseTTL bounds a lost-owner takeover; defaults to 60s.
	LeaseTTL time.Duration
	Logger   *slog.Logger
	// Instruments and Tracer are optional. Nil records nothing and starts no
	// span, byte-identical to the behavior before #9774.
	Instruments *telemetry.Instruments
	Tracer      trace.Tracer
	// KeyedRebuilder and DirtyLogReader enable the keyed resweep of #9805. With
	// KeyedRebuilder nil the maintainer is the full-resweep maintainer of #9774.
	// With a KeyedRebuilder, Run decides every tick from the persisted winners
	// contract (#11117): no watermark row, a NULL or a lower stored version runs
	// one guarded full, an equal version runs keyed ticks, and a higher version
	// stands down. A roll with a matching contract runs no full. DirtyLogReader
	// feeds the dirty-log gauges every tick.
	KeyedRebuilder SupplyChainImpactWinnersKeyedRebuilder
	DirtyLogReader SupplyChainImpactWinnersDirtyLogReader
	// Contract decides each keyed-maintainer tick from the persisted winners
	// contract (#11117): no watermark row, a NULL or a lower stored version
	// runs one guarded full across every instance; an equal version runs keyed
	// ticks; a higher version stands this binary down. It is required with a
	// KeyedRebuilder.
	Contract SupplyChainImpactWinnersContractStore
	// SupportsGate gates every tick on the supports table the maintainer's
	// inputs read (#10880 PR-C1). Nil disables the gate (tests of the
	// maintainer's other contracts); production wiring always sets it.
	SupportsGate SupplyChainImpactWinnersSupportsGateReader
	// ShardCount selects the number of concurrent hash-sharded keyed workers
	// (#11940). Zero or 1 runs the single-flight maintainer; 16 runs 16
	// independent shard workers with per-shard partition leases and advisory
	// locks.
	ShardCount int
}

func (m SupplyChainImpactWinnersMaintainer) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

// IntervalMethod handles this operation in the winners package.
func (m SupplyChainImpactWinnersMaintainer) IntervalMethod() time.Duration {
	if m.Interval > 0 {
		return m.Interval
	}
	return defaultSupplyChainImpactWinnersInterval
}

func (m SupplyChainImpactWinnersMaintainer) leaseOwner() string {
	if m.LeaseOwner != "" {
		return m.LeaseOwner
	}
	return defaultSupplyChainImpactWinnersLeaseOwner
}

func (m SupplyChainImpactWinnersMaintainer) leaseTTL() time.Duration {
	if m.LeaseTTL > 0 {
		return m.LeaseTTL
	}
	return defaultSupplyChainImpactWinnersLeaseTTL
}

func (m SupplyChainImpactWinnersMaintainer) validate() error {
	if m.Rebuilder == nil {
		return fmt.Errorf("supply chain impact winners maintainer requires a rebuilder")
	}
	if m.LeaseManager == nil {
		return fmt.Errorf("supply chain impact winners maintainer requires a lease manager")
	}
	if m.KeyedRebuilder != nil && m.Contract == nil {
		return fmt.Errorf("supply chain impact winners maintainer requires a contract store with a keyed rebuilder")
	}
	return nil
}

// RunOnce claims the single-owner lease and, if acquired, runs one atomic
// full resweep. It returns rebuilt=true only when this instance held the lease
// and the resweep committed; a resweep skipped because another is in flight
// returns rebuilt=false and no error. The lease is always released before
// returning so a crashed/slow instance does not block takeover beyond the TTL.
func (m SupplyChainImpactWinnersMaintainer) RunOnce(ctx context.Context) (rebuilt bool, err error) {
	_, rebuilt, err = m.RunTick(ctx, WinnersTickFull)
	return rebuilt, err
}

// Run resweeps immediately and then on the configured cadence until ctx is
// cancelled. Without a KeyedRebuilder every tick is a full resweep (#9774).
// With one, every tick first reads the persisted winners contract (#11117):
// no watermark row, a NULL or a lower stored version runs the guarded full,
// which every instance attempts and exactly one commits; an equal version runs
// a keyed tick; a higher version stands this binary down. The audit runs on its
// own cadence beside them, only while the contract matches. Errors are logged
// and retried with exponential backoff capped at
// maxSupplyChainImpactWinnersBackoff; the loop never exits on a transient
// resweep error so the read model keeps converging.
func (m SupplyChainImpactWinnersMaintainer) Run(ctx context.Context) error {
	if err := m.validate(); err != nil {
		return err
	}
	if m.ShardCount > 1 && m.KeyedRebuilder != nil {
		if sharded, ok := m.KeyedRebuilder.(SupplyChainImpactWinnersShardedKeyedRebuilder); ok {
			return m.runSharded(ctx, sharded)
		}
	}
	backoff := m.IntervalMethod()
	standingDown, supportsWaiting := false, false
	for {
		if ctx.Err() != nil {
			return nil
		}
		var err error
		var bounded bool
		if m.KeyedRebuilder != nil {
			var res SupplyChainImpactWinnersResweep
			var down bool
			var contract SupplyChainImpactWinnersContract
			res, contract, down, err = m.RunContractTick(ctx)
			bounded = err == nil && !res.Skipped && res.Bounded
			if err == nil {
				m.noteStandDown(ctx, &standingDown, down, contract)
				m.noteSupportsWaiting(ctx, &supportsWaiting, res.SupportsNotReady)
			}
		} else {
			_, err = m.RunOnce(ctx)
		}
		switch {
		case err != nil:
			if m.Logger != nil {
				m.Logger.Error("supply chain impact winners resweep failed", "error", err)
			}
			backoff *= 2
			if backoff > maxSupplyChainImpactWinnersBackoff {
				backoff = maxSupplyChainImpactWinnersBackoff
			}
		case bounded:
			// Rows are still queued: re-tick immediately instead of idling
			// out the cadence in front of the backlog (#10706).
			backoff = 0
		default:
			backoff = m.IntervalMethod()
		}
		if err := m.sleep(ctx, backoff); err != nil {
			return nil
		}
	}
}

// sleep waits for d or returns early when ctx is cancelled, through the
// injected Sleeper when one is set.
func (m SupplyChainImpactWinnersMaintainer) sleep(ctx context.Context, d time.Duration) error {
	if m.Sleep != nil {
		return m.Sleep(ctx, d)
	}
	return m.wait(ctx, d)
}

// wait sleeps for d or returns early when ctx is cancelled.
func (m SupplyChainImpactWinnersMaintainer) wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// fullResweepReason is the reason label of a committed full: the bounded
// sweep's start reason when the store reports one (a sweep can start on one
// route and finish on another, #11119), else the route that ran it.
func fullResweepReason(r SupplyChainImpactWinnersResweep, route string) string {
	if r.FullSweepReason != "" {
		return r.FullSweepReason
	}
	return route
}
