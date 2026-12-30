// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// repoDependencyLeaseReleaseTimeout bounds the release that runs after the
// runner's own context has been cancelled: long enough for one Postgres
// round trip on a loaded host, short enough that shutdown cannot hang on a
// dead backend.
const repoDependencyLeaseReleaseTimeout = 10 * time.Second

// repoDependencyLeaseClaimTimeout bounds one partition lease claim or renewal,
// whether or not the runner's context has been cancelled.
const repoDependencyLeaseClaimTimeout = 10 * time.Second

// errRepoDependencyShutdown marks a cycle cut short by the runner's own
// context ending before anything could have been mutated. runSerial treats it
// as a clean stop rather than a cycle failure.
var errRepoDependencyShutdown = errors.New("repo dependency projection cycle interrupted by shutdown")

// repoDependencyShutdownError wraps both the shutdown marker and the
// cancellation so callers can errors.Is either. It never wraps a quarantine:
// the process is going away, so holding the partition for the lease TTL
// would only strand the next owner (#6747).
func repoDependencyShutdownError(ctx context.Context) error {
	return fmt.Errorf("%w: %w", errRepoDependencyShutdown, ctx.Err())
}

// failCycle classifies a cycle error against the runner's parent context for
// the phases that cannot have mutated anything: the selection scan, the
// empty-cycle exit, and the missing-gate exit. A parent cancellation there is
// shutdown: the caller releases its partition lease and returns the
// cancellation. Everything else keeps the fail-closed quarantine, which
// deliberately holds the lease for the TTL so an uncertain owner cannot
// re-enter before the backend has quiesced. Errors from inside or after the
// acceptance-unit gate never go through here: once the gate has opened, a
// cancelled graph write or an ambiguous Postgres commit may still be
// settling, and evidence-5122-repo-dependency-safety-proof.md reserves the
// lease TTL as that quiescence window even across a process stop.
func (r *RepoDependencyProjectionRunner) failCycle(ctx context.Context, err error, releaseLease *bool) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		*releaseLease = true
		return repoDependencyShutdownError(ctx)
	}
	return r.quarantineLease(err)
}

// releasePartitionLease releases this runner's partition lease through a
// context that survives the runner's own cancellation. Releasing through the
// cancelled context handed Postgres an already-dead request, the error was
// swallowed, and the lease sat held for its full TTL under an owner that no
// longer existed; the next reducer process could not claim the partition and
// its repo_dependency intents stayed nonterminal for that long (#6747 shape
// A, Ifa runs 35165747820 and 35200501470).
//
// claimErr is the claim error that triggered this release, or nil for a
// release at cycle exit. A failed release logs it beside the same domain and
// partition fields the claim warning carries, so an operator can tie the two
// lines together (#12508).
func (r *RepoDependencyProjectionRunner) releasePartitionLease(ctx context.Context, claimErr error) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repoDependencyLeaseReleaseTimeout)
	defer cancel()
	err := r.LeaseManager.ReleasePartitionLease(
		releaseCtx,
		reducercontract.DomainRepoDependency,
		r.Config.partitionID(),
		r.Config.partitionCount(),
		r.Config.leaseOwner(),
	)
	if err == nil || r.Logger == nil {
		return
	}
	attrs := []any{
		log.Domain(reducercontract.DomainRepoDependency),
		slog.Int("partition_id", r.Config.partitionID()),
		slog.Int("partition_count", r.Config.partitionCount()),
		slog.String("lease_owner", r.Config.leaseOwner()),
		slog.Float64(telemetry.LogKeyLeaseTTLSeconds, r.Config.leaseTTL().Seconds()),
		log.Err(err),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	}
	if claimErr != nil {
		attrs = append(attrs,
			slog.String("release_trigger", "claim_error"),
			slog.String("claim_error", claimErr.Error()))
	} else {
		attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
	}
	r.Logger.WarnContext(releaseCtx, "repo dependency partition lease release failed; the lease may stay held until its TTL", attrs...)
}

// claimPartitionLease claims or renews this runner's partition lease on a
// context that survives shutdown, bounded by repoDependencyLeaseClaimTimeout,
// so shutdown never abandons a claim mid-statement (#12508).
//
// The outcome is not always known: at that bound, or on a lost connection, the
// claim can still be in flight at the server. The release that follows orders
// itself behind it only as far as the lease store does. The Postgres store
// takes the claim's domain lock, so a claim that holds that lock when the
// release asks for it commits before the release's UPDATE runs. A claim
// already waiting on the lock also went first in the store's live test, but
// PostgreSQL does not document the grant order among lock waiters, so that
// case is tested, not guaranteed. A claim that asks only after the release
// holds the lock can commit after it; its lease then lasts until its TTL.
//
// The claim and the release each have a 10s bound and neither is cut short by
// shutdown, so a stalled database can delay shutdown by up to 20s.
func (r *RepoDependencyProjectionRunner) claimPartitionLease(ctx context.Context) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repoDependencyLeaseClaimTimeout)
	defer cancel()
	return r.LeaseManager.ClaimPartitionLease(
		claimCtx,
		reducercontract.DomainRepoDependency,
		r.Config.partitionID(),
		r.Config.partitionCount(),
		r.Config.leaseOwner(),
		r.Config.leaseTTL(),
	)
}

// warnClaimErrorAtShutdown reports a claim failure that shutdown would hide:
// runSerial treats the shutdown marker as a clean stop and logs nothing, so a
// failing lease store would otherwise leave no operator signal (#12508).
func (r *RepoDependencyProjectionRunner) warnClaimErrorAtShutdown(ctx context.Context, err error) {
	if r.Logger == nil {
		return
	}
	r.Logger.WarnContext(
		ctx,
		"repo dependency partition lease claim failed during shutdown",
		log.Domain(reducercontract.DomainRepoDependency),
		slog.Int("partition_id", r.Config.partitionID()),
		slog.Int("partition_count", r.Config.partitionCount()),
		slog.String("lease_owner", r.Config.leaseOwner()),
		log.Err(err),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

// renewLeaseOnTicks renews the partition lease once per tick until ctx ends or
// done closes. A failed or refused renewal is reported to fail and ends the loop.
//
// A renewal runs to completion once started; the loop returns only after it.
// So a caller that waits for this loop after closing done knows no renewal is
// still in flight, and none starts later.
func (r *RepoDependencyProjectionRunner) renewLeaseOnTicks(
	ctx context.Context,
	done <-chan struct{},
	ticks <-chan time.Time,
	fail func(error),
) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticks:
			// select picks at random among ready cases, so a stop can be
			// ready beside the tick. Re-check it, so a stop seen here skips
			// the renewal. A stop that lands after this re-check still lets
			// this one renewal start; the loop then returns after it.
			select {
			case <-done:
				return
			default:
			}
			if ctx.Err() != nil {
				return
			}
			claimed, err := r.claimPartitionLease(ctx)
			if err != nil {
				fail(err)
				return
			}
			if !claimed {
				fail(errors.New("repo dependency lease heartbeat lost ownership"))
				return
			}
		}
	}
}

func (r *RepoDependencyProjectionRunner) quarantineLease(err error) error {
	if err == nil {
		return nil
	}
	return &repoDependencyLeaseQuarantineError{delay: r.Config.leaseTTL(), cause: err}
}

// repoDependencyLeaseQuarantineError keeps an uncertain shard owner from
// re-entering before every canceled or ambiguous graph transaction has had the
// full lease window to quiesce.
type repoDependencyLeaseQuarantineError struct {
	delay time.Duration
	cause error
}

func (e *repoDependencyLeaseQuarantineError) Error() string {
	return fmt.Sprintf("quarantine repo dependency lease for %s: %v", e.delay, e.cause)
}

func (e *repoDependencyLeaseQuarantineError) Unwrap() error {
	return e.cause
}

func repoDependencyQuarantineDelay(err error, fallback time.Duration) time.Duration {
	var quarantineErr *repoDependencyLeaseQuarantineError
	if err != nil && errors.As(err, &quarantineErr) && quarantineErr.delay > fallback {
		return quarantineErr.delay
	}
	return fallback
}

func repoDependencyLeaseQuarantineReason(err error) string {
	var quarantineErr *repoDependencyLeaseQuarantineError
	if !errors.As(err, &quarantineErr) {
		return "not_quarantined"
	}
	// Heartbeat first: a renewal can fail on its own deadline, and a lost
	// heartbeat also cancels the work, whose error is joined beside it.
	var heartbeatErr *repoDependencyHeartbeatError
	if errors.As(quarantineErr.cause, &heartbeatErr) {
		return "heartbeat_lost"
	}
	if errors.Is(quarantineErr.cause, context.DeadlineExceeded) {
		return "cycle_deadline"
	}
	return "cycle_error"
}

// repoDependencyHeartbeatError marks a lease renewal that failed or was
// refused while a cycle was running.
type repoDependencyHeartbeatError struct {
	cause error
}

func (e *repoDependencyHeartbeatError) Error() string {
	return fmt.Sprintf("repo dependency lease heartbeat failed: %v", e.cause)
}

func (e *repoDependencyHeartbeatError) Unwrap() error {
	return e.cause
}

// repoDependencyDeadLetterCooldown remembers one acceptance unit temporarily
// skipped in selection because its active-generation workload_materialization
// item is dead-lettered (#11874). Storing the exact blocked acceptance keys
// and generation lets a newer accepted generation for the blocked scope/run
// clear the cooldown immediately without false invalidation when selection
// slices are truncated at BatchLimit or SplitCoveredByFullSuccessorRows drains
// older full generations from active rows.
type repoDependencyDeadLetterCooldown struct {
	until               time.Time
	blockedGenerationID string
	blockedKeys         []sharedintent.AcceptanceKey
}

func (r *RepoDependencyProjectionRunner) isDeadLetterDeferred(
	acceptanceUnitID string,
	observedAcceptance map[sharedintent.AcceptanceKey]string,
	now time.Time,
) bool {
	if len(r.deadLetterCooldowns) == 0 {
		return false
	}
	entry, ok := r.deadLetterCooldowns[acceptanceUnitID]
	if !ok {
		return false
	}
	if !now.Before(entry.until) {
		delete(r.deadLetterCooldowns, acceptanceUnitID)
		return false
	}
	for _, key := range entry.blockedKeys {
		acceptedGen, observed := observedAcceptance[key]
		if observed && acceptedGen != entry.blockedGenerationID {
			delete(r.deadLetterCooldowns, acceptanceUnitID)
			return false
		}
	}
	return true
}

func (r *RepoDependencyProjectionRunner) markDeadLetterDeferred(
	acceptanceUnitID string,
	blockedGenerationID string,
	blockedKeys []sharedintent.AcceptanceKey,
	now time.Time,
) {
	if r.deadLetterCooldowns == nil {
		r.deadLetterCooldowns = make(map[string]repoDependencyDeadLetterCooldown)
	}
	for unitID, entry := range r.deadLetterCooldowns {
		if !now.Before(entry.until) {
			delete(r.deadLetterCooldowns, unitID)
		}
	}
	r.deadLetterCooldowns[acceptanceUnitID] = repoDependencyDeadLetterCooldown{
		until:               now.Add(r.Config.deadLetterCooldown()),
		blockedGenerationID: blockedGenerationID,
		blockedKeys:         blockedKeys,
	}
}

func (r *RepoDependencyProjectionRunner) clearDeadLetterDeferred(acceptanceUnitID string) {
	delete(r.deadLetterCooldowns, acceptanceUnitID)
}

func (r *RepoDependencyProjectionRunner) deferDeadLetteredAcceptanceUnit(
	ctx context.Context,
	acceptanceUnitID string,
	request workloadMaterializationReplayRequest,
	now time.Time,
	rows []sharedintent.Row,
) {
	blockedKeys := repoDependencyBlockedAcceptanceKeys(rows, request)
	r.markDeadLetterDeferred(acceptanceUnitID, strings.TrimSpace(request.generationID), blockedKeys, now)
	r.recordRepoDependencyDeadLetterDeferred(ctx, acceptanceUnitID, request)
}

// repoDependencyCycleProbeCache shares generation-freshness and read-only
// dead-letter probe answers across selection widen rounds and acceptance-unit
// projection within a single processOnce cycle (#11874). Keys already proven
// healthy in selection hit the cache during pre-write projection with zero
// extra database queries, while keys newly loaded inside processAcceptanceUnit
// (for example beyond BatchLimit) are still probed before graph writes.
type repoDependencyCycleProbeCache struct {
	freshness    *repoDependencyGenerationFreshness
	deadLettered map[workloadMaterializationReplayRequest]bool
}

func (r *RepoDependencyProjectionRunner) newCycleProbeCache() *repoDependencyCycleProbeCache {
	return &repoDependencyCycleProbeCache{
		freshness:    r.newGenerationFreshness(),
		deadLettered: make(map[workloadMaterializationReplayRequest]bool),
	}
}

func (r *RepoDependencyProjectionRunner) selectAcceptanceUnitWork(ctx context.Context, now time.Time) (string, int, []string, error) {
	return r.selectAcceptanceUnitWorkWithCache(ctx, now, r.newCycleProbeCache())
}

// findDeadLetteredWorkloadRequest checks read-only whether any active-generation
// workload_materialization target for rows is already in status = 'dead_letter'
// without scheduling a replay (#11874). Retired generations are skipped cleanly
// so #7670 retirement drain still proceeds.
func (r *RepoDependencyProjectionRunner) findDeadLetteredWorkloadRequest(
	ctx context.Context,
	rows []sharedintent.Row,
	probeCache *repoDependencyCycleProbeCache,
) (*workloadMaterializationReplayRequest, error) {
	checker, ok := r.WorkloadMaterializationReplayer.(WorkloadMaterializationDeadLetterChecker)
	if !ok {
		return nil, nil
	}
	if probeCache == nil {
		probeCache = r.newCycleProbeCache()
	}
	if probeCache.freshness == nil {
		probeCache.freshness = r.newGenerationFreshness()
	}
	if probeCache.deadLettered == nil {
		probeCache.deadLettered = make(map[workloadMaterializationReplayRequest]bool)
	}
	requests := repoDependencyDeadLetterProbeRequests(rows)
	for _, request := range requests {
		retired, err := probeCache.freshness.retired(ctx, request.scopeID, request.generationID)
		if err != nil {
			return nil, err
		}
		if retired {
			continue
		}
		deadLettered, cached := probeCache.deadLettered[request]
		if !cached {
			deadLettered, err = checker.IsWorkloadMaterializationDeadLettered(
				ctx, request.scopeID, request.generationID, request.entityKey,
			)
			if err != nil {
				return nil, fmt.Errorf(
					"check dead-lettered workload materialization for scope %q generation %q entity %q: %w",
					request.scopeID, request.generationID, request.entityKey, err,
				)
			}
			probeCache.deadLettered[request] = deadLettered
		}
		if !deadLettered {
			continue
		}
		retiredNow, err := probeCache.freshness.retiredNow(ctx, request.scopeID, request.generationID)
		if err != nil {
			return nil, err
		}
		if retiredNow {
			// Retired generations are not dead-letter-blocked; let
			// dropRetiredFenceRequests record the single inactive_generation
			// skip when the unit projects.
			continue
		}
		deferred := request
		return &deferred, nil
	}
	return nil, nil
}

func repoDependencyDeadLetterProbeRequests(rows []sharedintent.Row) []workloadMaterializationReplayRequest {
	seen := make(map[string]struct{}, len(rows))
	requests := make([]workloadMaterializationReplayRequest, 0, len(rows))
	for _, row := range rows {
		scopeID := strings.TrimSpace(row.ScopeID)
		generationID := strings.TrimSpace(row.GenerationID)
		entityKey := repoDependencyReplayEntityKey(row)
		if scopeID == "" || generationID == "" || entityKey == "" {
			continue
		}
		key := scopeID + "\x00" + generationID + "\x00" + entityKey
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		requests = append(requests, workloadMaterializationReplayRequest{
			scopeID:      scopeID,
			generationID: generationID,
			entityKey:    entityKey,
		})
	}
	sort.Slice(requests, func(i, j int) bool {
		if requests[i].scopeID != requests[j].scopeID {
			return requests[i].scopeID < requests[j].scopeID
		}
		if requests[i].generationID != requests[j].generationID {
			return requests[i].generationID < requests[j].generationID
		}
		return requests[i].entityKey < requests[j].entityKey
	})
	return requests
}

func repoDependencyBlockedAcceptanceKeys(
	rows []sharedintent.Row,
	request workloadMaterializationReplayRequest,
) []sharedintent.AcceptanceKey {
	scopeID := strings.TrimSpace(request.scopeID)
	generationID := strings.TrimSpace(request.generationID)
	seen := make(map[sharedintent.AcceptanceKey]struct{})
	keys := make([]sharedintent.AcceptanceKey, 0, 1)
	for _, row := range rows {
		if strings.TrimSpace(row.ScopeID) != scopeID || strings.TrimSpace(row.GenerationID) != generationID {
			continue
		}
		key, ok := row.AcceptanceKey()
		if !ok {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	return keys
}

func recordObservedRepoDependencyAcceptance(
	observedByUnit map[string]map[sharedintent.AcceptanceKey]string,
	unitID string,
	key sharedintent.AcceptanceKey,
	acceptedGeneration string,
) {
	unitMap := observedByUnit[unitID]
	if unitMap == nil {
		unitMap = make(map[sharedintent.AcceptanceKey]string)
		observedByUnit[unitID] = unitMap
	}
	unitMap[key] = strings.TrimSpace(acceptedGeneration)
}
