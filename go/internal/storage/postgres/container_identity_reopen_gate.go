// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// The container_image_identity changed-evidence gate (#10878, first domain).
//
// A succeeded container_image_identity item records the identity epoch its
// run read (container_identity_reopen_epochs, migration 318): the count, max
// observed_at, and ordered-set SHA-256 the probe query already returns for
// the active identity set. The deferred-maintenance reopen recomputes the
// epoch once per pass in a MATERIALIZED CTE and re-opens the item only when
// the row is missing, the logic version moved, or any epoch field differs.
// The epoch covers the active identity set fleet-wide, so a quiet fleet
// converges the whole domain to skips; any active-set change moves the
// epoch and re-opens every recorded item, which then re-derives through the
// already-shared once-per-epoch fleet load (IdentityEpochCache).
//
// The epoch CTE reuses probeIdentityEpochQuery verbatim (parenthesized), so
// the gate can never probe a different set than the cache; the
// TestIdentityEpoch* locks on that query keep applying. The max observed_at
// compares as epoch milliseconds: the probe returns timestamptz, the record
// path stores the same instant, and SQL-side NULL (empty set) matches a NULL
// recorded value while a recorded zero time never equals NULL.

// probeIdentityEpoch returns the epoch probe for the identity fact set.
// When an LSN-fenced standby reader is configured (and the store is not pinned
// inside an outer snapshot), the read-only probe is routed through s.lsnReader
// fenced on the primary's current WAL LSN with transparent primary fallback on
// standby lag or 40001 recovery conflict (#12031).
func (s *FactStore) probeIdentityEpoch(ctx context.Context) (identityEpoch, error) {
	if s.database == nil {
		return identityEpoch{}, fmt.Errorf("fact store database is required")
	}
	if s.lsnReader != nil && !s.impactStaticSnapshot {
		minLSN, err := pgshared.ResolveCurrentPrimaryWALMinLSN(ctx, s.database)
		if err != nil {
			return identityEpoch{}, fmt.Errorf("probe identity epoch: %w", err)
		}
		var epoch identityEpoch
		err = s.lsnReader.ReadAtOrAfterLSN(ctx, minLSN, func(attemptCtx context.Context, queryer db.Queryer) error {
			epoch = identityEpoch{}
			probed, probeErr := queryIdentityEpoch(attemptCtx, queryer)
			if probeErr != nil {
				return probeErr
			}
			epoch = probed
			return nil
		})
		if err != nil {
			return identityEpoch{}, err
		}
		return epoch, nil
	}
	return queryIdentityEpoch(ctx, s.database)
}

func queryIdentityEpoch(ctx context.Context, queryer db.Queryer) (identityEpoch, error) {
	return queryEpochWithQuery(ctx, queryer, probeIdentityEpochQuery)
}

// queryEpochWithQuery runs one (count, max(observed_at), fingerprint) epoch
// probe; the 7-arm identity probe and the OCI-only kubernetes correlation
// probe share it.
func queryEpochWithQuery(ctx context.Context, queryer db.Queryer, query string) (identityEpoch, error) {
	epoch, err := activefacts.QueryEpochWithQuery(ctx, queryer, query)
	if err != nil {
		return identityEpoch{}, err
	}
	return identityEpoch{
		count:             epoch.Count,
		maxObservedAt:     epoch.MaxObservedAt,
		activeFingerprint: epoch.ActiveFingerprint,
	}, nil
}

// identitySnapshotProbeError marks an error from queryIdentityEpoch executed
// inside a repeatable-read identity snapshot transaction (#12035). Unwrap keeps
// SQLSTATE 40001 and transport errors visible to LSNFencedReader standby
// fallback while letting IdentityEpochCache classify terminal probe errors as
// identity_epoch_unstable.
type identitySnapshotProbeError struct {
	err error
}

func (e identitySnapshotProbeError) Error() string { return e.err.Error() }
func (e identitySnapshotProbeError) Unwrap() error { return e.err }

func (s *FactStore) activeIdentityLSNReader() db.LSNFencedReader {
	if s.impactStaticSnapshot {
		return nil
	}
	return s.lsnReader
}

func (s *FactStore) supportsIdentityReadSnapshot() bool {
	if s.activeIdentityLSNReader() != nil {
		return true
	}
	return databaseSupportsReadOnlyRepeatableRead(s.database)
}

func databaseSupportsReadOnlyRepeatableRead(database db.ExecQueryer) bool {
	if instrumented, ok := database.(*InstrumentedDB); ok {
		if instrumented == nil {
			return false
		}
		return databaseSupportsReadOnlyRepeatableRead(instrumented.Inner)
	}
	_, ok := database.(db.ReadOnlyRepeatableReadBeginner)
	return ok
}

// loadIdentityFactsWithEpochSnapshot streams active identity facts and probes
// the active identity epoch inside a single read-only repeatable-read
// transaction (#12035, #13184). When s.lsnReader is configured (and not inside
// an outer impact snapshot), it routes through ReadAtOrAfterLSN with
// transparent primary fallback. Because the stream and epoch probe share one
// MVCC snapshot, concurrent multi-scope generation commits cannot tear results.
func (s *FactStore) loadIdentityFactsWithEpochSnapshot(
	ctx context.Context,
	recordProbeDuration func(time.Duration),
) ([]facts.Envelope, identityEpoch, error) {
	var loaded []facts.Envelope
	var snapshotEpoch identityEpoch
	err := pgshared.WithLSNFencedOrRepeatableRead(
		ctx,
		s.database,
		s.activeIdentityLSNReader(),
		func(lsnCtx context.Context) (string, error) {
			return pgshared.ResolveCurrentPrimaryWALMinLSN(lsnCtx, s.database)
		},
		func(attemptCtx context.Context, queryer db.Queryer) error {
			attemptLoaded, loadErr := activefacts.ListActiveContainerImageIdentityFactsStream(attemptCtx, queryer)
			if loadErr != nil {
				return loadErr
			}
			probeStart := time.Now()
			probed, probeErr := queryIdentityEpoch(attemptCtx, queryer)
			if recordProbeDuration != nil {
				recordProbeDuration(time.Since(probeStart))
			}
			if probeErr != nil {
				return identitySnapshotProbeError{err: probeErr}
			}
			loaded = attemptLoaded
			snapshotEpoch = probed
			return nil
		},
	)
	if err != nil {
		return nil, identityEpoch{}, err
	}
	return loaded, snapshotEpoch, nil
}

// identityProbeFlight is one in-flight coalesced identity-epoch probe (#12031).
// Callers with minSeq <= seq share one DB probe on a detached context cancelled
// only when every active waiter's context ends. probe and err are written
// before closing done; activeWaiters and cancel are guarded by IdentityEpochCache.mu.
type identityProbeFlight struct {
	seq           uint64
	done          chan struct{}
	probe         identityEpoch
	err           error
	activeWaiters int
	cancel        context.CancelFunc
}

// probeEpoch coalesces concurrent in-process epoch probes (#12031) with two
// hard invariants: (1) caller cancellation is decoupled so one cancelled waiter
// never aborts the probe for peers, while cancelling all waiters cancels the DB
// probe context; (2) callers with minSeq (or arriving after c.probeBarrier
// advanced) never join an older in-flight probe started before the barrier.
func (c *IdentityEpochCache) probeEpoch(
	ctx context.Context,
	store *FactStore,
	minSeq uint64,
) (identityEpoch, uint64, error) {
	if err := ctx.Err(); err != nil {
		return identityEpoch{}, 0, err
	}
	c.mu.Lock()
	if minSeq < c.probeBarrier {
		minSeq = c.probeBarrier
	}
	pf := c.probeFlight
	if pf != nil && pf.seq >= minSeq {
		pf.activeWaiters++
		c.mu.Unlock()
	} else {
		c.probeSeq++
		if c.probeSeq < minSeq {
			c.probeSeq = minSeq
		}
		probeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		pf = &identityProbeFlight{
			seq:           c.probeSeq,
			done:          make(chan struct{}),
			activeWaiters: 1,
			cancel:        cancel,
		}
		c.probeFlight = pf
		c.mu.Unlock()
		go c.runProbeFlight(probeCtx, store, pf)
	}
	select {
	case <-pf.done:
		return pf.probe, pf.seq, pf.err
	case <-ctx.Done():
		c.mu.Lock()
		pf.activeWaiters--
		var cancelFn context.CancelFunc
		if pf.activeWaiters == 0 {
			if c.probeFlight == pf {
				c.probeFlight = nil
			}
			cancelFn = pf.cancel
			pf.cancel = nil
		}
		c.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		return identityEpoch{}, 0, ctx.Err()
	}
}

func (c *IdentityEpochCache) runProbeFlight(ctx context.Context, store *FactStore, pf *identityProbeFlight) {
	finished := false
	defer func() {
		if r := recover(); r != nil {
			pf.err = fmt.Errorf("identity epoch probe panic: %v", r)
			c.finishProbe(pf)
		} else if !finished {
			pf.err = errors.New("identity epoch probe aborted before it finished")
			c.finishProbe(pf)
		}
	}()
	probe, err := store.probeIdentityEpoch(ctx)
	pf.probe, pf.err = probe, err
	finished = true
	c.finishProbe(pf)
}

func (c *IdentityEpochCache) finishProbe(pf *identityProbeFlight) {
	c.mu.Lock()
	if c.probeFlight == pf {
		c.probeFlight = nil
	}
	cancelFn := pf.cancel
	pf.cancel = nil
	c.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	close(pf.done)
}

func (c *IdentityEpochCache) inFlightProbeWaiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.probeFlight == nil {
		return 0
	}
	return c.probeFlight.activeWaiters
}

// ProbeContainerIdentityEpoch returns the identity epoch the next
// container_image_identity run would read: the count, max observed_at, and
// ordered-set fingerprint of the active identity set. MaxObservedAt is nil
// on an empty set. The container handler records this value after its
// durable write so the deferred-maintenance reopen can skip the item while
// the fleet-wide epoch is unchanged (#10878).
func (s *FactStore) ProbeContainerIdentityEpoch(
	ctx context.Context,
) (reducercontract.ContainerIdentityReopenEpoch, error) {
	probe, err := s.probeIdentityEpoch(ctx)
	if err != nil {
		return reducercontract.ContainerIdentityReopenEpoch{}, err
	}
	epoch := reducercontract.ContainerIdentityReopenEpoch{
		EpochCount:       int64(probe.count),
		EpochFingerprint: probe.activeFingerprint,
	}
	if !probe.maxObservedAt.IsZero() {
		at := probe.maxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &at
	}
	return epoch, nil
}
