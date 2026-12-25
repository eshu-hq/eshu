// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	awsfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
	gcpfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/gcp"
	incidentfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/incident"
	actionsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook/actions"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/webhook/intake"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/trace"
)

const (
	retiredDrainOwner               = "webhook-intake-startup-drain"
	retiredDrainBatchLimit          = 100
	retiredDrainMaxBatchesPerTable  = 100
	retiredDrainClaimLease          = 2 * time.Minute
	retiredDrainTimeout             = 2 * time.Minute
	retiredDrainUnauthorizedClass   = "unauthorized_target"
	retiredDrainUnauthorizedMessage = "no authorized collector instance during startup drain"
	sqlStateUndefinedTable          = "42P01"
)

type retiredAWSTriggerStore interface {
	ReapExpiredTriggerClaims(ctx context.Context, asOf time.Time, limit int) ([]awsfreshness.StoredTrigger, error)
	ClaimQueuedTriggers(ctx context.Context, owner string, claimedAt time.Time, limit int, leaseDuration time.Duration) ([]awsfreshness.StoredTrigger, error)
	MarkTriggersHandedOff(ctx context.Context, triggers []awsfreshness.StoredTrigger, handedOffAt time.Time) error
	MarkTriggersFailed(ctx context.Context, triggers []awsfreshness.StoredTrigger, failedAt time.Time, failureClass, failureMessage string) error
}

type retiredGCPTriggerStore interface {
	ReapExpiredTriggerClaims(ctx context.Context, asOf time.Time, limit int) ([]gcpfreshness.StoredTrigger, error)
	ClaimQueuedTriggers(ctx context.Context, owner string, claimedAt time.Time, limit int, leaseDuration time.Duration) ([]gcpfreshness.StoredTrigger, error)
	MarkTriggersHandedOff(ctx context.Context, triggers []gcpfreshness.StoredTrigger, handedOffAt time.Time) error
	MarkTriggersFailed(ctx context.Context, triggers []gcpfreshness.StoredTrigger, failedAt time.Time, failureClass, failureMessage string) error
}

type retiredIncidentTriggerStore interface {
	ReapExpiredTriggerClaims(ctx context.Context, asOf time.Time, limit int) ([]webhook.StoredIncidentFreshnessTrigger, error)
	ClaimQueuedTriggers(ctx context.Context, owner string, claimedAt time.Time, limit int, leaseDuration time.Duration) ([]webhook.StoredIncidentFreshnessTrigger, error)
	MarkTriggersHandedOff(ctx context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, handedOffAt time.Time) error
	MarkTriggersFailed(ctx context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, failedAt time.Time, failureClass, failureMessage string) error
}

type retiredActionsTriggerStore interface {
	Reap(ctx context.Context, asOf time.Time, limit int) (webhook.ActionsReapResult, error)
	Claim(ctx context.Context, owner string, at time.Time, limit int, lease time.Duration) ([]webhook.StoredActionsTrigger, error)
	Ack(ctx context.Context, claim webhook.StoredActionsTrigger, at time.Time) (bool, error)
	Fail(ctx context.Context, claim webhook.StoredActionsTrigger, at time.Time, class string) (bool, error)
}

type retiredDrainSubmitter interface {
	SubmitAWS(ctx context.Context, trigger awsfreshness.Trigger, receivedAt time.Time) (awsfreshness.StoredTrigger, error)
	SubmitGCP(ctx context.Context, trigger gcpfreshness.Trigger, receivedAt time.Time) (gcpfreshness.StoredTrigger, error)
	SubmitIncident(ctx context.Context, trigger webhook.IncidentFreshnessTrigger, receivedAt time.Time) (webhook.StoredIncidentFreshnessTrigger, error)
	SubmitActions(ctx context.Context, trigger webhook.ActionsTrigger, receivedAt time.Time) (webhook.StoredActionsTrigger, error)
}

type retiredDrainCounts struct {
	AWS      int
	GCP      int
	Incident int
	Actions  int
}

type retiredTriggerDrainer struct {
	aws        retiredAWSTriggerStore
	gcp        retiredGCPTriggerStore
	incident   retiredIncidentTriggerStore
	actions    retiredActionsTriggerStore
	submitter  retiredDrainSubmitter
	logger     *slog.Logger
	now        func() time.Time
	batchLimit int
	maxBatches int
	claimLease time.Duration
	timeout    time.Duration
}

// drainRetiredTriggerTables performs a bounded startup pass over the four
// retired Postgres trigger tables (aws_freshness_triggers,
// gcp_freshness_triggers, incident_freshness_triggers,
// cicd_actions_deliveries) before webhook-intake begins serving HTTP.
//
// EnsureSchema is deliberately NOT run on these tables: if a table does not
// exist (fresh DB or post-DROP migration), SQLSTATE 42P01 is treated as zero
// rows and skipped cleanly. Any remaining queued row is claimed, forwarded
// through submitter to eshu-workflow over workflow.v1, and marked handed off
// (or failed as unauthorized_target). Any claim-plane or unexpected database
// failure aborts startup so queued work is never silently abandoned.
func drainRetiredTriggerTables(
	ctx context.Context,
	db *sql.DB,
	submitter *intake.WorkflowSubmitter,
	logger *slog.Logger,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) error {
	if db == nil {
		return errors.New("retired trigger drain database is required")
	}
	if submitter == nil {
		return errors.New("retired trigger drain workflow submitter is required")
	}
	wrap := func(name string) *postgres.InstrumentedDB {
		return &postgres.InstrumentedDB{
			Inner:       postgres.SQLDB{DB: db},
			Tracer:      tracer,
			Instruments: instruments,
			StoreName:   name,
		}
	}
	drainer := retiredTriggerDrainer{
		aws:        awsfreshnessstore.NewAWSFreshnessStore(wrap("aws_freshness_triggers")),
		gcp:        gcpfreshnessstore.NewGCPFreshnessStore(wrap("gcp_freshness_triggers")),
		incident:   incidentfreshnessstore.NewIncidentFreshnessStore(wrap("incident_freshness_triggers")),
		actions:    actionsstore.NewStore(wrap("cicd_actions_deliveries")),
		submitter:  submitter,
		logger:     logger,
		now:        time.Now,
		batchLimit: retiredDrainBatchLimit,
		maxBatches: retiredDrainMaxBatchesPerTable,
		claimLease: retiredDrainClaimLease,
		timeout:    retiredDrainTimeout,
	}
	_, err := drainer.drain(ctx)
	return err
}

func (d retiredTriggerDrainer) drain(ctx context.Context) (retiredDrainCounts, error) {
	if d.submitter == nil {
		return retiredDrainCounts{}, errors.New("retired trigger drain workflow submitter is required")
	}
	if d.now == nil {
		d.now = time.Now
	}
	if d.batchLimit <= 0 {
		d.batchLimit = retiredDrainBatchLimit
	}
	if d.maxBatches <= 0 {
		d.maxBatches = retiredDrainMaxBatchesPerTable
	}
	if d.claimLease <= 0 {
		d.claimLease = retiredDrainClaimLease
	}
	if d.timeout <= 0 {
		d.timeout = retiredDrainTimeout
	}

	drainCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	var counts retiredDrainCounts
	var err error

	if d.aws != nil {
		counts.AWS, err = d.drainAWS(drainCtx)
		if err != nil {
			return counts, err
		}
	}
	if d.gcp != nil {
		counts.GCP, err = d.drainGCP(drainCtx)
		if err != nil {
			return counts, err
		}
	}
	if d.incident != nil {
		counts.Incident, err = d.drainIncident(drainCtx)
		if err != nil {
			return counts, err
		}
	}
	if d.actions != nil {
		counts.Actions, err = d.drainActions(drainCtx)
		if err != nil {
			return counts, err
		}
	}

	if d.logger != nil {
		d.logger.InfoContext(ctx, "webhook-intake retired trigger table drain completed",
			slog.Int("aws_drained", counts.AWS),
			slog.Int("gcp_drained", counts.GCP),
			slog.Int("incident_drained", counts.Incident),
			slog.Int("actions_drained", counts.Actions),
		)
	}
	return counts, nil
}

func (d retiredTriggerDrainer) nowUTC() time.Time {
	return d.now().UTC()
}

func (d retiredTriggerDrainer) drainAWS(ctx context.Context) (int, error) {
	return drainRetiredTable(ctx, d, retiredTableOps[awsfreshness.StoredTrigger]{
		table: "aws_freshness_triggers",
		reap: func(ctx context.Context, asOf time.Time, limit int) (int, error) {
			reaped, err := d.aws.ReapExpiredTriggerClaims(ctx, asOf, limit)
			return len(reaped), err
		},
		claim: d.aws.ClaimQueuedTriggers,
		submit: func(ctx context.Context, item awsfreshness.StoredTrigger, at time.Time) (bool, error) {
			stored, err := d.submitter.SubmitAWS(ctx, item.Trigger, at)
			if err != nil {
				return false, err
			}
			return string(stored.Status) == string(webhook.TriggerStatusIgnored), nil
		},
		markHandedOff: d.aws.MarkTriggersHandedOff,
		markUnauthorized: func(ctx context.Context, items []awsfreshness.StoredTrigger, at time.Time) error {
			return d.aws.MarkTriggersFailed(ctx, items, at, retiredDrainUnauthorizedClass, retiredDrainUnauthorizedMessage)
		},
	})
}

func (d retiredTriggerDrainer) drainGCP(ctx context.Context) (int, error) {
	return drainRetiredTable(ctx, d, retiredTableOps[gcpfreshness.StoredTrigger]{
		table: "gcp_freshness_triggers",
		reap: func(ctx context.Context, asOf time.Time, limit int) (int, error) {
			reaped, err := d.gcp.ReapExpiredTriggerClaims(ctx, asOf, limit)
			return len(reaped), err
		},
		claim: d.gcp.ClaimQueuedTriggers,
		submit: func(ctx context.Context, item gcpfreshness.StoredTrigger, at time.Time) (bool, error) {
			stored, err := d.submitter.SubmitGCP(ctx, item.Trigger, at)
			if err != nil {
				return false, err
			}
			return string(stored.Status) == string(webhook.TriggerStatusIgnored), nil
		},
		markHandedOff: d.gcp.MarkTriggersHandedOff,
		markUnauthorized: func(ctx context.Context, items []gcpfreshness.StoredTrigger, at time.Time) error {
			return d.gcp.MarkTriggersFailed(ctx, items, at, retiredDrainUnauthorizedClass, retiredDrainUnauthorizedMessage)
		},
	})
}

func (d retiredTriggerDrainer) drainIncident(ctx context.Context) (int, error) {
	return drainRetiredTable(ctx, d, retiredTableOps[webhook.StoredIncidentFreshnessTrigger]{
		table: "incident_freshness_triggers",
		reap: func(ctx context.Context, asOf time.Time, limit int) (int, error) {
			reaped, err := d.incident.ReapExpiredTriggerClaims(ctx, asOf, limit)
			return len(reaped), err
		},
		claim: d.incident.ClaimQueuedTriggers,
		submit: func(ctx context.Context, item webhook.StoredIncidentFreshnessTrigger, at time.Time) (bool, error) {
			stored, err := d.submitter.SubmitIncident(ctx, item.IncidentFreshnessTrigger, at)
			if err != nil {
				return false, err
			}
			return stored.Status == webhook.TriggerStatusIgnored, nil
		},
		markHandedOff: d.incident.MarkTriggersHandedOff,
		markUnauthorized: func(ctx context.Context, items []webhook.StoredIncidentFreshnessTrigger, at time.Time) error {
			return d.incident.MarkTriggersFailed(ctx, items, at, retiredDrainUnauthorizedClass, retiredDrainUnauthorizedMessage)
		},
	})
}

func (d retiredTriggerDrainer) drainActions(ctx context.Context) (int, error) {
	return drainRetiredTable(ctx, d, retiredTableOps[webhook.StoredActionsTrigger]{
		table: "cicd_actions_deliveries",
		reap: func(ctx context.Context, asOf time.Time, limit int) (int, error) {
			res, err := d.actions.Reap(ctx, asOf, limit)
			return res.Requeued + res.Exhausted, err
		},
		claim: d.actions.Claim,
		submit: func(ctx context.Context, item webhook.StoredActionsTrigger, at time.Time) (bool, error) {
			stored, err := d.submitter.SubmitActions(ctx, item.ActionsTrigger, at)
			if err != nil {
				return false, err
			}
			return stored.Status == webhook.TriggerStatusIgnored, nil
		},
		markHandedOff: func(ctx context.Context, items []webhook.StoredActionsTrigger, at time.Time) error {
			for _, item := range items {
				if _, err := d.actions.Ack(ctx, item, at); err != nil {
					return err
				}
			}
			return nil
		},
		markUnauthorized: func(ctx context.Context, items []webhook.StoredActionsTrigger, at time.Time) error {
			for _, item := range items {
				if _, err := d.actions.Fail(ctx, item, at, retiredDrainUnauthorizedClass); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

type retiredTableOps[T any] struct {
	table            string
	reap             func(ctx context.Context, asOf time.Time, limit int) (int, error)
	claim            func(ctx context.Context, owner string, at time.Time, limit int, lease time.Duration) ([]T, error)
	submit           func(ctx context.Context, item T, at time.Time) (ignored bool, err error)
	markHandedOff    func(ctx context.Context, items []T, at time.Time) error
	markUnauthorized func(ctx context.Context, items []T, at time.Time) error
}

func drainRetiredTable[T any](
	ctx context.Context,
	d retiredTriggerDrainer,
	ops retiredTableOps[T],
) (int, error) {
	for batch := 0; batch < d.maxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("reap retired %s: %w", ops.table, err)
		}
		reaped, err := ops.reap(ctx, d.nowUTC(), d.batchLimit)
		if err != nil {
			if isUndefinedTableError(err) {
				return 0, nil
			}
			return 0, fmt.Errorf("reap retired %s: %w", ops.table, err)
		}
		if reaped < d.batchLimit {
			break
		}
		if batch == d.maxBatches-1 {
			return 0, fmt.Errorf("reap retired %s exceeded batch cap (%d batches)", ops.table, d.maxBatches)
		}
	}

	drained := 0
	for batch := 0; batch < d.maxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return drained, fmt.Errorf("claim retired %s: %w", ops.table, err)
		}
		claimed, err := ops.claim(ctx, retiredDrainOwner, d.nowUTC(), d.batchLimit, d.claimLease)
		if err != nil {
			if isUndefinedTableError(err) {
				return drained, nil
			}
			return drained, fmt.Errorf("claim retired %s: %w", ops.table, err)
		}
		if len(claimed) == 0 {
			return drained, nil
		}

		var handedOff, ignored []T
		for _, item := range claimed {
			isIgnored, submitErr := ops.submit(ctx, item, d.nowUTC())
			if submitErr != nil {
				if len(handedOff) > 0 {
					_ = ops.markHandedOff(ctx, handedOff, d.nowUTC())
				}
				if len(ignored) > 0 {
					_ = ops.markUnauthorized(ctx, ignored, d.nowUTC())
				}
				return drained + len(handedOff) + len(ignored), fmt.Errorf("submit retired %s row to workflow.v1: %w", ops.table, submitErr)
			}
			if isIgnored {
				ignored = append(ignored, item)
			} else {
				handedOff = append(handedOff, item)
			}
		}

		if len(handedOff) > 0 {
			if err := ops.markHandedOff(ctx, handedOff, d.nowUTC()); err != nil {
				return drained, fmt.Errorf("mark retired %s handed off: %w", ops.table, err)
			}
		}
		if len(ignored) > 0 {
			if err := ops.markUnauthorized(ctx, ignored, d.nowUTC()); err != nil {
				return drained + len(handedOff), fmt.Errorf("mark retired %s unauthorized: %w", ops.table, err)
			}
		}

		drained += len(claimed)
		if len(claimed) < d.batchLimit {
			return drained, nil
		}
		if batch == d.maxBatches-1 {
			return drained, fmt.Errorf("drain retired %s exceeded batch cap (%d batches); restart after remaining rows drain", ops.table, d.maxBatches)
		}
	}
	return drained, nil
}

func isUndefinedTableError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == sqlStateUndefinedTable {
		return true
	}
	var sqlStateErr interface{ SQLState() string }
	if errors.As(err, &sqlStateErr) && sqlStateErr.SQLState() == sqlStateUndefinedTable {
		return true
	}
	return false
}
