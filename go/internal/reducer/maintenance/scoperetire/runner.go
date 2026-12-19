// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scoperetire

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	defaultPollInterval = 15 * time.Second
	defaultLeaseTTL     = 5 * time.Minute
	defaultRetryBackoff = 30 * time.Second
	defaultBatchSize    = 500
	retryScheduleBound  = 10 * time.Second

	// LoopScopeRetirement is the maintenance-gate loop label.
	LoopScopeRetirement = "scope_retirement"
)

// ErrStoreRequired reports missing Postgres scope retirement store wiring.
var ErrStoreRequired = errors.New("scope retirement store is required")

// ErrGraphRetractorRequired reports missing Neo4j scope retractor wiring.
// Runner never falls through to Postgres purge without a GraphRetractor.
var ErrGraphRetractorRequired = errors.New("scope retirement graph retractor is required")

// ErrLiveWorkAdmitted reports that new live work or a pending/active generation
// was admitted between fencing and Postgres purge; Runner retries cleanly.
var ErrLiveWorkAdmitted = errors.New("scope retirement live work admitted after fence")

// PendingRetirement carries the narrow tombstone fields needed by Runner.
type PendingRetirement struct {
	RetirementID  string
	ScopeID       string
	ScopeIDHash   string
	CollectorKind string
	AttemptCount  int
}

// PurgeResult carries the deleted-row ledger returned after Postgres purge.
type PurgeResult struct {
	RowsDeleted map[string]int64
}

// Store is the narrow Postgres persistence seam required by Runner.
type Store interface {
	ClaimNextPending(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*PendingRetirement, error)
	RecordGraphRetracted(ctx context.Context, retirementID, leaseOwner string, nodesDeleted, relsDeleted int64, cursor string) error
	PurgeStandaloneScope(ctx context.Context, retirementID, leaseOwner string) (PurgeResult, error)
	ScheduleRetry(ctx context.Context, retirementID, leaseOwner, errorClass string, backoff time.Duration) error
}

// GraphResult summarizes one standalone scope Neo4j retraction pass.
type GraphResult struct {
	RelationshipsDeleted int64
	NodesDeleted         int64
	NodesDemoted         int64
	StepCursor           string
}

// GraphRetractor retracts one standalone scope from Neo4j.
type GraphRetractor interface {
	RetractScope(ctx context.Context, scopeID string, batchSize int) (GraphResult, error)
}

// MaintenanceGate is the optional shared reducer maintenance admission gate.
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// Config configures the standalone scope retirement runner loop.
type Config struct {
	PollInterval time.Duration
	LeaseOwner   string
	LeaseTTL     time.Duration
	RetryBackoff time.Duration
	BatchSize    int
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

func (c Config) retryBackoff() time.Duration {
	if c.RetryBackoff <= 0 {
		return defaultRetryBackoff
	}
	return c.RetryBackoff
}

func (c Config) batchSize() int {
	if c.BatchSize <= 0 {
		return defaultBatchSize
	}
	return c.BatchSize
}

// CycleResult summarizes one RunOnce execution.
type CycleResult struct {
	Claimed                   bool
	RetirementID              string
	ScopeIDHash               string
	GraphNodesDeleted         int64
	GraphRelationshipsDeleted int64
	GraphNodesDemoted         int64
	RowsDeleted               map[string]int64
	Duration                  time.Duration
}

// Runner claims pending standalone scope_retirements tombstones, retracts Neo4j
// state, purges Postgres rows, and completes each tombstone.
type Runner struct {
	Store          Store
	GraphRetractor GraphRetractor
	Config         Config
	Gate           MaintenanceGate
	Clock          clock.Clock
	Wait           func(context.Context, time.Duration) error
	Logger         *slog.Logger
}

// Run continuously drains pending scope retirements until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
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
			if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
				if isContextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for scope retirement retry: %w", waitErr)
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
			return fmt.Errorf("wait for scope retirement poll: %w", waitErr)
		}
	}
}

func (r *Runner) runGatedOnce(ctx context.Context) (CycleResult, error) {
	if r.Gate == nil {
		return r.RunOnce(ctx)
	}
	release, pausedReason, err := r.Gate.Acquire(ctx, LoopScopeRetirement)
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

// RunOnce claims and executes at most one due pending scope retirement.
func (r *Runner) RunOnce(ctx context.Context) (CycleResult, error) {
	if err := r.validate(); err != nil {
		return CycleResult{}, err
	}
	started := r.now()
	leaseOwner := strings.TrimSpace(r.Config.LeaseOwner)
	rec, err := r.Store.ClaimNextPending(ctx, leaseOwner, r.Config.leaseTTL())
	if err != nil {
		return CycleResult{}, fmt.Errorf("claim pending scope retirement: %w", err)
	}
	if rec == nil {
		return CycleResult{Claimed: false}, nil
	}

	out := CycleResult{
		Claimed:      true,
		RetirementID: rec.RetirementID,
		ScopeIDHash:  rec.ScopeIDHash,
	}

	// Step 1: Retract Neo4j graph state before purging Postgres.
	graphRes, err := r.GraphRetractor.RetractScope(ctx, rec.ScopeID, r.Config.batchSize())
	if err != nil {
		r.scheduleRetry(ctx, rec, leaseOwner, "graph_retract_failed", err)
		return out, fmt.Errorf("retract graph for scope retirement %s: %w", rec.RetirementID, err)
	}
	out.GraphNodesDeleted = graphRes.NodesDeleted
	out.GraphRelationshipsDeleted = graphRes.RelationshipsDeleted
	out.GraphNodesDemoted = graphRes.NodesDemoted
	if err := r.Store.RecordGraphRetracted(
		ctx, rec.RetirementID, leaseOwner,
		graphRes.NodesDeleted, graphRes.RelationshipsDeleted, graphRes.StepCursor,
	); err != nil {
		r.scheduleRetry(ctx, rec, leaseOwner, "graph_progress_update_failed", err)
		return out, fmt.Errorf("record graph retraction for %s: %w", rec.RetirementID, err)
	}

	// Step 2: Census-derived Postgres purge and tombstone completion.
	completed, err := r.Store.PurgeStandaloneScope(ctx, rec.RetirementID, leaseOwner)
	if err != nil {
		errorClass := "postgres_purge_failed"
		if errors.Is(err, ErrLiveWorkAdmitted) {
			errorClass = "live_work_admitted"
		}
		r.scheduleRetry(ctx, rec, leaseOwner, errorClass, err)
		return out, fmt.Errorf("purge postgres for scope retirement %s: %w", rec.RetirementID, err)
	}
	out.RowsDeleted = completed.RowsDeleted
	out.Duration = r.now().Sub(started)
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "standalone scope retirement completed",
			slog.String("retirement_id", rec.RetirementID),
			slog.String("scope_id_hash", rec.ScopeIDHash),
			slog.String("collector_kind", rec.CollectorKind),
			slog.Int64("graph_nodes_deleted", out.GraphNodesDeleted),
			slog.Int64("graph_relationships_deleted", out.GraphRelationshipsDeleted),
			slog.Int64("graph_nodes_demoted", out.GraphNodesDemoted),
			slog.Any("rows_deleted", out.RowsDeleted),
			slog.Float64("duration_seconds", out.Duration.Seconds()),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
	return out, nil
}

func (r *Runner) scheduleRetry(ctx context.Context, rec *PendingRetirement, leaseOwner, errorClass string, cause error) {
	retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retryScheduleBound)
	defer cancel()
	retryErr := r.Store.ScheduleRetry(retryCtx, rec.RetirementID, leaseOwner, errorClass, r.Config.retryBackoff())
	if r.Logger != nil {
		r.Logger.WarnContext(retryCtx, "standalone scope retirement attempt failed; scheduled retry",
			slog.String("retirement_id", rec.RetirementID),
			slog.String("scope_id_hash", rec.ScopeIDHash),
			slog.String("collector_kind", rec.CollectorKind),
			slog.Int("attempt_count", rec.AttemptCount),
			telemetry.FailureClassAttr(errorClass),
			log.Err(cause),
			slog.Any("retry_schedule_error", retryErr),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

func (r *Runner) validate() error {
	if r.Store == nil {
		return ErrStoreRequired
	}
	if r.GraphRetractor == nil {
		return ErrGraphRetractorRequired
	}
	if strings.TrimSpace(r.Config.LeaseOwner) == "" {
		return fmt.Errorf("scope retirement lease owner is required")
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
