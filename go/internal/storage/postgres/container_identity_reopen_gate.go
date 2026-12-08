// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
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

// containerIdentityCurrentEpochCTE recomputes the identity epoch once per
// reopen pass. probeIdentityEpochQuery returns exactly one row; the CTE
// header names its columns positionally so the listing never depends on the
// probe's inner aliases.
const containerIdentityCurrentEpochCTE = `, current_epoch(cnt, max_observed, fingerprint) AS MATERIALIZED (
  ` + probeIdentityEpochQuery + `
)
`

// listContainerIdentityReopenCandidatesQuery is
// ListSucceededReducerWorkItemsByDomainQuery for container_image_identity
// with the changed-evidence verdict: the same replay floor,
// failed-generation exclusion, $1 domain line, stage marker, and order,
// plus one input_changed column. The caller re-opens the rows whose
// input_changed is true and counts the rest as skipped_unchanged.
var listContainerIdentityReopenCandidatesQuery = epochReopenCandidatesQuery(
	containerIdentityCurrentEpochCTE, reducercontract.ContainerImageIdentityLogicVersion,
)

// epochReopenCandidatesQuery builds an epoch-gated reopen listing (#10878):
// an item re-opens when its container_identity_reopen_epochs row is missing,
// was taken under another logic version, or differs from the epoch the
// currentEpochCTE recomputes once per pass. Both epoch-gated domains share
// this one shape and the table, which is keyed by work_item_id alone.
func epochReopenCandidatesQuery(currentEpochCTE string, logicVersion int) string {
	return backfill.ScopeReplayFloorCTE +
		currentEpochCTE +
		`SELECT work.work_item_id,
       (epoch.work_item_id IS NULL
        OR epoch.logic_version IS DISTINCT FROM ` +
		strconv.Itoa(logicVersion) + `
        OR epoch.epoch_count IS DISTINCT FROM current_epoch.cnt
        OR epoch.epoch_max_observed_at IS DISTINCT FROM current_epoch.max_observed
        OR epoch.epoch_fingerprint IS DISTINCT FROM current_epoch.fingerprint) AS input_changed
` +
		backfill.ScopeReplayFloorJoins +
		`CROSS JOIN current_epoch
LEFT JOIN container_identity_reopen_epochs AS epoch
  ON epoch.work_item_id = work.work_item_id
` +
		backfill.ScopeReplayFloorStage +
		`  AND work.domain = $1
` +
		backfill.ScopeReplayFloorBound
}

// recordContainerIdentityReopenEpochQuery stores the identity epoch of a
// container_image_identity run that is about to succeed. The claimant CTE
// fences it on the exact claim, the same predicate the claim-fenced
// resolution activation uses (work_item_id, last_attempt_at, live
// claim_until), and locks that one work-item row FOR NO KEY UPDATE so a
// concurrent reclaim waits or, if it already committed, drops the row on
// the recheck. The upsert keeps the newest claim: a row recorded by a
// later claim is never replaced by an earlier one. Zero rows affected
// means the claim no longer holds the item.
//
// $1 work_item_id, $2 claimed_at (the claim's last_attempt_at), $3
// epoch_count, $4 epoch_max_observed_at (NULL on an empty set), $5
// epoch_fingerprint, $6 logic_version.
var recordContainerIdentityReopenEpochQuery = recordEpochReopenQuery("container_image_identity")

// recordEpochReopenQuery builds the claim-fenced epoch upsert for one
// epoch-gated domain; the domain is a fixed literal so the claimant CTE can
// never fence on another domain's item.
func recordEpochReopenQuery(domain string) string {
	return `
WITH claimant AS MATERIALIZED (
    SELECT work_item_id
    FROM fact_work_items
    WHERE work_item_id = $1
      AND stage = 'reducer'
      AND domain = '` + domain + `'
      AND status IN ('claimed', 'running')
      AND last_attempt_at = $2
      AND claim_until > clock_timestamp()
    FOR NO KEY UPDATE
)
INSERT INTO container_identity_reopen_epochs (
    work_item_id, epoch_count, epoch_max_observed_at, epoch_fingerprint,
    logic_version, claimed_at, recorded_at
)
SELECT claimant.work_item_id, $3, $4, $5, $6, $2, clock_timestamp()
FROM claimant
ON CONFLICT (work_item_id) DO UPDATE
SET epoch_count = EXCLUDED.epoch_count,
    epoch_max_observed_at = EXCLUDED.epoch_max_observed_at,
    epoch_fingerprint = EXCLUDED.epoch_fingerprint,
    logic_version = EXCLUDED.logic_version,
    claimed_at = EXCLUDED.claimed_at,
    recorded_at = EXCLUDED.recorded_at
WHERE container_identity_reopen_epochs.claimed_at <= EXCLUDED.claimed_at
`
}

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
		minLSN, err := resolveCurrentPrimaryWALMinLSN(ctx, s.database)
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
	rows, err := queryer.QueryContext(ctx, query)
	if err != nil {
		return identityEpoch{}, fmt.Errorf("probe identity epoch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return identityEpoch{}, fmt.Errorf("probe identity epoch: no rows returned")
	}
	var count int64
	var maxObservedAt sql.NullTime
	var fingerprint string
	if err := rows.Scan(&count, &maxObservedAt, &fingerprint); err != nil {
		return identityEpoch{}, fmt.Errorf("probe identity epoch scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return identityEpoch{}, fmt.Errorf("probe identity epoch rows: %w", err)
	}
	// A NULL max on an empty set scans to the zero time (stable across probes).
	return identityEpoch{count: int(count), maxObservedAt: maxObservedAt.Time, activeFingerprint: fingerprint}, nil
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

// loadIdentityFactsWithEpochSnapshot loads all active identity fact pages and
// probes the active identity epoch inside a single read-only repeatable-read
// transaction (#12035). When s.lsnReader is configured (and not inside an outer
// impact snapshot), it routes through ReadAtOrAfterLSN with transparent primary
// fallback. Because every page and the epoch probe share one MVCC snapshot,
// concurrent multi-scope generation commits cannot tear the result set.
func (s *FactStore) loadIdentityFactsWithEpochSnapshot(
	ctx context.Context,
	recordProbeDuration func(time.Duration),
) ([]facts.Envelope, identityEpoch, error) {
	var loaded []facts.Envelope
	var snapshotEpoch identityEpoch
	err := withLSNFencedOrRepeatableRead(
		ctx,
		s.database,
		s.activeIdentityLSNReader(),
		func(lsnCtx context.Context) (string, error) {
			return resolveCurrentPrimaryWALMinLSN(lsnCtx, s.database)
		},
		func(attemptCtx context.Context, queryer db.Queryer) error {
			attemptLoaded, loadErr := listActiveContainerImageIdentityFactsPages(attemptCtx, queryer)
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

// RecordContainerIdentityReopenEpoch stores the identity epoch of a
// container_image_identity run that is about to succeed (#10878), fenced on
// the exact claim (workItemID plus claimedAt, the claim's last_attempt_at,
// and a live claim_until). It never recomputes the epoch: the value is the
// one ProbeContainerIdentityEpoch returned for the run. It returns an error
// wrapping reducercontract.ErrExecutionClaimRejected when the claim no
// longer holds the item or a later claim already recorded a row.
func (s IngestionStore) RecordContainerIdentityReopenEpoch(
	ctx context.Context,
	workItemID string,
	claimedAt time.Time,
	epoch reducercontract.ContainerIdentityReopenEpoch,
) error {
	var maxObservedAt any
	if epoch.EpochMaxObservedAt != nil {
		maxObservedAt = epoch.EpochMaxObservedAt.UTC()
	}
	result, err := s.database.ExecContext(ctx, recordContainerIdentityReopenEpochQuery,
		workItemID, claimedAt.UTC(), epoch.EpochCount, maxObservedAt,
		epoch.EpochFingerprint, reducercontract.ContainerImageIdentityLogicVersion,
	)
	if err != nil {
		return fmt.Errorf("record container identity reopen epoch: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record container identity reopen epoch: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record container identity reopen epoch for %s: %w",
			workItemID, reducercontract.ErrExecutionClaimRejected)
	}
	return nil
}

// listContainerIdentityReopenCandidates runs the changed-evidence listing
// and returns the items to re-open plus the count left succeeded (#10878).
func listContainerIdentityReopenCandidates(
	ctx context.Context,
	queryer db.Queryer,
	domain string,
) ([]string, int, error) {
	return listEpochReopenCandidates(ctx, queryer, listContainerIdentityReopenCandidatesQuery, domain)
}

// listEpochReopenCandidates runs one epoch-gated listing built by
// epochReopenCandidatesQuery and splits its rows into the items to re-open
// and the count left succeeded.
func listEpochReopenCandidates(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	domain string,
) ([]string, int, error) {
	rows, err := queryer.QueryContext(ctx, query, domain)
	if err != nil {
		return nil, 0, fmt.Errorf("list %s reopen candidates: %w", domain, err)
	}
	defer func() { _ = rows.Close() }()
	reopen := make([]string, 0)
	skipped := 0
	for rows.Next() {
		var workItemID string
		var inputChanged bool
		if err := rows.Scan(&workItemID, &inputChanged); err != nil {
			return nil, 0, fmt.Errorf("scan %s reopen candidate: %w", domain, err)
		}
		if strings.TrimSpace(workItemID) == "" {
			continue
		}
		if !inputChanged {
			skipped++
			continue
		}
		reopen = append(reopen, workItemID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list %s reopen candidates: %w", domain, err)
	}
	return reopen, skipped, nil
}
