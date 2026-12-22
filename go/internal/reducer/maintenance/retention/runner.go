// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	defaultGenerationRetentionPollInterval = time.Hour

	// defaultGenerationRetentionSkippedRetryBaseInterval is the first retry
	// delay after a pass that found candidates but pruned none (#7398). A
	// skipped-only backlog is usually transiently blocked (a batch over the
	// row limit that a later pass admits, or a scope whose lock frees), so
	// retrying at poll cadence leaves it standing a full interval. The delay
	// doubles per consecutive skipped-only pass and is capped at the poll
	// interval, so a permanently-blocked backlog converges back to the
	// configured cadence instead of retrying hot forever.
	defaultGenerationRetentionSkippedRetryBaseInterval = time.Minute

	// generationRetentionPredeleteDeadlineDivisor sets each pre-delete's
	// per-pass wall deadline (search index, #7427; chunk, #10020) to a
	// quarter of the poll interval when the policy sets none, so one
	// pass's committed batches always end well before the next poll. Each
	// pre-delete gets its own quarter, so the two together stay within
	// half the interval.
	generationRetentionPredeleteDeadlineDivisor = 4
)

// Policy bounds automated cleanup of superseded source
// generations. Raw scope and generation identifiers are intentionally absent
// from the runner contract; the storage implementation owns candidate locking.
// HardMaxSupersededAge (#7585) caps the count preference: ordinary superseded
// history older than it is eligible even within the retained count.
type Policy struct {
	MinSupersededGenerations          int
	VulnIntelMinSupersededGenerations int
	MaxSupersededAge                  time.Duration
	DeactivatedMaxSupersededAge       time.Duration
	FailedMaxAge                      time.Duration
	HardMaxSupersededAge              time.Duration
	BatchGenerationLimit              int
	BatchRowLimit                     int
	PolicyScope                       string
	PolicyRevision                    string
	// SearchIndexPredeleteDeadline bounds the wall time of one pass's search
	// index pre-delete batches (#7427). RunOnce sets a quarter of the poll
	// interval when it is unset.
	SearchIndexPredeleteDeadline time.Duration
	// SearchIndexPredeleteRowCap bounds the search index rows one pass's
	// pre-delete deletes and, separately, the rows one orphan sweep deletes
	// (#7427, #8281 review): one cap, so lowering it for WAL or I/O pressure
	// bounds both. Unset (0) leaves each side's 2,000,000-row default.
	SearchIndexPredeleteRowCap int64
	// ChunkPredeleteDeadline bounds the wall time of one pass's over-limit
	// chunk pre-delete batches (#10020). RunOnce sets a quarter of the
	// poll interval when it is unset.
	ChunkPredeleteDeadline time.Duration
	// ChunkPredeleteRowCap bounds the fact and content rows one pass's
	// chunk pre-delete drains. Unset (0) leaves the 500,000-row default.
	ChunkPredeleteRowCap int64
	// SearchIndexSupersededSweepEnabled opts into the #8231 superseded
	// sweep: index rows of still-existing superseded generations are
	// removed while their facts stay held. Off by default; enablement stays
	// held until the issue's gate-(b) dead-tuple/bloat evidence lands.
	SearchIndexSupersededSweepEnabled bool
	// RelationshipRetentionSweepEnabled enables deleting orphan relationship
	// rows (#10823). The zero value is off; the reducer env default is on.
	// The read-only census always runs.
	RelationshipRetentionSweepEnabled bool
	// RelationshipRetentionRowCap bounds one relationship sweep pass's deleted
	// rows; unset (0) leaves the storage default of 100,000.
	RelationshipRetentionRowCap int64
	// ContainerImageSupportRetentionDeletesEnabled opts into deleting
	// unreferenced container_image_identity_support_sets and child supports
	// older than the grace window (#12152). Off by default; the read-only
	// census runs whenever the sweeper is wired.
	ContainerImageSupportRetentionDeletesEnabled bool
	// ContainerImageSupportRetentionRowCap bounds one container-image support
	// sweep pass's deleted rows; unset (0) leaves the storage default (100,000).
	ContainerImageSupportRetentionRowCap int64
	// ContainerImageSupportRetentionGraceWindow protects recently created
	// unreferenced support sets; unset (0) leaves the storage default (1h).
	ContainerImageSupportRetentionGraceWindow time.Duration
	// SearchIndexReindexEnabled opts into automated online per-leaf PK
	// REINDEX INDEX CONCURRENTLY (#11944 Stage 2).
	SearchIndexReindexEnabled bool
	// SearchIndexReindexTimeout bounds one REINDEX run; unset (<= 0) uses 30m.
	SearchIndexReindexTimeout time.Duration
	// SearchIndexReindexCooldown spaces repeat attempts per leaf; unset (<= 0) uses 24h.
	SearchIndexReindexCooldown time.Duration
	// SearchIndexReindexMinIndexBytes sets the minimum PK bytes to admit a leaf (<= 0 uses 4 GiB).
	SearchIndexReindexMinIndexBytes int64
	// SearchIndexReindexMaxIndexBytes caps PK bytes automated REINDEX may touch (<= 0 uses 256 GiB).
	SearchIndexReindexMaxIndexBytes int64
	// SearchIndexReindexMinIndexBytesPerRow sets minimum PK bytes/row (<= 0 uses 8 KiB).
	SearchIndexReindexMinIndexBytesPerRow int64
}

// Result summarizes one bounded cleanup transaction.
// RowsPruned is keyed by bounded table or data-class names. PhaseDurations is
// keyed by the storage implementation's closed phase names, and ScopeLockHold
// is how long the transaction held its scope row locks, the window a concurrent
// fact insert into one of those scopes waits out (#7279).
type Result struct {
	LeaseAcquired                  bool
	GenerationsPruned              int
	GenerationsPrunedByClass       map[string]int
	RowsPruned                     map[string]int64
	Skipped                        map[string]int
	OldestEligibleAge              time.Duration
	Duration                       time.Duration
	PhaseDurations                 map[string]time.Duration
	ScopeLockHold                  time.Duration
	LedgerRowsPruned               map[string]int64
	LedgerRowsCounted              map[string]int64
	FactKeyRowsPruned              map[string]int64
	FactKeyRowsCounted             map[string]int64
	RowsOverLimit                  int64
	LockedScopeRows                int
	SearchIndexBatches             int
	ChunkPredeleteBatches          int
	PredrainedOverLimitGenerations int
	PredrainedSkippedRows          int64
	SupportsPredrainRows           int64
	SupportsPredrainBatches        int
	SupportsPredrainDuration       time.Duration
	SupportsPredrainBatchDurations []time.Duration
}

// ErrKeyIndexUnavailable marks a cycle the pruner refused
// because an index its retention statements depend on is missing or invalid
// (#7279). The runner reports it as failure reason key_index_unavailable and
// retries on its next poll; an operator rebuilds the index to clear it.
var ErrKeyIndexUnavailable = errors.New("generation retention key index unavailable")

// Pruner runs one bounded generation-retention cleanup
// transaction.
type Pruner interface {
	PruneSupersededGenerations(context.Context, Policy) (Result, error)
}

// Config configures the retention cleanup loop.
type Config struct {
	PollInterval  time.Duration
	BatchCooldown time.Duration
	LeaseOwner    string
	LeaseTTL      time.Duration
	Policy        Policy
}

func (c Config) pollInterval() time.Duration {
	if c.PollInterval <= 0 {
		return defaultGenerationRetentionPollInterval
	}
	return c.PollInterval
}

// Runner prunes superseded source-generation history in
// bounded Postgres transactions beside normal reducer intent processing.
type Runner struct {
	Pruner       Pruner
	LeaseManager PartitionLeaseManager
	Config       Config
	Wait         func(context.Context, time.Duration) error

	Instruments *telemetry.Instruments
	Logger      *slog.Logger

	// OrphanSweeper, when set, sweeps search index rows of generations that
	// no longer exist once per poll interval, after the pass (#7427 PR2).
	OrphanSweeper OrphanSweeper
	// SupersededSweeper, when set and enabled by the policy, sweeps search
	// index rows of still-existing superseded generations once per poll
	// interval, after the orphan sweep (#8231).
	SupersededSweeper SupersededSweeper
	// RelationshipSweeper, when set, runs the relationship retention census
	// every poll interval and, when the policy enables it, the sweep (#10823).
	RelationshipSweeper RelationshipSweeper
	// ContainerImageSupportSweeper, when set, runs the unreferenced
	// container-image support-set census every poll interval and, when the
	// policy enables it, the bounded wait-free sweep (#12152).
	ContainerImageSupportSweeper ContainerImageSupportSweeper
	// PartitionSizes, when set, takes the catalog-only per-partition
	// size-vs-rowcount census on the orphan-sweep cadence, after the pass
	// (#10874). It reads pg_class only and holds no row lock.
	PartitionSizes PartitionSizesCensuser
	// PartitionReindexer, when set and enabled by the policy, runs at most
	// one bounded online REINDEX INDEX CONCURRENTLY per due census pass
	// (#11944 Stage 2), using PartitionSizesResult without overlapping retention
	// deletes.
	PartitionReindexer PartitionReindexer
	// Now is the clock for the sweep cadence; nil uses time.Now.
	Now func() time.Time
	// lastOrphanSweep is when the last sweep started. A Runner is driven by
	// one goroutine, so it needs no lock.
	lastOrphanSweep time.Time
	// lastSearchIndexReindex records the last attempt time per leaf for the
	// #11944 Stage 2 cooldown window. A Runner is driven by one goroutine.
	lastSearchIndexReindex map[string]time.Time
	// lastSupersededSweep is when the last superseded sweep started (#8231).
	lastSupersededSweep time.Time
	// lastRelationshipSweep and relationshipCapped drive the relationship
	// sweep cadence: a capped pass re-runs after a sixth of the poll interval.
	lastRelationshipSweep time.Time
	relationshipCapped    bool
	// lastContainerImageSupportSweep and containerImageSupportCapped drive the
	// container-image support sweep cadence (#12152).
	lastContainerImageSupportSweep time.Time
	containerImageSupportCapped    bool
}

// Run drains eligible retention batches until the context is cancelled. A
// pass that prunes drains immediately into the next pass; a pass that finds
// nothing sleeps the full poll interval; a pass that finds candidates but
// prunes none retries soon with backoff bounded by the poll interval (#7398).
func (r *Runner) Run(ctx context.Context) error {
	if err := r.validate(); err != nil {
		return err
	}

	consecutiveSkipped := 0
	for {
		if ctx.Err() != nil {
			return nil
		}

		result, err := r.RunOnce(ctx)
		if err != nil {
			consecutiveSkipped = 0
			r.recordFailure(ctx, err)
			if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
				if contextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for generation retention retry: %w", waitErr)
			}
			continue
		}
		if !result.LeaseAcquired {
			consecutiveSkipped = 0
			if waitErr := r.wait(ctx, r.Config.pollInterval()); waitErr != nil {
				if contextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for generation retention lease retry: %w", waitErr)
			}
			continue
		}
		if result.GenerationsPruned > 0 {
			consecutiveSkipped = 0
			if cooldown := r.Config.BatchCooldown; cooldown > 0 {
				if waitErr := r.wait(ctx, cooldown); waitErr != nil {
					if contextDone(ctx, waitErr) {
						return nil
					}
					return fmt.Errorf("wait for generation retention batch cooldown: %w", waitErr)
				}
			}
			continue
		}
		if generationRetentionSkippedTotal(result.Skipped) > 0 {
			// Candidates exist but none was pruned: the backlog is only
			// temporarily blocked, so retry soon with a bounded backoff
			// rather than sleeping a full poll interval.
			consecutiveSkipped++
			waitFor := r.shortenForContainerImageSupportBacklog(
				r.shortenForRelationshipBacklog(generationRetentionSkippedRetryInterval(r.Config.pollInterval(), consecutiveSkipped)),
			)
			if waitErr := r.wait(ctx, waitFor); waitErr != nil {
				if contextDone(ctx, waitErr) {
					return nil
				}
				return fmt.Errorf("wait for generation retention skipped retry: %w", waitErr)
			}
			continue
		}
		// No prunable candidates and none skipped. Candidates skipped by the
		// candidate SELECT's SKIP LOCKED stay invisible here by design and
		// keep this full sleep (explicit lock skips such as advisory_lock_busy
		// and work_lock_busy report Skipped > 0 and take the bounded retry
		// branch above). The lock holder is making progress on those rows,
		// and the next poll sees whatever it left behind.
		consecutiveSkipped = 0
		if waitErr := r.wait(ctx, r.shortenForContainerImageSupportBacklog(r.shortenForRelationshipBacklog(r.Config.pollInterval()))); waitErr != nil {
			if contextDone(ctx, waitErr) {
				return nil
			}
			return fmt.Errorf("wait for generation retention work: %w", waitErr)
		}
	}
}

// RunOnce executes one bounded retention cleanup transaction.
func (r *Runner) RunOnce(ctx context.Context) (Result, error) {
	if err := r.validate(); err != nil {
		return Result{}, err
	}
	passCtx, claimed, release, err := r.acquirePartitionLease(ctx)
	if err != nil {
		return Result{}, err
	}
	if !claimed {
		return Result{LeaseAcquired: false}, nil
	}
	defer release()

	policy := r.Config.Policy
	if policy.SearchIndexPredeleteDeadline <= 0 {
		policy.SearchIndexPredeleteDeadline = r.Config.pollInterval() / generationRetentionPredeleteDeadlineDivisor
	}
	if policy.ChunkPredeleteDeadline <= 0 {
		policy.ChunkPredeleteDeadline = r.Config.pollInterval() / generationRetentionPredeleteDeadlineDivisor
	}
	result, err := r.Pruner.PruneSupersededGenerations(passCtx, policy)
	if leaseErr := r.runPostPruneSweeps(passCtx, policy); leaseErr != nil {
		return Result{}, leaseErr
	}
	if err != nil {
		return Result{}, fmt.Errorf("prune superseded generations: %w", err)
	}
	result.LeaseAcquired = true
	r.recordResult(passCtx, result)
	return result, nil
}

func (r *Runner) validate() error {
	if r.Pruner == nil {
		return errors.New("generation retention pruner is required")
	}
	if r.LeaseManager != nil && strings.TrimSpace(r.Config.LeaseOwner) == "" {
		return errors.New("generation retention lease owner is required")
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

func (r *Runner) recordResult(ctx context.Context, result Result) {
	if r.Instruments != nil {
		if result.RowsOverLimit > 0 {
			r.Instruments.GenerationRetentionOverLimitBatches.Add(ctx, 1)
		}
		if result.GenerationsPruned > 0 {
			r.Instruments.GenerationRetentionPruned.Add(ctx, int64(result.GenerationsPruned))
			r.Instruments.GenerationRetentionBatchSize.Record(ctx, int64(result.GenerationsPruned))
		}
		for tableName, rows := range result.RowsPruned {
			if rows <= 0 {
				continue
			}
			r.Instruments.GenerationRetentionRowsPruned.Add(ctx, rows, metric.WithAttributes(
				attribute.String("table", tableName),
			))
		}
		if result.Duration > 0 {
			r.Instruments.GenerationRetentionDuration.Record(ctx, result.Duration.Seconds())
		}
		if result.OldestEligibleAge > 0 {
			r.Instruments.GenerationRetentionOldestEligibleAge.Record(ctx, result.OldestEligibleAge.Seconds())
		}
		for phase, duration := range result.PhaseDurations {
			r.Instruments.GenerationRetentionPhaseDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
				attribute.String("phase", phase),
			))
		}
		if result.ScopeLockHold > 0 {
			r.Instruments.GenerationRetentionScopeLockHold.Record(ctx, result.ScopeLockHold.Seconds())
		}
		if result.SearchIndexBatches > 0 {
			r.Instruments.GenerationRetentionSearchIndexBatches.Record(ctx, int64(result.SearchIndexBatches))
		}
		if result.ChunkPredeleteBatches > 0 {
			r.Instruments.GenerationRetentionChunkPredeleteBatches.Record(ctx, int64(result.ChunkPredeleteBatches))
		}
		if result.PredrainedOverLimitGenerations > 0 {
			r.Instruments.GenerationRetentionPredrainedOverLimitGenerations.Record(ctx, int64(result.PredrainedOverLimitGenerations))
		}
		if result.PredrainedSkippedRows > 0 {
			r.Instruments.GenerationRetentionPredrainedSkippedRows.Record(ctx, result.PredrainedSkippedRows)
		}
		for reason, count := range result.Skipped {
			if count <= 0 {
				continue
			}
			r.Instruments.GenerationRetentionSkipped.Add(ctx, int64(count), metric.WithAttributes(
				attribute.String("reason", reason),
			))
		}
		recordSmartRetentionMetrics(ctx, r.Instruments, result)
	}

	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"generation retention cycle completed",
		slog.Bool("lease_acquired", result.LeaseAcquired),
		slog.Int("generations_pruned", result.GenerationsPruned),
		slog.Any("generations_pruned_by_class", result.GenerationsPrunedByClass),
		slog.Int64("rows_pruned_total", generationRetentionRowsPrunedTotal(result.RowsPruned)),
		slog.Int("skipped_total", generationRetentionSkippedTotal(result.Skipped)),
		slog.Any("skipped_by_reason", result.Skipped),
		slog.Float64("duration_seconds", result.Duration.Seconds()),
		slog.Float64("oldest_eligible_age_seconds", result.OldestEligibleAge.Seconds()),
		slog.Float64("scope_lock_hold_seconds", result.ScopeLockHold.Seconds()),
		slog.Any("phase_seconds", generationRetentionPhaseSeconds(result.PhaseDurations)),
		slog.Any("changed_since_ledger_rows_pruned", result.LedgerRowsPruned),
		slog.Int64("rows_over_batch_row_limit", result.RowsOverLimit),
		slog.Int("locked_scope_rows", result.LockedScopeRows),
		slog.Int("search_index_batches", result.SearchIndexBatches),
		slog.Int("chunk_predelete_batches", result.ChunkPredeleteBatches),
		slog.Int("predrained_over_limit_generations", result.PredrainedOverLimitGenerations),
		slog.Int64("predrained_skipped_rows", result.PredrainedSkippedRows),
		slog.Int64("supports_predrain_rows", result.SupportsPredrainRows),
		slog.Int("supports_predrain_batches", result.SupportsPredrainBatches),
		slog.Float64("supports_predrain_duration_seconds", result.SupportsPredrainDuration.Seconds()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
	if !maps.Equal(result.LedgerRowsPruned, result.LedgerRowsCounted) {
		// A link committed between the pre-count and the one ledger delete
		// statement; it survives whole and goes with its own generation.
		r.Logger.WarnContext(
			ctx,
			"generation retention ledger delete differs from its pre-count",
			slog.Any("changed_since_ledger_rows_pruned", result.LedgerRowsPruned),
			slog.Any("changed_since_ledger_rows_counted", result.LedgerRowsCounted),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
	if !maps.Equal(result.FactKeyRowsPruned, result.FactKeyRowsCounted) {
		// Keys were written between the pre-count and the key sidecar
		// delete (#7420, #10512). Every key of the pruned generations went
		// either way; the census (factkeys.OrphanCensusSQL) shows any orphans.
		r.Logger.WarnContext(
			ctx,
			"generation retention fact key delete differs from its pre-count",
			slog.Any("fact_key_rows_pruned", result.FactKeyRowsPruned),
			slog.Any("fact_key_rows_counted", result.FactKeyRowsCounted),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}

func (r *Runner) recordFailure(ctx context.Context, err error) {
	reason, failureClass, message := "store_error", "generation_retention_error", "generation retention cycle failed"
	if errors.Is(err, ErrKeyIndexUnavailable) {
		reason = "key_index_unavailable"
		failureClass = "generation_retention_key_index_unavailable"
		message = "generation retention cycle refused: retention key index missing or invalid"
	} else if errors.Is(err, errGenerationRetentionLeaseLost) {
		reason = "lease_lost"
		failureClass = "generation_retention_lease_lost"
		message = "generation retention cycle aborted: partition lease lost during renewal"
	}
	if r.Instruments != nil {
		r.Instruments.GenerationRetentionFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String("reason", reason),
		))
	}
	if r.Logger != nil {
		r.Logger.ErrorContext(
			ctx,
			message,
			log.Err(err),
			telemetry.FailureClassAttr(failureClass),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}
