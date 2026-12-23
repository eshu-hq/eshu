// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/clock"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	defaultPollInterval       = 15 * time.Second
	defaultLeaseTTL           = 5 * time.Minute
	defaultEmptyStagesBackoff = 30 * time.Second
	terminalWriteBound        = 10 * time.Second

	// LoopRepositoryRetirement is the maintenance-gate loop label.
	LoopRepositoryRetirement = "repository_retirement"

	// FailureClassPlanHashMismatch fails a tombstone whose stored plan
	// hash differs from the runner's plan: resuming under a different plan
	// shape would corrupt the staged retraction, so the row stops closed.
	FailureClassPlanHashMismatch = "plan_hash_mismatch"
)

// ErrStoreRequired reports missing claim-store wiring.
var ErrStoreRequired = errors.New("repository retirement claim store is required")

// Store is the narrow claim-store seam the runner needs. The Postgres
// claim store (storage/postgres/retirement) satisfies it directly.
type Store interface {
	ClaimNext(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*pgretirement.ClaimedRetirement, error)
	Heartbeat(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, leaseTTL time.Duration) (time.Time, error)
	CompareAndSetPlanHash(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPlanHash, newPlanHash string) error
	Park(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, blockedReason string, nextAttemptAt time.Time) error
	Fail(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, failureClass string, failureDetails []byte) error
}

// Stage is one sequential unit of retirement work for a claimed tombstone.
// Stages own their durable progress (phase and cursor writes); RunOnce
// parks the row back to pending after the stage list so the next attempt
// resumes from that progress, unless a stage finalized the row
// complete/done (the purge stage), which RunOnce reports completed.
type Stage interface {
	Run(ctx context.Context, rec *pgretirement.ClaimedRetirement) error
}

// heartbeatStoppingStage is implemented by a terminal stage (PurgeStage
// at phase purge) that locks the tombstone row FOR UPDATE and commits
// state='complete'. Stopping the background heartbeat goroutine and
// performing one synchronous renewal right before the stage runs gives
// the transaction a fresh full lease while guaranteeing no background
// heartbeat can contend on FOR UPDATE or emit a spurious lease_lost
// after completion.
type heartbeatStoppingStage interface {
	stopsHeartbeatBeforeRun(phase string) bool
}

// MaintenanceGate is the optional shared reducer maintenance admission gate.
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// Config configures the runner loop. Zero durations take the defaults.
type Config struct {
	PollInterval       time.Duration
	LeaseOwner         string
	LeaseTTL           time.Duration
	HeartbeatInterval  time.Duration
	EmptyStagesBackoff time.Duration
}

func (c Config) pollInterval() time.Duration {
	if c.PollInterval <= 0 {
		return defaultPollInterval
	}
	return c.PollInterval
}

func (c Config) leaseTTL() time.Duration {
	if c.LeaseTTL <= 0 {
		return defaultLeaseTTL
	}
	return c.LeaseTTL
}

// heartbeatInterval renews at least three times per lease: an explicit
// interval at or past the TTL would let the lease lapse between renewals,
// so it clamps to a third of the TTL.
func (c Config) heartbeatInterval() time.Duration {
	third := c.leaseTTL() / 3
	if c.HeartbeatInterval <= 0 || c.HeartbeatInterval >= c.leaseTTL() {
		return third
	}
	return c.HeartbeatInterval
}

func (c Config) emptyStagesBackoff() time.Duration {
	if c.EmptyStagesBackoff <= 0 {
		return defaultEmptyStagesBackoff
	}
	return c.EmptyStagesBackoff
}

// CycleResult summarizes one RunOnce execution.
type CycleResult struct {
	Claimed      bool
	RetirementID string
	LeaseEpoch   int64
	TookOver     bool
	StagesRun    int
	Parked       bool
	Failed       bool
	// Completed: the final stage finalized the tombstone complete/done.
	Completed bool
	Duration  time.Duration
}

// Runner claims due fenced repository_retirements tombstones and drives
// them through its stage list under a fenced lease. Production wiring
// passes the quiesce, barrier, graph-retract, census, and purge stages under
// GraphPlanHash; with no stages wired it parks each claim back to
// pending after the plan check.
type Runner struct {
	Store       Store
	Stages      []Stage
	PlanHash    string
	Config      Config
	Gate        MaintenanceGate
	Instruments *telemetry.Instruments
	Clock       clock.Clock
	Wait        func(context.Context, time.Duration) error
	Logger      *slog.Logger
}

// Run drains due retirements until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}
	if len(r.Stages) == 0 && r.Logger != nil {
		r.Logger.WarnContext(ctx, "repository retirement runner enabled with an empty stage list; "+
			"claimed rows park back to pending (S1 scaffold, no graph or purge work runs)",
			slog.String("lease_owner", strings.TrimSpace(r.Config.LeaseOwner)),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		res, err := r.runGatedOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if r.Logger != nil {
				r.Logger.WarnContext(ctx, "repository retirement runner cycle failed",
					log.Err(err), telemetry.PhaseAttr(telemetry.PhaseReduction))
			}
			if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
				if isContextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for repository retirement retry: %w", waitErr)
			}
			continue
		}
		if res.Claimed {
			continue
		}
		if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
			if isContextDone(ctx, waitErr) {
				return nil
			}
			return fmt.Errorf("wait for repository retirement poll: %w", waitErr)
		}
	}
}

func (r *Runner) runGatedOnce(ctx context.Context) (CycleResult, error) {
	if r.Gate == nil {
		return r.RunOnce(ctx)
	}
	release, pausedReason, err := r.Gate.Acquire(ctx, LoopRepositoryRetirement)
	if err != nil {
		if ctx.Err() != nil {
			return CycleResult{}, ctx.Err()
		}
		return CycleResult{}, nil
	}
	if pausedReason != "" {
		return CycleResult{}, nil
	}
	defer release()
	return r.RunOnce(ctx)
}

// RunOnce claims and drives at most one due fenced tombstone.
func (r *Runner) RunOnce(ctx context.Context) (out CycleResult, err error) {
	if err := r.validate(); err != nil {
		return CycleResult{}, err
	}
	started := r.now()
	defer func() { out.Duration = r.now().Sub(started) }()
	leaseOwner := strings.TrimSpace(r.Config.LeaseOwner)
	rec, err := r.Store.ClaimNext(ctx, leaseOwner, r.Config.leaseTTL())
	if err != nil {
		r.recordClaim(ctx, "error")
		return CycleResult{}, fmt.Errorf("claim repository retirement: %w", err)
	}
	if rec == nil {
		r.recordClaim(ctx, "empty")
		return CycleResult{}, nil
	}
	r.recordClaim(ctx, "claimed")
	out = CycleResult{
		Claimed:      true,
		RetirementID: rec.RetirementID,
		LeaseEpoch:   rec.LeaseEpoch,
		TookOver:     rec.TookOver,
	}

	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	defer cancelAttempt()
	// Stage statements run under a deadline no later than the live lease:
	// Heartbeat renewals advance stageCtx's deadline and timer, while a
	// lapsed lease cancels stageCtx with context.DeadlineExceeded so no
	// statement can outlive claim_until into a takeover.
	stageCtx, cancelStage := newLeaseDeadlineContext(attemptCtx, rec.ClaimUntil)
	defer cancelStage()
	stopHeartbeat := r.startHeartbeat(ctx, rec, leaseOwner, cancelAttempt, stageCtx.Extend)
	defer stopHeartbeat()

	if r.PlanHash != "" {
		failed, err := r.checkPlanHash(ctx, rec, leaseOwner, stopHeartbeat)
		out.Failed = failed
		if err != nil {
			return out, err
		}
		if failed {
			return out, nil
		}
	}

	if len(r.Stages) == 0 {
		stopHeartbeat()
		if err := r.park(ctx, rec, leaseOwner); err != nil {
			return out, err
		}
		out.Parked = true
		return out, nil
	}

	for _, stage := range r.Stages {
		if stopper, ok := stage.(heartbeatStoppingStage); ok && stopper.stopsHeartbeatBeforeRun(rec.Phase) {
			stopHeartbeat()
			renewedUntil, renewErr := r.Store.Heartbeat(attemptCtx, rec.RetirementID, leaseOwner, rec.LeaseEpoch, r.Config.leaseTTL())
			if renewErr != nil {
				if errors.Is(renewErr, pgretirement.ErrLeaseLost) {
					r.recordHeartbeat(attemptCtx, "lease_lost")
					cancelAttempt()
				} else if attemptCtx.Err() == nil {
					r.recordHeartbeat(attemptCtx, "error")
					if parkWriteErr := r.park(ctx, rec, leaseOwner); parkWriteErr == nil {
						out.Parked = true
					}
				}
				return out, fmt.Errorf("renew repository retirement lease for %s: %w", rec.RetirementID, renewErr)
			}
			r.recordHeartbeat(attemptCtx, "renewed")
			rec.ClaimUntil = renewedUntil
			stageCtx.Extend(renewedUntil)
		}
		if err := stage.Run(stageCtx, rec); err != nil {
			// Designed stage outcomes stop the heartbeat before their
			// terminal write, so the release never races a renewal.
			var parkErr *ParkError
			var failErr *FailError
			switch {
			case errors.As(err, &parkErr):
				stopHeartbeat()
				parked, parkWriteErr := r.parkWithReason(ctx, rec, leaseOwner, parkErr.Reason, parkErr.NextAttemptAt)
				out.Parked = parked
				if parkWriteErr != nil {
					return out, parkWriteErr
				}
				return out, nil
			case errors.As(err, &failErr):
				stopHeartbeat()
				out.Failed = r.failClosed(ctx, rec, leaseOwner, failErr.FailureClass, failErr.Details)
				return out, nil
			}
			stopHeartbeat()
			if parkWriteErr := r.park(ctx, rec, leaseOwner); parkWriteErr != nil {
				if !errors.Is(parkWriteErr, pgretirement.ErrLeaseLost) {
					return out, fmt.Errorf("repository retirement stage for %s: %w (park after stage failure: %v)",
						rec.RetirementID, err, parkWriteErr)
				}
			} else {
				out.Parked = true
			}
			return out, fmt.Errorf("repository retirement stage for %s: %w", rec.RetirementID, err)
		}
		out.StagesRun++
	}
	stopHeartbeat()
	if rec.State == "complete" && rec.Phase == "done" {
		// A finalized row is terminal: parking it would resurrect it.
		out.Completed = true
		return out, nil
	}
	if err := r.park(ctx, rec, leaseOwner); err != nil {
		return out, err
	}
	out.Parked = true
	return out, nil
}

// checkPlanHash stamps the runner plan on an unstamped row, skips the write
// when the stored hash already matches, and fails the row closed on a drifted
// stored hash. It reports whether it failed the row.
func (r *Runner) checkPlanHash(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner string, stopHeartbeat func()) (bool, error) {
	if rec.PlanHash == r.PlanHash {
		return false, nil
	}
	if rec.PlanHash != "" {
		stopHeartbeat()
		return r.failPlanMismatch(ctx, rec, leaseOwner), nil
	}
	err := r.Store.CompareAndSetPlanHash(ctx, rec.RetirementID, leaseOwner, rec.LeaseEpoch, rec.PlanHash, r.PlanHash)
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, pgretirement.ErrPlanHashMismatch):
		stopHeartbeat()
		return r.failPlanMismatch(ctx, rec, leaseOwner), nil
	default:
		return false, fmt.Errorf("stamp plan hash for %s: %w", rec.RetirementID, err)
	}
}

// failPlanMismatch moves the row to failed under the lease it still holds.
func (r *Runner) failPlanMismatch(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner string) bool {
	details, _ := json.Marshal(map[string]string{
		"stored_plan_hash": rec.PlanHash,
		"runner_plan_hash": r.PlanHash,
	})
	return r.failClosed(ctx, rec, leaseOwner, FailureClassPlanHashMismatch, details)
}

// failClosed moves the row to failed under the lease it still holds and
// reports whether the write landed. A lease already lost leaves the row
// to its new owner and reports not failed: the takeover, not this
// runner, owns what happens next. The caller stops the heartbeat first.
func (r *Runner) failClosed(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner, failureClass string, details []byte) bool {
	failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalWriteBound)
	defer cancel()
	err := r.Store.Fail(failCtx, rec.RetirementID, leaseOwner, rec.LeaseEpoch, failureClass, details)
	if err != nil {
		if r.Logger != nil {
			r.Logger.WarnContext(failCtx, "repository retirement could not fail the row closed",
				slog.String("retirement_id", rec.RetirementID),
				telemetry.FailureClassAttr(failureClass),
				log.Err(err), telemetry.PhaseAttr(telemetry.PhaseReduction))
		}
		return false
	}
	if r.Logger != nil {
		r.Logger.WarnContext(failCtx, "repository retirement failed closed",
			slog.String("retirement_id", rec.RetirementID),
			telemetry.FailureClassAttr(failureClass),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return true
}

// park releases the lease back to pending at the empty-stage backoff. It
// runs detached from attempt cancellation under a bound, so a heartbeat
// lease-loss during stages cannot strand the release.
func (r *Runner) park(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner string) error {
	return r.writePark(ctx, rec, leaseOwner, "", r.now().Add(r.Config.emptyStagesBackoff()))
}

// parkWithReason releases the lease into the blocked state a stage asked
// for. A lease already lost reports (false, nil): the takeover owns the
// row, and the designed wait is not a runner error. The caller stops the
// heartbeat first.
func (r *Runner) parkWithReason(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner, reason string, nextAttemptAt time.Time) (bool, error) {
	if err := r.writePark(ctx, rec, leaseOwner, reason, nextAttemptAt); err != nil {
		if errors.Is(err, pgretirement.ErrLeaseLost) {
			return false, nil
		}
		return false, err
	}
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "repository retirement parked blocked by a stage",
			slog.String("retirement_id", rec.RetirementID), slog.String("repo_id", rec.RepoID),
			slog.String("blocked_reason", reason), slog.Time("next_attempt_at", nextAttemptAt),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return true, nil
}

func (r *Runner) writePark(ctx context.Context, rec *pgretirement.ClaimedRetirement, leaseOwner, reason string, nextAttemptAt time.Time) error {
	parkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), terminalWriteBound)
	defer cancel()
	if err := r.Store.Park(parkCtx, rec.RetirementID, leaseOwner, rec.LeaseEpoch, reason, nextAttemptAt); err != nil {
		return fmt.Errorf("park repository retirement %s: %w", rec.RetirementID, err)
	}
	return nil
}

// startHeartbeat renews the lease on a ticker until the returned stop
// function runs. Successful renewals invoke onRenew with the new
// claim_until; a lost lease records lease_lost and cancels the attempt
// context; the goroutine then exits on its own. Stop always joins it.
func (r *Runner) startHeartbeat(
	ctx context.Context,
	rec *pgretirement.ClaimedRetirement,
	leaseOwner string,
	cancelAttempt context.CancelFunc,
	onRenew func(time.Time),
) func() {
	hbCtx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(r.Config.heartbeatInterval())
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
			}
			renewedUntil, err := r.Store.Heartbeat(hbCtx, rec.RetirementID, leaseOwner, rec.LeaseEpoch, r.Config.leaseTTL())
			switch {
			case err == nil:
				r.recordHeartbeat(hbCtx, "renewed")
				if onRenew != nil {
					onRenew(renewedUntil)
				}
			case errors.Is(err, pgretirement.ErrLeaseLost):
				r.recordHeartbeat(hbCtx, "lease_lost")
				cancelAttempt()
				return
			case hbCtx.Err() != nil:
				return
			default:
				r.recordHeartbeat(hbCtx, "error")
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			stop()
			wg.Wait()
		})
	}
}

func (r *Runner) recordClaim(ctx context.Context, outcome string) {
	if r.Instruments != nil && r.Instruments.RepositoryRetirementRunnerClaims != nil {
		r.Instruments.RepositoryRetirementRunnerClaims.Add(ctx, 1,
			metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func (r *Runner) recordHeartbeat(ctx context.Context, outcome string) {
	if r.Instruments != nil && r.Instruments.RepositoryRetirementRunnerHeartbeats != nil {
		r.Instruments.RepositoryRetirementRunnerHeartbeats.Add(ctx, 1,
			metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func (r *Runner) validate() error {
	if r.Store == nil {
		return ErrStoreRequired
	}
	if strings.TrimSpace(r.Config.LeaseOwner) == "" {
		return fmt.Errorf("repository retirement lease owner is required")
	}
	return nil
}

func (r *Runner) wait(ctx context.Context, d time.Duration) error {
	if r.Wait != nil {
		return r.Wait(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *Runner) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return clock.System().Now()
}

func isContextDone(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		ctx.Err() != nil
}
