// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// collectorInstanceProjectionRepairPageSize bounds one keyset page of the
// repair sweep.
const collectorInstanceProjectionRepairPageSize = 200

// listNotCurrentCollectorInstancesQuery reads one keyset page of rows whose
// projection is not current, with the same two text expressions the status
// reader selects.
const listNotCurrentCollectorInstancesQuery = `
SELECT instance_id, configuration::text, (configuration->'scan_interval')::text
FROM collector_instances
WHERE NOT projection_current
  AND instance_id > $1
ORDER BY instance_id ASC
LIMIT $2
`

// repairCollectorInstanceProjectionQuery is a single-row compare-and-set: it
// writes the projection only while the stored configuration still hashes to
// the digest of the text the sweep derived it from. A configuration changed
// after the read re-evaluates under READ COMMITTED and matches no row. It
// touches neither updated_at nor any column the scanner authority trigger
// compares.
const repairCollectorInstanceProjectionQuery = `
UPDATE collector_instances
SET extension_hosted = $2,
    scan_interval_ns = $3,
    projection_version = $4,
    projection_source_sha256 = $5
WHERE instance_id = $1
  AND NOT projection_current
  AND collector_instance_configuration_sha256(configuration) = $5
`

// collectorInstanceProjectionSuppressedQuery re-reads a row whose
// compare-and-set matched nothing. TRUE means the row is still not current and
// still hashes to the digest the sweep sent, so nothing raced it: a row-level
// trigger dropped the write. The migration 254 fence does that to a
// public-advisory-owned row for every role that does not own
// scanner_advisory_owned_instances. No row, or FALSE, is a race.
const collectorInstanceProjectionSuppressedQuery = `
SELECT NOT projection_current AND collector_instance_configuration_sha256(configuration) = $2
FROM collector_instances
WHERE instance_id = $1
`

// countNotCurrentCollectorInstancesQuery counts the rows a pass left behind
// that the satellite reader refuses: enabled and not deactivated (reader rule
// 2 in collector/terminal-failure-acknowledgement.md). A disabled or deactivated row
// that is not current is still repaired by the sweep, but the reader never
// refuses it, so it is not backlog.
const countNotCurrentCollectorInstancesQuery = `
SELECT count(*) FROM collector_instances
WHERE NOT projection_current AND enabled AND deactivated_at IS NULL
`

// collectorInstanceProjectionRowOutcome is what one compare-and-set did.
type collectorInstanceProjectionRowOutcome int

const (
	collectorInstanceProjectionRowRepaired collectorInstanceProjectionRowOutcome = iota
	collectorInstanceProjectionRowRaced
	collectorInstanceProjectionRowSuppressed
)

// notCurrentCollectorInstance is one row the sweep read.
type notCurrentCollectorInstance struct {
	instanceID    string
	configuration pgshared.CanonicalCollectorConfiguration
}

// RepairCollectorInstanceProjections repairs the extension_hosted and scan
// interval projection of every collector_instances row that is not current:
// rows another writer inserted or whose configuration it changed without the
// projection, such as an older coordinator binary. Each row is one autocommit
// compare-and-set, so the sweep holds one row lock at a time and needs no lock
// order. It records one pass on the repair instruments and returns the counts.
// A pass the caller's shutdown interrupts records outcome canceled, not error.
// An enabled live row that still is not current stays refused by the
// satellite reader. Under the same recount gate the pass counts the disabled
// or deactivated rows that stay not current and that a hosted-sensitive
// acknowledgement names (AckedDisabledNotCurrent, #11755), which the
// satellite acknowledgements reader refuses; both counts are 0 on a pass that
// found nothing not current.
func (s *WorkflowControlStore) RepairCollectorInstanceProjections(ctx context.Context) (workflow.CollectorInstanceProjectionRepair, error) {
	result, err := s.repairCollectorInstanceProjections(ctx)
	outcome := telemetry.CollectorInstanceProjectionRepairSuccess
	switch {
	case collectorInstanceProjectionRepairCanceled(ctx, err):
		outcome = telemetry.CollectorInstanceProjectionRepairCanceled
	case err != nil:
		outcome = telemetry.CollectorInstanceProjectionRepairError
	}
	s.Instruments.RecordCollectorInstanceProjectionRepair(context.WithoutCancel(ctx), outcome,
		int64(result.Repaired), int64(result.Raced), int64(result.Suppressed), int64(result.NotCurrent),
		int64(result.AckedDisabledNotCurrent))
	return result, err
}

// collectorInstanceProjectionRepairCanceled reports whether a repair pass
// error is the caller's own shutdown: the pass context is done and the error
// wraps context.Canceled. The error decides, not the context alone, so a
// statement that failed on its own as shutdown began, a deadline, or a
// context.Canceled the pass context did not produce still counts as an error.
func collectorInstanceProjectionRepairCanceled(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() != nil && errors.Is(err, context.Canceled)
}

func (s *WorkflowControlStore) repairCollectorInstanceProjections(ctx context.Context) (workflow.CollectorInstanceProjectionRepair, error) {
	var result workflow.CollectorInstanceProjectionRepair
	if s.database == nil {
		return result, fmt.Errorf("workflow control store database is required")
	}
	cursor := ""
	for {
		page, err := s.listNotCurrentCollectorInstances(ctx, cursor)
		if err != nil {
			return result, err
		}
		for _, row := range page {
			outcome, err := s.repairCollectorInstanceProjection(ctx, row)
			if err != nil {
				return result, err
			}
			switch outcome {
			case collectorInstanceProjectionRowRepaired:
				result.Repaired++
			case collectorInstanceProjectionRowSuppressed:
				result.Suppressed++
			default:
				result.Raced++
			}
		}
		if len(page) < collectorInstanceProjectionRepairPageSize {
			break
		}
		cursor = page[len(page)-1].instanceID
	}
	if result.Repaired+result.Raced+result.Suppressed == 0 {
		return result, nil
	}
	notCurrent, err := s.countNotCurrentCollectorInstances(ctx)
	if err != nil {
		return result, err
	}
	result.NotCurrent = notCurrent
	acked, err := s.countAckedDisabledNotCurrentCollectorInstances(ctx)
	if err != nil {
		return result, err
	}
	result.AckedDisabledNotCurrent = acked
	return result, nil
}

func (s *WorkflowControlStore) countNotCurrentCollectorInstances(ctx context.Context) (int, error) {
	rows, err := s.database.QueryContext(ctx, countNotCurrentCollectorInstancesQuery)
	if err != nil {
		return 0, fmt.Errorf("repair collector instance projections: count rows not current: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, fmt.Errorf("repair collector instance projections: count rows not current: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("repair collector instance projections: count rows not current: %w", err)
	}
	return int(count), nil
}

// listNotCurrentCollectorInstances reads one page and closes it before any
// write, so the sweep never holds two pool connections.
func (s *WorkflowControlStore) listNotCurrentCollectorInstances(ctx context.Context, cursor string) ([]notCurrentCollectorInstance, error) {
	rows, err := s.database.QueryContext(ctx, listNotCurrentCollectorInstancesQuery, cursor, collectorInstanceProjectionRepairPageSize)
	if err != nil {
		return nil, fmt.Errorf("repair collector instance projections: list rows not current: %w", err)
	}
	defer func() { _ = rows.Close() }()
	page := make([]notCurrentCollectorInstance, 0)
	for rows.Next() {
		var row notCurrentCollectorInstance
		if err := rows.Scan(&row.instanceID, &row.configuration.Text, &row.configuration.ScanInterval); err != nil {
			return nil, fmt.Errorf("repair collector instance projections: list rows not current: %w", err)
		}
		page = append(page, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("repair collector instance projections: list rows not current: %w", err)
	}
	return page, nil
}

func (s *WorkflowControlStore) repairCollectorInstanceProjection(ctx context.Context, row notCurrentCollectorInstance) (collectorInstanceProjectionRowOutcome, error) {
	projection := pgshared.DeriveCollectorInstanceProjection(row.configuration.Text, row.configuration.ScanInterval)
	digest := pgshared.CollectorInstanceConfigurationSHA256(row.configuration.Text)
	res, err := s.database.ExecContext(ctx, repairCollectorInstanceProjectionQuery,
		row.instanceID,
		projection.ExtensionHosted,
		projection.ScanIntervalNanoseconds(),
		pgshared.CollectorInstanceProjectionVersion,
		digest,
	)
	if err != nil {
		return collectorInstanceProjectionRowRaced, fmt.Errorf("repair collector instance projections: repair %s: %w", row.instanceID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return collectorInstanceProjectionRowRaced, fmt.Errorf("repair collector instance projections: repair %s: %w", row.instanceID, err)
	}
	if affected == 1 {
		return collectorInstanceProjectionRowRepaired, nil
	}
	suppressed, err := s.collectorInstanceProjectionSuppressed(ctx, row.instanceID, digest)
	if err != nil {
		return collectorInstanceProjectionRowRaced, err
	}
	if suppressed {
		return collectorInstanceProjectionRowSuppressed, nil
	}
	return collectorInstanceProjectionRowRaced, nil
}

// collectorInstanceProjectionSuppressed classifies a compare-and-set miss.
func (s *WorkflowControlStore) collectorInstanceProjectionSuppressed(ctx context.Context, instanceID string, digest []byte) (bool, error) {
	rows, err := s.database.QueryContext(ctx, collectorInstanceProjectionSuppressedQuery, instanceID, digest)
	if err != nil {
		return false, fmt.Errorf("repair collector instance projections: re-read %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()
	suppressed := false
	if rows.Next() {
		if err := rows.Scan(&suppressed); err != nil {
			return false, fmt.Errorf("repair collector instance projections: re-read %s: %w", instanceID, err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("repair collector instance projections: re-read %s: %w", instanceID, err)
	}
	return suppressed, nil
}

// listAckedDisabledNotCurrentCollectorInstancesQuery reads the candidates of
// the #11755 acknowledged-disabled backlog: each distinct raw failure class of
// every terminal-failure acknowledgement that names a disabled or deactivated
// collector_instances row whose projection is not current. The join is the
// acknowledgement's primary key columns (collector_kind, collector_instance_id)
// against the instance's, so a row of another kind never matches, as in
// satellite reader rule 4 of collector/terminal-failure-acknowledgement.md. It carries no
// hosted-sensitivity rule: whether a class is hosted-sensitive is decided in Go
// by collector.BoundedFailureClassForInstance, the same test the projected
// store applies.
const listAckedDisabledNotCurrentCollectorInstancesQuery = `
SELECT DISTINCT a.collector_kind, a.collector_instance_id, a.failure_class
FROM collector_terminal_failure_acknowledgements a
JOIN collector_instances i
  ON i.instance_id = a.collector_instance_id AND i.collector_kind = a.collector_kind
WHERE NOT i.projection_current AND (NOT i.enabled OR i.deactivated_at IS NOT NULL)
`

// countAckedDisabledNotCurrentCollectorInstances counts the distinct disabled
// or deactivated instances still not current that a hosted-sensitive
// acknowledgement names. These are the rows the satellite acknowledgements
// reader refuses (rule 4) although the single-instance reader never does, so
// the enabled-live not-current recount excludes them. A class is hosted-sensitive
// when its plain and hosted bounded classes differ, exactly the test of
// projectedTerminalFailureInstances.hostedFlags; an instance is counted once
// however many sensitive classes or scopes name it.
func (s *WorkflowControlStore) countAckedDisabledNotCurrentCollectorInstances(ctx context.Context) (int, error) {
	rows, err := s.database.QueryContext(ctx, listAckedDisabledNotCurrentCollectorInstancesQuery)
	if err != nil {
		return 0, fmt.Errorf("repair collector instance projections: list acknowledged disabled rows not current: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type instanceKey struct{ kind, instanceID string }
	sensitive := make(map[instanceKey]struct{})
	for rows.Next() {
		var kind, instanceID, class string
		if err := rows.Scan(&kind, &instanceID, &class); err != nil {
			return 0, fmt.Errorf("repair collector instance projections: list acknowledged disabled rows not current: %w", err)
		}
		if collector.BoundedFailureClassForInstance(kind, class, false) != collector.BoundedFailureClassForInstance(kind, class, true) {
			sensitive[instanceKey{kind: kind, instanceID: instanceID}] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("repair collector instance projections: list acknowledged disabled rows not current: %w", err)
	}
	return len(sensitive), nil
}

// ErrCollectorInstanceProjectionBackfillSuppressed reports a backfill that
// left at least one collector_instances row not current because a row-level
// trigger dropped the write. The migration 254 fence does that to a
// public-advisory-owned row for every role that does not own
// scanner_advisory_owned_instances, so the cause is a run by a non-owner
// role. Match it with errors.Is; read the counts with errors.As on
// *CollectorInstanceProjectionBackfillSuppressedError.
var ErrCollectorInstanceProjectionBackfillSuppressed = errors.New(
	"collector instance projection backfill left rows suppressed by the migration 254 public-advisory fence: run it as the owner role of scanner_advisory_owned_instances")

// CollectorInstanceProjectionBackfillSuppressedError carries the counts of the
// backfill pass that ended with suppressed rows.
type CollectorInstanceProjectionBackfillSuppressedError struct {
	Suppressed              int
	NotCurrent              int
	AckedDisabledNotCurrent int
}

// Error returns the fixed refusal text with the suppressed row count.
func (e *CollectorInstanceProjectionBackfillSuppressedError) Error() string {
	return fmt.Sprintf("%s (suppressed_rows=%d)", ErrCollectorInstanceProjectionBackfillSuppressed.Error(), e.Suppressed)
}

// Is matches ErrCollectorInstanceProjectionBackfillSuppressed.
func (e *CollectorInstanceProjectionBackfillSuppressedError) Is(target error) bool {
	return target == ErrCollectorInstanceProjectionBackfillSuppressed
}

// BackfillCollectorInstanceProjections is the owner-role projection backfill
// of #11755, run by bootstrap-data-plane right after the Postgres schema
// applies. It runs the exact sweep the coordinator runs,
// RepairCollectorInstanceProjections, so the projection stays derived by Go's
// pgshared.DeriveCollectorInstanceProjection and no SQL copy of that derivation or of
// the hosted-sensitivity rules exists. The difference is the role: the
// migration 254 fence drops every write to a public-advisory-owned row unless
// CURRENT_USER owns scanner_advisory_owned_instances, which the bootstrap
// role does, so the sweep projects the two legacy classes a contracted
// coordinator never can: an enabled owned instance whose policy is no longer
// declared, and a disabled owned instance a hosted-sensitive acknowledgement
// names.
//
// It logs the pass counts. It fails closed when the pass still suppressed a
// row: that is a run by a non-owner role, and returning nil would leave the
// backlog invisible. The returned counts are the sweep's whatever the error. A
// rerun over current rows is one list read and no write.
func BackfillCollectorInstanceProjections(
	ctx context.Context,
	database db.ExecQueryer,
	logger *slog.Logger,
) (workflow.CollectorInstanceProjectionRepair, error) {
	if database == nil {
		return workflow.CollectorInstanceProjectionRepair{}, errors.New("collector instance projection backfill: database is required")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	result, err := NewWorkflowControlStore(database).RepairCollectorInstanceProjections(ctx)
	if err != nil {
		return result, fmt.Errorf("collector instance projection backfill: %w", err)
	}
	attrs := []any{
		"repaired_rows", result.Repaired,
		"raced_rows", result.Raced,
		"suppressed_rows", result.Suppressed,
		"not_current_rows", result.NotCurrent,
		"acked_disabled_not_current_rows", result.AckedDisabledNotCurrent,
	}
	if result.Suppressed > 0 {
		logger.Error("collector instance projection backfill left rows suppressed by the public-advisory fence; run bootstrap-data-plane as the owner role of scanner_advisory_owned_instances",
			append([]any{telemetry.EventAttr("bootstrap.collector_instance_projection.suppressed")}, attrs...)...)
		return result, &CollectorInstanceProjectionBackfillSuppressedError{
			Suppressed:              result.Suppressed,
			NotCurrent:              result.NotCurrent,
			AckedDisabledNotCurrent: result.AckedDisabledNotCurrent,
		}
	}
	logger.Info("collector instance projection backfill completed",
		append([]any{telemetry.EventAttr("bootstrap.collector_instance_projection.backfilled")}, attrs...)...)
	return result, nil
}
