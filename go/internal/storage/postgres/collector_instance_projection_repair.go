// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"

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
// 2 in terminal-failure-acknowledgement.md). A disabled or deactivated row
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
	configuration canonicalCollectorConfiguration
}

// RepairCollectorInstanceProjections repairs the extension_hosted and scan
// interval projection of every collector_instances row that is not current:
// rows another writer inserted or whose configuration it changed without the
// projection, such as an older coordinator binary. Each row is one autocommit
// compare-and-set, so the sweep holds one row lock at a time and needs no lock
// order. It records one pass on the repair instruments and returns the counts.
// A pass the caller's shutdown interrupts records outcome canceled, not error.
// An enabled live row that still is not current stays refused by the
// satellite reader.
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
		int64(result.Repaired), int64(result.Raced), int64(result.Suppressed), int64(result.NotCurrent))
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
		if err := rows.Scan(&row.instanceID, &row.configuration.text, &row.configuration.scanInterval); err != nil {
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
	projection := deriveCollectorInstanceProjection(row.configuration.text, row.configuration.scanInterval)
	digest := collectorInstanceConfigurationSHA256(row.configuration.text)
	res, err := s.database.ExecContext(ctx, repairCollectorInstanceProjectionQuery,
		row.instanceID,
		projection.extensionHosted,
		projection.scanIntervalNanoseconds(),
		CollectorInstanceProjectionVersion,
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
