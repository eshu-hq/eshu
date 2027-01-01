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

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	defaultRepoDependencyLeaseOwner      = "repo-dependency-projection-runner"
	maxRepoDependencyPollInterval        = 5 * time.Second
	maxRepoDependencyAcceptanceScanLimit = 10_000
)

// RepoDependencyProjectionIntentReader reads repo-dependency intents by domain
// and by source-repo-owned acceptance unit.
// RepoDependencyProjectionIntentReader aliases the Layer 0 intent reader port.
type RepoDependencyProjectionIntentReader = reducer.RepoDependencyProjectionIntentReader[model.Row]

// RepoDependencyProjectionRunner processes repo-dependency shared intents one
// source repository at a time so repo-wide retractions cannot race with
// partition-sliced snapshots.
type RepoDependencyProjectionRunner struct {
	IntentReader                    RepoDependencyProjectionIntentReader
	LeaseManager                    model.PartitionLeaseManager
	AcceptanceUnitGate              RepoDependencyAcceptanceUnitGate
	EdgeWriter                      model.EdgeWriter
	WorkloadMaterializationReplayer family.WorkloadMaterializationReplayer
	// WorkloadReadinessPrefetch reports whether RUNS_ON endpoint materialization
	// committed before the repo-dependency acceptance unit may write its edges.
	WorkloadReadinessPrefetch readiness.ReadinessPrefetch
	AcceptedGen               model.AcceptedGenerationLookup
	AcceptedGenPrefetch       model.AcceptedGenerationPrefetch
	// GenerationFreshness reports whether a replay request's generation is
	// still its scope's active generation (#7670). A generation retired after
	// its acceptance row was written has nothing left to replay, so the runner
	// skips it instead of failing the cycle. Nil keeps every request on the
	// replayer, which then fails closed on an unscheduled replay, including a
	// superseded stable item it cannot prove retired.
	GenerationFreshness reducercontract.GenerationFreshnessCheck
	// CanonicalQuiescence holds the lane until every code scope's active
	// generation has committed canonical nodes (#6184). The lane's artifact
	// and edge writes MATCH Repository nodes from both the source and
	// target repos, so an intent drained before either side commits is lost
	// silently. Nil preserves the pre-#6184 behavior.
	CanonicalQuiescence CanonicalCodeQuiescenceChecker
	// ProjectionEpoch is the target repo_dependency graph-write epoch stamped on
	// completed intents. Zero disables epoch stamping and stale-epoch reopening.
	ProjectionEpoch    int
	StaleEpochReopener RepoDependencyStaleEpochReopener
	Config             RepoDependencyProjectionRunnerConfig
	Wait               func(context.Context, time.Duration) error

	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
	Logger      *slog.Logger

	// leaseContended remembers that the last claim was refused because another
	// owner holds this partition, so contention is logged once per episode
	// rather than once per poll. Each fixed shard copies the runner and owns
	// its own flag; only the runner's own goroutine touches it.
	leaseContended bool

	// deadLetterCooldowns remembers acceptance units deferred because their
	// active-generation workload_materialization item is dead-lettered (#11874),
	// so selection rotates past them without stalling healthy repositories or
	// re-probing Postgres on every cycle. Owned exclusively by this runner's
	// goroutine; runRepoDependencyProjection clears it on each shard copy.
	deadLetterCooldowns map[string]repoDependencyDeadLetterCooldown
}

// Run drains repo-dependency work until the context is canceled.
func (r *RepoDependencyProjectionRunner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	return runRepoDependencyProjection(ctx, r)
}

func (r *RepoDependencyProjectionRunner) runSerial(ctx context.Context) error {
	consecutiveEmpty := 0
	for {
		if ctx.Err() != nil {
			return nil
		}

		cycleStart := time.Now()
		result, err := r.runOneCycle(ctx)
		if err != nil {
			if errors.Is(err, errRepoDependencyShutdown) {
				// Shutdown before any mutation (#6747): the cycle already
				// released its lease and there is nothing to quarantine. A
				// shutdown inside the acceptance-unit gate arrives as a
				// quarantine instead and is recorded below like any other.
				return nil
			}
			consecutiveEmpty++
			r.recordRepoDependencyCycleFailure(ctx, err, time.Since(cycleStart).Seconds())
			delay := repoDependencyQuarantineDelay(
				err,
				repoDependencyPollBackoff(r.Config.pollInterval(), consecutiveEmpty),
			)
			if err := r.wait(ctx, delay); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("wait for repo dependency work: %w", err)
			}
			continue
		}
		if result.ProcessedIntents > 0 || result.ReopenedStaleEpochIntents > 0 {
			consecutiveEmpty = 0
			continue
		}
		// A quiescence-blocked cycle is neither work nor idleness: the lane
		// is held shut by the canonical-code gate, so reset the empty
		// backoff and re-poll at the base interval instead of backing off
		// into a sleep that delays post-quiescence recovery. Mirrors the
		// code-call lane's BlockedReadiness branch.
		if result.BlockedReadiness > 0 {
			consecutiveEmpty = 0
			if err := r.wait(ctx, r.Config.pollInterval()); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("wait for repo dependency readiness: %w", err)
			}
			continue
		}

		consecutiveEmpty++
		if err := r.wait(ctx, repoDependencyPollBackoff(r.Config.pollInterval(), consecutiveEmpty)); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("wait for repo dependency work: %w", err)
		}
	}
}

func (r *RepoDependencyProjectionRunner) runOneCycle(ctx context.Context) (worker.PartitionProcessResult, error) {
	result, err := r.processOnce(ctx, time.Now().UTC())
	if err != nil {
		return worker.PartitionProcessResult{}, err
	}
	return result, nil
}

func (r *RepoDependencyProjectionRunner) processOnce(ctx context.Context, now time.Time) (worker.PartitionProcessResult, error) {
	cycleStart := time.Now()
	claimStart := time.Now()
	result := worker.PartitionProcessResult{}
	// #6184: hold the whole lane while any code scope's canonical nodes are
	// uncommitted, before claiming the lease. See CanonicalCodeQuiescenceChecker.
	if r.CanonicalQuiescence != nil {
		gateStart := time.Now()
		uncommitted, err := r.CanonicalQuiescence.HasUncommittedCanonicalCodeScopes(ctx)
		if err != nil {
			return worker.PartitionProcessResult{}, fmt.Errorf("check canonical code quiescence: %w", err)
		}
		if r.Instruments != nil && r.Instruments.SharedProjectionLaneGateDuration != nil {
			r.Instruments.SharedProjectionLaneGateDuration.Record(ctx, time.Since(gateStart).Seconds(), metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainRepoDependency),
				telemetry.AttrReason(projection.BlockedReasonCanonicalCodeQuiescence),
			))
		}
		if uncommitted {
			r.recordRepoDependencyQuiescenceBlocked(ctx, cycleStart)
			return worker.PartitionProcessResult{BlockedReadiness: 1}, nil
		}
	}
	// The claim ignores cancellation, so do not start one during shutdown.
	if ctx.Err() != nil {
		return worker.PartitionProcessResult{}, repoDependencyShutdownError(ctx)
	}
	claimed, err := r.claimPartitionLease(ctx)
	if r.Instruments != nil {
		r.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
			attribute.String("queue", "repo_dependency"),
		))
	}
	result.LeaseClaimDurationSeconds = time.Since(claimStart).Seconds()
	if err != nil {
		// Release on every claim error, not only shutdown: a claim can
		// fail after committing, and the owner-scoped release is a no-op
		// when nothing committed (#6747, #12508). After a quarantine this
		// worker reclaims only once its TTL wait has elapsed, so releasing
		// cannot shorten quiescence.
		claimErr := fmt.Errorf("claim repo dependency lease: %w", err)
		r.releasePartitionLease(ctx, claimErr)
		if ctx.Err() != nil {
			r.warnClaimErrorAtShutdown(ctx, claimErr)
			return worker.PartitionProcessResult{}, errors.Join(repoDependencyShutdownError(ctx), claimErr)
		}
		return worker.PartitionProcessResult{}, claimErr
	}
	if !claimed {
		r.recordRepoDependencyLeaseContended(ctx)
		return worker.PartitionProcessResult{LeaseAcquired: false}, nil
	}
	r.recordRepoDependencyLeaseAcquired(ctx)
	// releaseLease stays false on a quarantined error on purpose: the
	// fail-closed pause holds the partition for the lease TTL. failCycle
	// flips it for shutdown, and releasePartitionLease runs on a context
	// that survives the cancellation.
	releaseLease := false
	defer func() {
		if releaseLease {
			r.releasePartitionLease(ctx, nil)
		}
	}()
	cycleCtx, cancelCycle := context.WithTimeout(ctx, r.Config.cycleTimeout())
	defer cancelCycle()
	workCtx, stopHeartbeat := r.startLeaseHeartbeat(cycleCtx)
	defer func() { _ = stopHeartbeat() }()

	probeCache := r.newCycleProbeCache()
	selectionStart := time.Now()
	acceptanceUnitID, selectionDrained, selectionTornIDs, err := r.selectAcceptanceUnitWorkWithCache(workCtx, now, probeCache)
	result.SelectionDurationSeconds = time.Since(selectionStart).Seconds()
	if err != nil {
		result.LeaseAcquired = true
		// A failed renewal cancels workCtx; keep its cause beside the
		// cancellation it produced.
		return result, r.failCycle(ctx, errors.Join(err, stopHeartbeat()), &releaseLease)
	}
	// The selection drain (#7853) already marked these completed and recorded
	// its metric; the counts ride the result while processAcceptanceUnit adds
	// the selected unit's own drain counts. The selection's torn ids ride
	// the exclusion so each torn row WARNs and counts once per cycle (#8509).
	result.AbsentGenerationGoneIntents = selectionDrained
	result.AbsentAcceptanceTornWrites = len(selectionTornIDs)
	reportedTorn := make(map[string]struct{}, len(selectionTornIDs))
	for _, id := range selectionTornIDs {
		reportedTorn[id] = struct{}{}
	}
	if acceptanceUnitID == "" {
		result.LeaseAcquired = true
		reopened, reopenErr := r.reopenStaleEpochWork(workCtx, now)
		if reopenErr != nil {
			return result, r.failCycle(ctx, errors.Join(reopenErr, stopHeartbeat()), &releaseLease)
		}
		result.ReopenedStaleEpochIntents = reopened
		if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
			return result, r.failCycle(ctx, heartbeatErr, &releaseLease)
		}
		releaseLease = true
		return result, nil
	}
	if r.AcceptanceUnitGate == nil {
		result.LeaseAcquired = true
		return result, r.failCycle(ctx, errors.New("repo dependency projection runner: acceptance unit gate is required"), &releaseLease)
	}

	var (
		processed     worker.PartitionProcessResult
		active        []model.Row
		writtenGroups int
	)
	ran, gateErr := r.AcceptanceUnitGate.WithAcceptanceUnit(
		workCtx,
		RepoDependencyAcceptanceUnitGateKey{
			Domain:           reducercontract.DomainRepoDependency,
			AcceptanceUnitID: acceptanceUnitID,
			PartitionID:      r.Config.partitionID(),
			PartitionCount:   r.Config.partitionCount(),
			LeaseOwner:       r.Config.leaseOwner(),
		},
		func(gateCtx context.Context, reader RepoDependencyProjectionIntentReader) error {
			var processErr error
			processed, active, writtenGroups, processErr = r.processAcceptanceUnitWithCache(
				gateCtx, now, acceptanceUnitID, reader, result, cycleStart, reportedTorn, probeCache,
			)
			return processErr
		},
	)
	// From here on the gate has opened: a cancelled graph write or an
	// ambiguous Postgres commit may still be settling, so even a shutdown
	// keeps the quarantine and its lease (evidence-5122 safety proof); the
	// prompt release above is only for the phases before this point.
	if gateErr != nil {
		return processed, r.quarantineLease(errors.Join(gateErr, stopHeartbeat()))
	}
	if heartbeatErr := stopHeartbeat(); heartbeatErr != nil {
		return processed, r.quarantineLease(heartbeatErr)
	}
	if !ran {
		result.LeaseAcquired = true
		releaseLease = true
		return result, nil
	}
	if len(active) > 0 {
		r.recordRepoDependencyCycle(ctx, acceptanceUnitID, active, processed.UpsertedRows, writtenGroups, cycleStart, processed)
	}
	releaseLease = true
	return processed, nil
}

func (r *RepoDependencyProjectionRunner) selectAcceptanceUnitWorkWithCache(
	ctx context.Context,
	now time.Time,
	probeCache *repoDependencyCycleProbeCache,
) (string, int, []string, error) {
	scanLimit := r.Config.batchLimit()
	if scanLimit > maxRepoDependencyAcceptanceScanLimit {
		scanLimit = maxRepoDependencyAcceptanceScanLimit
	}
	if probeCache == nil {
		probeCache = r.newCycleProbeCache()
	}
	skippedThisScan := make(map[string]struct{})

	// absentRows accumulates the pending rows skipped for absent acceptance
	// across widen rounds, keyed by intent id. The #7853 drain below marks
	// the generation-gone subset completed and deletes them from this map,
	// so a rescan after a cap-continue never re-marks them.
	absentRows := make(map[string]model.Row)
	absentDrained := 0
	// reportedTorn accumulates the torn-write ids already WARNed and
	// counted this selection, and tornIDs carries them to the exit paths
	// and on to the unit drain so each torn row WARNs and counts once per
	// cycle (#8509). Kept rows stay in absentRows across cap-continue
	// rescans, so without the exclusion each rescan would re-report them.
	reportedTorn := make(map[string]struct{})
	var tornIDs []string
	acceptanceTelemetry := worker.AcceptanceTelemetry{Instruments: r.Instruments, Logger: r.Logger}
	// drainAbsent marks the accumulated absent-acceptance rows whose scope
	// generation is gone (#7853). It runs at most once per exit path, so a
	// call costs one generation probe per window that reaches an exit plus
	// one per cap-continue, each making permanent progress; a call with no
	// absent rows costs no query.
	drainAbsent := func() ([]string, []string, error) {
		drained, kept, err := worker.DrainAbsentAcceptance(
			ctx, now, acceptanceTelemetry,
			"repo_dependency_projection", reducercontract.DomainRepoDependency, r.IntentReader, absentRows, reportedTorn,
		)
		if err != nil {
			return nil, nil, err
		}
		absentDrained += len(drained)
		for _, id := range kept {
			if _, ok := reportedTorn[id]; !ok {
				reportedTorn[id] = struct{}{}
				tornIDs = append(tornIDs, id)
			}
		}
		sort.Strings(tornIDs)
		return drained, tornIDs, nil
	}

	for {
		pending, err := r.IntentReader.ListPendingDomainIntents(ctx, reducercontract.DomainRepoDependency, scanLimit)
		if err != nil {
			return "", 0, nil, fmt.Errorf("list pending repo dependency intents: %w", err)
		}
		if len(pending) == 0 {
			// An empty rescan after a cap-continue drain means the drain
			// took the whole window: report what it drained. Cumulative
			// torn ids ride along so the unit drain skips them.
			return "", absentDrained, tornIDs, nil
		}

		lookup := r.AcceptedGen
		if r.AcceptedGenPrefetch != nil {
			resolvedLookup, err := r.AcceptedGenPrefetch(ctx, pending)
			if err != nil {
				return "", 0, nil, fmt.Errorf("prefetch accepted generations: %w", err)
			}
			lookup = resolvedLookup
		}

		acceptedByUnit := make(map[string]bool, len(pending))
		acceptedRowsByUnit := make(map[string][]model.Row, len(pending))
		observedAcceptanceByUnit := make(map[string]map[model.AcceptanceKey]string, len(pending))
		order := make([]string, 0, len(pending))
		for _, row := range pending {
			unitID, ok := repoDependencyAcceptanceUnitID(row)
			if !ok {
				return "", 0, nil, fmt.Errorf("pending repo dependency intent %q is missing acceptance unit", row.IntentID)
			}
			if _, seen := acceptedByUnit[unitID]; !seen {
				order = append(order, unitID)
				acceptedByUnit[unitID] = false
			}
			key, ok := row.AcceptanceKey()
			if !ok {
				return "", 0, nil, fmt.Errorf(
					"pending repo dependency intent %q is missing scope, acceptance unit, or source run",
					row.IntentID,
				)
			}
			acceptedGeneration, ok := lookup(key)
			if !ok {
				recordObservedRepoDependencyAcceptance(observedAcceptanceByUnit, unitID, key, "")
				absentRows[row.IntentID] = row
				continue
			}
			acceptedGeneration = strings.TrimSpace(acceptedGeneration)
			recordObservedRepoDependencyAcceptance(observedAcceptanceByUnit, unitID, key, acceptedGeneration)
			if strings.TrimSpace(row.GenerationID) == acceptedGeneration {
				acceptedByUnit[unitID] = true
				acceptedRowsByUnit[unitID] = append(acceptedRowsByUnit[unitID], row)
			}
		}

		deferredUnits := 0
		for _, unitID := range order {
			if !acceptedByUnit[unitID] {
				continue
			}
			if _, skipped := skippedThisScan[unitID]; skipped {
				deferredUnits++
				continue
			}
			acceptedRows := acceptedRowsByUnit[unitID]
			if r.isDeadLetterDeferred(unitID, observedAcceptanceByUnit[unitID], now) {
				deferredUnits++
				continue
			}
			deferredReq, err := r.findDeadLetteredWorkloadRequest(ctx, acceptedRows, probeCache)
			if err != nil {
				return "", 0, nil, err
			}
			if deferredReq != nil {
				r.deferDeadLetteredAcceptanceUnit(ctx, unitID, *deferredReq, now, acceptedRows)
				skippedThisScan[unitID] = struct{}{}
				deferredUnits++
				continue
			}
			// Drain the generation-gone orphans scanned on the way to
			// this unit before returning it; a drain error fails the
			// cycle rather than dropping or keeping rows.
			_, kept, err := drainAbsent()
			if err != nil {
				return "", 0, nil, err
			}
			return unitID, absentDrained, kept, nil
		}

		if len(pending) < scanLimit {
			// Drain the generation-gone orphans in this final window before
			// reporting the miss, so the next cycle scans past them.
			_, kept, err := drainAbsent()
			if err != nil {
				return "", 0, nil, err
			}
			return "", absentDrained, kept, nil
		}
		if scanLimit >= maxRepoDependencyAcceptanceScanLimit {
			// At the cap with absent rows, drain the generation-gone subset
			// and rescan instead of erroring: the drained window advancing
			// is progress, and the healthy unit past it becomes selectable.
			// Only a cap with nothing newly drainable and no dead-letter
			// deferred units still errors; the per-call (not cumulative)
			// count proves progress and keeps a torn-write backlog from
			// rescanning forever.
			newlyDrained, kept, err := drainAbsent()
			if err != nil {
				return "", 0, nil, err
			}
			if len(newlyDrained) > 0 {
				continue
			}
			if deferredUnits > 0 {
				return "", absentDrained, kept, nil
			}
			return "", 0, nil, fmt.Errorf(
				"repo dependency acceptance scan reached cap (%d) before locating accepted work",
				maxRepoDependencyAcceptanceScanLimit,
			)
		}

		nextLimit := scanLimit * 2
		if nextLimit > maxRepoDependencyAcceptanceScanLimit {
			nextLimit = maxRepoDependencyAcceptanceScanLimit
		}
		scanLimit = nextLimit
	}
}
