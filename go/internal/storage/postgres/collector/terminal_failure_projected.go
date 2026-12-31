// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ErrCollectorInstanceProjectionNotCurrent reports an instance whose
// migration 367 projection does not describe its stored configuration, so
// the projected store cannot say how wide its window is or whether it is
// extension-hosted. Match it with errors.Is; read the instance with
// errors.As on *CollectorInstanceProjectionNotCurrentError.
var ErrCollectorInstanceProjectionNotCurrent = errors.New("collector instance projection is not current")

// CollectorInstanceProjectionNotCurrentError is the projected store's
// fail-closed refusal for one instance. Its text is fixed and quotes no row
// value; the fields name the refused instance for the caller's span or log.
type CollectorInstanceProjectionNotCurrentError struct {
	CollectorKind string
	InstanceID    string
}

// Error returns the fixed refusal text.
func (e *CollectorInstanceProjectionNotCurrentError) Error() string {
	return ErrCollectorInstanceProjectionNotCurrent.Error()
}

// Is matches ErrCollectorInstanceProjectionNotCurrent.
func (e *CollectorInstanceProjectionNotCurrentError) Is(target error) bool {
	return target == ErrCollectorInstanceProjectionNotCurrent
}

// projectedTerminalFailureInstanceQuery is the reference instance read of
// terminal-failure-acknowledgement.md, byte for byte: one primary-key lookup
// of the projection columns, never configuration.
const projectedTerminalFailureInstanceQuery = `SELECT enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current
FROM collector_instances
WHERE instance_id = $1 AND collector_kind = $2`

// projectedTerminalFailureAckInstancesQuery reads the instances of the
// hosted-sensitive acknowledgements by primary key, the satellite #321 read.
const projectedTerminalFailureAckInstancesQuery = `SELECT instance_id, collector_kind, extension_hosted, projection_current
FROM collector_instances
WHERE instance_id = ANY($1::text[])`

// NewProjectedTerminalFailureAckStore returns a TerminalFailureAckStore that
// takes each instance's window and hosted flag from the migration 367
// projection (extension_hosted, scan_interval_ns, projection_current)
// instead of collector_instances.configuration, which can hold secret
// material. Its role needs no grant on configuration. Every other statement,
// the acknowledgement transaction included, is core's own.
//
// An enabled, live instance whose projection is not current fails closed
// with CollectorInstanceProjectionNotCurrentError; it never falls back to a
// default interval or flag. A nil beginner gives a read-only store whose
// Acknowledge refuses.
func NewProjectedTerminalFailureAckStore(database db.ExecQueryer, beginner db.Beginner) *TerminalFailureAckStore {
	store := NewTerminalFailureAckStore(database, beginner)
	store.instances = projectedTerminalFailureInstances{}
	return store
}

// projectedTerminalFailureInstances is the terminalFailureInstanceSource of
// NewProjectedTerminalFailureAckStore.
type projectedTerminalFailureInstances struct{}

// activeInstance reads one instance by primary key. No row, a disabled row,
// or a deactivated row is not found. An enabled, live row whose
// projection_current is not TRUE, or whose extension_hosted is NULL, is the
// typed refusal. A NULL scan_interval_ns is a zero interval, as core derives
// an unset or unreadable scan_interval.
func (projectedTerminalFailureInstances) activeInstance(ctx context.Context, queryer db.Queryer, kind, instanceID string) (ackInstanceValues, bool, error) {
	rows, err := queryer.QueryContext(ctx, projectedTerminalFailureInstanceQuery, instanceID, kind)
	if err != nil {
		return ackInstanceValues{}, false, fmt.Errorf("read projected collector instance: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ackInstanceValues{}, false, fmt.Errorf("read projected collector instance: %w", err)
		}
		return ackInstanceValues{}, false, nil
	}
	var (
		enabled       bool
		deactivatedAt sql.NullTime
		hosted        sql.NullBool
		intervalNS    sql.NullInt64
		current       sql.NullBool
	)
	if err := rows.Scan(&enabled, &deactivatedAt, &hosted, &intervalNS, &current); err != nil {
		return ackInstanceValues{}, false, fmt.Errorf("read projected collector instance: %w", err)
	}
	if err := rows.Err(); err != nil {
		return ackInstanceValues{}, false, fmt.Errorf("read projected collector instance: %w", err)
	}
	if !enabled || deactivatedAt.Valid {
		return ackInstanceValues{}, false, nil
	}
	if !current.Valid || !current.Bool || !hosted.Valid {
		return ackInstanceValues{}, false, &CollectorInstanceProjectionNotCurrentError{CollectorKind: kind, InstanceID: instanceID}
	}
	return ackInstanceValues{scanInterval: time.Duration(intervalNS.Int64), extensionHosted: hosted.Bool}, true, nil
}

// projectedAckInstance is one row of projectedTerminalFailureAckInstancesQuery.
type projectedAckInstance struct {
	kind    string
	hosted  sql.NullBool
	current sql.NullBool
}

// hostedFlags follows the satellite #321 rule. Only a hosted-sensitive record
// (its plain and hosted bounded classes differ) needs its instance, and only
// then does the read run, over the sorted distinct instance ids of those
// records. Keyed on the stored (collector_kind, instance_id) as core's map
// is: no row, or a row of another kind, bounds plain; a current row with a
// non-NULL flag bounds by that flag whatever its enabled or deactivated
// state, because core reads every instance row; any other row fails the
// whole read with the typed refusal, never a default flag or a dropped
// record.
func (projectedTerminalFailureInstances) hostedFlags(ctx context.Context, queryer db.Queryer, records []TerminalFailureAckRecord, rawClasses []string) ([]bool, error) {
	flags := make([]bool, len(records))
	var sensitive []int
	for i := range records {
		if collector.BoundedFailureClassForInstance(records[i].CollectorKind, rawClasses[i], false) !=
			collector.BoundedFailureClassForInstance(records[i].CollectorKind, rawClasses[i], true) {
			sensitive = append(sensitive, i)
		}
	}
	if len(sensitive) == 0 {
		return flags, nil
	}
	ids := make([]string, 0, len(sensitive))
	for _, i := range sensitive {
		ids = append(ids, records[i].InstanceID)
	}
	slices.Sort(ids)
	instances, err := readProjectedAckInstances(ctx, queryer, slices.Compact(ids))
	if err != nil {
		return nil, err
	}
	for _, i := range sensitive {
		instance, ok := instances[records[i].InstanceID]
		if !ok || instance.kind != records[i].CollectorKind {
			continue
		}
		if !instance.current.Valid || !instance.current.Bool || !instance.hosted.Valid {
			return nil, &CollectorInstanceProjectionNotCurrentError{CollectorKind: records[i].CollectorKind, InstanceID: records[i].InstanceID}
		}
		flags[i] = instance.hosted.Bool
	}
	return flags, nil
}

// readProjectedAckInstances runs the acks instance read and drains it, keyed
// by instance_id (the primary key, so at most one row each).
func readProjectedAckInstances(ctx context.Context, queryer db.Queryer, ids []string) (map[string]projectedAckInstance, error) {
	rows, err := queryer.QueryContext(ctx, projectedTerminalFailureAckInstancesQuery, ids)
	if err != nil {
		return nil, fmt.Errorf("read projected acknowledged collector instances: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]projectedAckInstance, len(ids))
	for rows.Next() {
		var id string
		var instance projectedAckInstance
		if err := rows.Scan(&id, &instance.kind, &instance.hosted, &instance.current); err != nil {
			return nil, fmt.Errorf("read projected acknowledged collector instances: %w", err)
		}
		out[id] = instance
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read projected acknowledged collector instances: %w", err)
	}
	return out, nil
}
