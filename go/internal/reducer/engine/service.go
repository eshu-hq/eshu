// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine // 632 lines: Service struct plus side-runner wiring; the #6626 value-flow lane's two leaf imports tipped it over the cap and the #8826 retry-budget field is the one exported knob the deferred status needs; #11193 added the newBoundTimer test seam and #11239 the outcomeBuffered seam, which must live on Service; #11256 added clean-shutdown guards for the claim and the Fail failure to the claim loops (the ack guard lives in service_batch.go).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/cleanup"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/phase/repair"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	advisoryrollup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/rollup"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	reducerrootcontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/reachability"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	freshnesslinks "github.com/eshu-hq/eshu/go/internal/reducer/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/cloud/origin"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/config/artifacts"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/infra"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/poison"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/producer"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retire"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/vectors"
	statussummary "github.com/eshu-hq/eshu/go/internal/reducer/status/summary"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const defaultPollInterval = time.Second

// WorkSource claims one reducer intent at a time.
// WorkSource aliases the Layer 0 reducer work source port.
type WorkSource = reducerrootcontract.WorkSource[reducercontract.Intent]

// Executor executes one claimed reducer intent.
type Executor interface {
	Execute(context.Context, reducercontract.Intent) (reducercontract.Result, error)
}

// WorkSink acknowledges or fails one claimed reducer intent.
type WorkSink interface {
	Ack(context.Context, reducercontract.Intent, reducercontract.Result) error
	Fail(context.Context, reducercontract.Intent, error) error
}

// WorkHeartbeater extends the claim on one long-running reducer intent.
type WorkHeartbeater interface {
	Heartbeat(context.Context, reducercontract.Intent) error
}

// BatchWorkSource claims up to N reducer intents in a single Postgres
// round-trip. Implementations MUST use FOR UPDATE SKIP LOCKED semantics.
// BatchWorkSource aliases the Layer 0 batch work source port.
type BatchWorkSource = reducerrootcontract.BatchWorkSource[reducercontract.Intent]

// BatchWorkSink aliases the Layer 0 batch work sink port.
type BatchWorkSink = reducerrootcontract.BatchWorkSink[reducercontract.Intent, reducercontract.Result]

// Service coordinates reducer polling and one-intent-at-a-time execution.
type Service struct {
	PollInterval      time.Duration
	WorkSource        WorkSource
	Executor          Executor
	WorkSink          WorkSink
	Heartbeater       WorkHeartbeater
	HeartbeatInterval time.Duration
	Wait              func(context.Context, time.Duration) error

	// sharedintent.EdgeWriter is the Neo4j edge writer used by the shared
	// projection worker loop (worker.ProcessPartitionOnce). Nil until Neo4j is wired.
	SharedProjectionEdgeWriter model.EdgeWriter

	// worker.Runner runs the shared projection intent processing loop
	// concurrently with the main claim/execute/ack loop. Nil disables the runner.
	SharedProjectionRunner *worker.Runner

	// supplychaincore.SupplyChainImpactWinnersMaintainer keeps the
	// supply_chain_impact_canonical_winners read model reconciled with the active
	// impact facts (#3389) via a lease-guarded periodic atomic resweep. Nil
	// disables the maintainer.
	SupplyChainImpactWinnersMaintainer *supplychaincore.SupplyChainImpactWinnersMaintainer

	// AdvisoryCatalogRollupMaintainer keeps the precomputed
	// advisory_catalog_rollup read model reconciled with active vulnerability
	// intelligence facts (#11492) via a cluster-wide partition lease, bounded
	// backfill/resweep, and incremental dirty-scope drains. Nil disables it.
	AdvisoryCatalogRollupMaintainer *advisoryrollup.Maintainer

	// CollectorEvidenceSummaryMaintainer keeps the collector_evidence_summary read
	// model reconciled with the active fact set (#3466) via a lease-guarded
	// periodic atomic resweep, so the collector-readiness API read joins a small
	// materialized table instead of scanning fact_records. Nil disables it.
	CollectorEvidenceSummaryMaintainer *evidence.Maintainer

	// CodeCallProjectionRunner runs the controlled code-call projection lane
	// concurrently with the main claim/execute/ack loop. Nil disables the lane.
	CodeCallProjectionRunner *projection.Runner

	// RepoDependencyProjectionRunner runs the source-repo-owned repo dependency
	// projection lane concurrently with the main reducer loop. Nil disables it.
	RepoDependencyProjectionRunner *dependency.RepoDependencyProjectionRunner

	// CodeReachabilityProjectionRunner maintains the materialized code
	// reachable-set read model. Nil disables it.
	CodeReachabilityProjectionRunner *reachability.CodeReachabilityProjectionRunner

	// repair.Repairer retries exact readiness publications that
	// failed after the underlying graph write already committed.
	GraphProjectionPhaseRepairer *repair.Repairer

	// GenerationRetentionRunner prunes superseded source-generation history in
	// bounded transactions. Nil disables automated cleanup.
	GenerationRetentionRunner *retention.Runner

	// ChangedSinceLinkRunner is the changed_since_link domain (#7127): it
	// journals generation activations and links each one into the
	// changed-since ledger. Nil (ESHU_CHANGED_SINCE_LINK_ENABLED unset or
	// false, the default) disables it and it issues no SQL.
	ChangedSinceLinkRunner *freshnesslinks.Runner

	// InfraInventoryReconcileRunner re-derives infra read model repositories
	// whose rows drifted from content_entities (#6793). Nil disables it.
	InfraInventoryReconcileRunner *infra.Runner

	// CloudResourceOriginBackfillRunner records the #12444 origin-inputs
	// materializer marker (and runs the #12976 allowlisted-attributes
	// backfill alongside it) so count/list origin reads can leave the legacy
	// fact path, then keeps repairing on its interval. Nil disables it
	// (origin reads stay on the legacy fact-backed path).
	CloudResourceOriginBackfillRunner *origin.OriginBackfillRunner

	// ConfigArtifactWalkerRunner repairs and backfills the stored
	// config-artifact rows (#8155). Nil (ESHU_CONFIG_ARTIFACT_WALKER_ENABLED
	// false; the default is true) disables it and it issues no SQL.
	ConfigArtifactWalkerRunner *artifacts.Runner

	// StatusSummaryWriter keeps the status_summary_snapshots read model of the
	// active-work summary current (#7009). Nil (ESHU_STATUS_SUMMARY_WRITER_ENABLED
	// unset or false, the default) disables it and it issues no SQL.
	StatusSummaryWriter *statussummary.Runner

	// GenerationLivenessRunner re-drives active generations that wedge past the
	// activation deadline and supersedes orphaned older actives. Nil disables
	// generation lifecycle self-healing.
	GenerationLivenessRunner *liveness.Runner

	// PoisonLivenessRunner bounds-recovers the dead-letter/poison class (#4740):
	// fact_work_items rows that are terminally 'dead_letter' with no newer
	// scope generation, a class liveness.Runner does not reach. Nil
	// when bounded auto-retry is disabled (the default, surface-only posture);
	// the stuck-gauge remains active independently of this field.
	PoisonLivenessRunner *poison.Runner

	// ProducerActivationRunner replays the correlation consumers that wait on
	// each producer activation (#7635). Nil disables the consumer.
	ProducerActivationRunner *producer.Runner
	// ActivationObligationRunner settles the exact-generation activation
	// obligations ProjectorQueue.Ack writes (#7584): it runs the activation
	// maintenance port when the generation's backward-evidence phase is
	// missing and wakes the deployment_mapping rows waiting on it. Nil
	// disables the consumer.
	ActivationObligationRunner *obligation.Runner

	// GraphOrphanSweepRunner marks and deletes aged zero-relationship graph
	// nodes in bounded batches. Nil disables automated cleanup.
	GraphOrphanSweepRunner *orphan.Runner

	// ScopeRetirementRunner claims pending standalone non-repository collector
	// scope_retirements tombstones, retracts Neo4j graph state, and runs the
	// census-derived Postgres purge (#12770). Nil disables the loop.
	ScopeRetirementRunner *retire.Runner

	// RepositoryRetirementRunner lease-claims due fenced
	// repository_retirements tombstones for the staged retirement pipeline
	// (#10822). Nil only when ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED is
	// explicitly false (default true after S5); disabled it issues no SQL.
	RepositoryRetirementRunner *retirementrunner.Runner

	// CodeValueFlowStaleCleanupRunner removes reducer-owned value-flow evidence
	// from older source generations in bounded batches. Nil disables cleanup.
	CodeValueFlowStaleCleanupRunner *cleanup.Runner

	// SearchVectorBuildRunner builds derived search-vector rows for active
	// curated search documents. Nil disables vector build work.
	SearchVectorBuildRunner *vectors.SearchVectorBuildRunner

	// CrossScopeCompletionRunner converges producer completion by scheduling
	// current-generation canonical consumer rows. Nil disables completion fanout.
	CrossScopeCompletionRunner *CrossScopeCompletionRunner

	// QuarantineWriter persists durable per-fact input_invalid quarantine rows
	// (issue #4630) to the reducer_input_invalid_facts read surface.
	// executeWithTelemetry stashes it on the execution context via
	// factdecode.WithQuarantineWriter once per claimed intent so every domain handler's
	// factdecode.RecordQuarantinedFacts call (the quarantine stanza of compat_decode.go, factdecode/quarantine_record.go)
	// can reach it without a per-handler field. Nil disables durable
	// persistence; the existing eshu_dp_reducer_input_invalid_facts_total
	// counter and structured error log are unaffected.
	QuarantineWriter decode.QuarantinedFactWriter

	// IsDeferredFailureClass reports whether a failure class is one the queue
	// exempts from the retry budget (a readiness wait). Such a failure records
	// status "deferred" and logs WARN "reducer execution deferred" instead of
	// "failed"/ERROR. cmd/reducer wires
	// reducerqueue.IsNonCountingReducerRetryFailureClass; nil keeps every failure
	// "failed". Injected so this package never restates the class list.
	IsDeferredFailureClass func(failureClass string) bool

	// RetryMaxAttempts is the queue's attempt budget (ESHU_REDUCER_MAX_ATTEMPTS).
	// An expected-wait error (reducercontract.IsExpectedWait) records "deferred"
	// only while intent.AttemptCount is below it; an attempt at the budget
	// dead-letters and stays "failed"/ERROR (#8826). Zero mirrors the queue
	// default of 3. security_alert_reconciliation's handler stops waiting at
	// attempt 3 on its own (pendingImpactSecurityAlertReconciliationMaxAttempts)
	// and writes, so that attempt succeeds: a larger queue budget does not
	// lengthen the wait, and the wait only fails when this budget is below 3.
	// That cap applies only to the counting wait. While the same scope
	// generation's supply_chain_impact work is in flight the handler defers with
	// the non-counting securityalert.ImpactNotReadyFailureClass instead, which
	// the queue exempts from this budget (#8827), so this budget never bounds
	// that wait; elapsed time does.
	RetryMaxAttempts int

	// WorkWake optionally delivers PostgreSQL LISTEN/NOTIFY push-wakes so idle
	// claim loops wake on commit instead of polling every second (#11941). Nil
	// preserves legacy PollInterval polling.
	WorkWake WorkWakeSource
	// FallbackPollInterval bounds idle liveness polling when WorkWake is wired
	// (2s–5s, default 3s). Ignored when WorkWake is nil.
	FallbackPollInterval time.Duration

	// Telemetry fields (optional)
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
	Workers     int // concurrent worker count; 0 or 1 means sequential unless MaintenanceOnly is true
	// MaintenanceOnly skips the main queue claim/execute/ack loop and runs only
	// configured side runners until ctx is canceled (#11939). Set explicitly by
	// cmd/reducer when ESHU_REDUCER_WORKERS=0 so zero-value Service{Workers: 0}
	// literals preserve sequential single-worker behavior.
	MaintenanceOnly bool
	BatchClaimSize  int // items per ClaimBatch call; 0 uses default (Workers * 4, max 64)

	// BatchPrefetchDepth bounds the lookahead buffer between the single
	// claimer and the batch workers (#10867). A positive depth lets the
	// claimer hold up to free-buffer-slots items with a lease
	// heartbeat each until a worker pops it; 0 (the zero value) keeps
	// today's idle-only claiming with no buffer. The effective depth never
	// exceeds the claim size; see batchPrefetchDepth.
	BatchPrefetchDepth int

	// HandlerTimeout is the operator-configured default bound on one handler
	// execution, and HandlerTimeoutOverrides replaces it per domain. Zero
	// (the default) means no bound is configured. A positive bound is
	// enforced by executeHandler (#10866): the execution context derives
	// from the bound and a deadline branch frees the worker for handlers
	// that ignore cancellation, failing the intent with the counting
	// reducer_handler_timeout class. Until a bound is configured, the only
	// release for a stuck handler is abandonment at shutdown.
	// HandlerTimeoutFor resolves the effective bound; an explicit override
	// of 0 exempts that domain from the default.
	HandlerTimeout          time.Duration
	HandlerTimeoutOverrides map[reducercontract.Domain]time.Duration

	// newBoundTimer arms the executeHandler deadline-branch timer; nil uses
	// time.NewTimer. Tests inject a timer that never fires to force the
	// handler's own return ahead of the timer (#11193).
	newBoundTimer func(time.Duration) *time.Timer

	// outcomeBuffered runs on the handler goroutine right after its outcome
	// is buffered on the executeHandler done channel; nil does nothing. The
	// fired-timer proof waits on it so both select arms are ready by
	// construction, not by a settle sleep (#11239).
	outcomeBuffered func()

	// ackRetryBase is the first backoff between transient ack retries, batch or
	// single-item; zero uses defaultAckRetryBase. Tests shrink it.
	ackRetryBase time.Duration

	// batchWorkerTestHooks are the ordering points batch-cancel proofs use
	// to place shutdown inside one worker handoff. Only same-package tests
	// set them; production wiring never does (#8636).
	batchWorkerTestHooks

	// batchOccupancy tracks each batch-claim worker's current intent and
	// execution start for the #10480 occupancy gauge, start log, and span
	// attributes. Nil until InitBatchWorkerOccupancy or runBatchConcurrent
	// sizes it; every method on a nil tracker is a no-op, so lanes that
	// never run the batch pool observe nothing and change nothing.
	batchOccupancy *batchWorkerOccupancy
}

// Run polls for reducer work until the context is canceled. If a
// worker.Runner is configured, it runs concurrently as a goroutine.
func (s Service) Run(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}

	if s.Logger != nil {
		s.Logger.Info("starting reducer",
			slog.Int("workers", s.Workers),
			slog.Bool("maintenance_only", s.MaintenanceOnly),
		)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg        sync.WaitGroup
		errMu     sync.Mutex
		firstErr  error
		recordErr = func(err error) {
			if err == nil {
				return
			}
			errMu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			errMu.Unlock()
			cancel()
		}
	)

	s.startSideRunners(ctx, &wg, recordErr)
	s.startWorkWake(ctx, &wg)

	err := s.runMainLoop(ctx)
	if err != nil {
		recordErr(err)
	}

	cancel()
	wg.Wait()

	errMu.Lock()
	defer errMu.Unlock()
	return firstErr
}

// runMainLoop is the main claim/execute/ack loop extracted for concurrent use.
func (s Service) runMainLoop(ctx context.Context) error {
	if s.MaintenanceOnly {
		<-ctx.Done()
		return nil
	}
	if s.Workers <= 1 {
		return s.runSequential(ctx)
	}
	return s.runConcurrent(ctx)
}

// runSequential processes intents one at a time.
func (s Service) runSequential(ctx context.Context) error {
	for {
		claimStart := time.Now()
		intent, ok, err := s.WorkSource.Claim(ctx)
		if s.Instruments != nil {
			s.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
				attribute.String("queue", "reducer"),
			))
		}
		if err != nil {
			// A shutdown that lands while the claim query is in flight is the
			// operator's stop, not a claim failure: end the run cleanly, as
			// the idle wait and the batch loop do.
			if ctx.Err() != nil {
				return nil
			}
			if s.recoverClaimConflict(ctx, err, 0, "single") {
				if ctx.Err() != nil {
					return nil
				}
				continue
			}
			return fmt.Errorf("claim reducer work: %w", err)
		}
		if !ok {
			if err := s.waitForWork(ctx); err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("wait for reducer work: %w", err)
			}
			continue
		}

		if err := s.executeWithTelemetry(ctx, intent, 0); err != nil {
			return err
		}
		// Shutdown that arrived while this intent was being handled (for
		// example during an ack retry backoff) ends the run here. Looping back
		// into Claim would hand the cancelled context to the database and end
		// the run with a claim error instead.
		if ctx.Err() != nil {
			return nil
		}
	}
}

// runConcurrent spawns N worker goroutines that compete for reducer intents.
// If the WorkSource implements BatchWorkSource (and WorkSink implements
// BatchWorkSink), it uses batch claiming to reduce Postgres round-trips.
// Otherwise each worker independently claims, executes, and acknowledges work.
func (s Service) runConcurrent(ctx context.Context) error {
	batchSource, canBatch := s.WorkSource.(BatchWorkSource)
	batchSink, canBatchAck := s.WorkSink.(BatchWorkSink)
	if canBatch && canBatchAck {
		return s.runBatchConcurrent(ctx, batchSource, batchSink)
	}
	return s.runPerItemConcurrent(ctx)
}

func (s Service) runPerItemConcurrent(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)

	for i := 0; i < s.Workers; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}

				claimStart := time.Now()
				intent, ok, err := s.WorkSource.Claim(ctx)
				if s.Instruments != nil {
					s.Instruments.QueueClaimDuration.Record(ctx, time.Since(claimStart).Seconds(), metric.WithAttributes(
						attribute.String("queue", "reducer"),
					))
				}
				if err != nil {
					if ctx.Err() != nil {
						return // shutdown during the claim: a clean stop, not a failure
					}
					if s.recoverClaimConflict(ctx, err, workerID, "single") {
						continue
					}
					mu.Lock()
					errs = append(errs, fmt.Errorf("claim reducer work (worker %d): %w", workerID, err))
					mu.Unlock()
					cancel()
					return
				}
				if !ok {
					if err := s.waitForWork(ctx); err != nil {
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
							return
						}
						mu.Lock()
						errs = append(errs, fmt.Errorf("wait for reducer work (worker %d): %w", workerID, err))
						mu.Unlock()
						cancel()
						return
					}
					continue
				}

				if err := s.executeWithTelemetry(ctx, intent, workerID); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					cancel()
					return
				}
			}
		}()
	}

	wg.Wait()
	return errors.Join(errs...)
}

func (s Service) validate() error {
	if s.MaintenanceOnly {
		if s.Workers > 0 {
			return errors.New("maintenance-only mode requires workers == 0")
		}
		return nil
	}
	if s.WorkSource == nil {
		return errors.New("work source is required")
	}
	if s.Executor == nil {
		return errors.New("executor is required")
	}
	if s.WorkSink == nil {
		return errors.New("work sink is required")
	}

	return nil
}

func (s Service) executeWithTelemetry(ctx context.Context, intent reducercontract.Intent, workerID int) error {
	start := time.Now()
	queueWait := reducerQueueWaitSeconds(start, intent.AvailableAt)

	if s.Tracer != nil {
		var span trace.Span
		ctx, span = s.Tracer.Start(ctx, telemetry.SpanReducerRun)
		defer span.End()
	}

	execCtx, stopHeartbeat := s.startHeartbeat(ctx, intent, workerID)
	var stopOnce sync.Once
	var stopHeartbeatErr error
	stopHeartbeatOnce := func() error {
		stopOnce.Do(func() { stopHeartbeatErr = stopHeartbeat() })
		return stopHeartbeatErr
	}
	defer func() {
		_ = stopHeartbeatOnce()
	}()

	// If the immediate pre-heartbeat already failed, startHeartbeat cancelled
	// execCtx before returning it, and no handler work has run yet. Detect
	// that via execCtx.Err() rather than calling stopHeartbeat() here: the
	// stop function is a single-shot close over the heartbeat goroutine, and
	// calling it before Executor.Execute would tear down a healthy periodic
	// heartbeat loop before the handler ever starts. stopHeartbeatOnce above
	// caches the first call's result so every call site below -- this one
	// included -- observes the same error instead of losing it to a second,
	// no-op call. Do not call Executor.Execute (it would only observe the
	// cancellation and return context.Canceled) and do not route through
	// WorkSink.Fail: neither IsRetryable nor the dead-letter triage path
	// knows this claim never started real work, so Fail here can wrongly
	// dead-letter an intent that simply lost its lease before starting.
	// Leaving the lease unrenewed lets the expired-lease reclaim path
	// (#4464) pick it back up (#4447 follow-up).
	if execCtx.Err() != nil {
		var preFailure *reducerPreHeartbeatFailure
		err := stopHeartbeatOnce()
		if errors.As(err, &preFailure) {
			duration := time.Since(start).Seconds()
			s.recordReducerResult(ctx, intent, reducercontract.Result{}, duration, queueWait, "lease_lost_before_start", workerID, err)
			return nil
		}
	}

	execCtx = decode.WithQuarantineWriter(execCtx, s.QuarantineWriter)
	execStart := time.Now()
	result, err, abandoned := s.executeHandler(execCtx, ctx, intent)
	if abandoned {
		// A shutdown release keeps the abandonment class; an expired bound
		// keeps the counting timeout class. The tails share the
		// stop-heartbeat-before-Fail ordering and Fail triage; only the
		// operator counter differs.
		var timeoutErr *handlerTimeoutError
		if errors.As(err, &timeoutErr) {
			return s.failTimedOutHandler(ctx, intent, timeoutErr, start, execStart, queueWait, workerID, stopHeartbeatOnce)
		}
		return s.failAbandonedHandler(ctx, intent, err, start, execStart, queueWait, workerID, stopHeartbeatOnce)
	}
	s.recordReducerHandlerDuration(ctx, intent, time.Since(execStart).Seconds())
	duration := time.Since(start).Seconds()
	status := "succeeded"

	if err != nil {
		// A cooperative timeout returned from the handler (the bound fired
		// as the outcome arrived): its duration is recorded above like any
		// returned execution, and the timeout counter fires here so the
		// operator sees the bound pressure alongside the retry.
		s.recordReducerFailureSignals(ctx, intent, err)
		if heartbeatErr := stopHeartbeatOnce(); heartbeatErr != nil {
			err = errors.Join(err, heartbeatErr)
		}
		if errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
			s.recordReducerResult(ctx, intent, reducercontract.Result{}, duration, queueWait, "lease_lost_during_execution", workerID, err)
			return nil
		}
		status = "failed"
		failErr := s.WorkSink.Fail(ctx, intent, err)
		if failErr != nil && errors.Is(failErr, reducercontract.ErrExecutionClaimRejected) {
			// The lease fence rejects Fail for a claim another worker already
			// reclaimed. That is a lost claim, the same outcome as a lost
			// heartbeat: record it once, drop the item and keep draining
			// instead of stopping the run on an ordinary lease race (#7142).
			s.recordReducerResult(ctx, intent, reducercontract.Result{}, duration, queueWait, "lease_lost_during_execution", workerID, failErr)
			return nil
		}
		if stoppedByShutdown(ctx, failErr) {
			return s.recordShutdownInterrupt(ctx, intent, duration, queueWait, failStatusInterruptedByShutdown, workerID, errors.Join(err, failErr))
		}
		s.recordReducerResult(ctx, intent, reducercontract.Result{}, duration, queueWait, status, workerID, err)
		if failErr != nil {
			return errors.Join(err, fmt.Errorf("fail reducer work: %w", failErr))
		}
		return nil
	}

	if result.Status == reducercontract.ResultStatusSuperseded {
		status = "superseded"
	}

	if heartbeatErr := stopHeartbeatOnce(); heartbeatErr != nil {
		s.recordReducerResult(ctx, intent, reducercontract.Result{}, duration, queueWait, "ack_failed", workerID, heartbeatErr)
		return fmt.Errorf("heartbeat reducer work: %w", heartbeatErr)
	}

	return s.ackReducerWork(ctx, intent, result, duration, queueWait, status, workerID)
}
