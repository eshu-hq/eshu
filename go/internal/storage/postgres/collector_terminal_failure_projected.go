// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ErrCollectorInstanceProjectionNotCurrent reports an instance whose
// migration 367 projection does not describe its stored configuration.
var ErrCollectorInstanceProjectionNotCurrent = errors.New("collector instance projection is not current")

// CollectorInstanceProjectionNotCurrentError is the projected store's
// fail-closed refusal for one instance.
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

const projectedTerminalFailureInstanceQuery = `SELECT enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current
FROM collector_instances
WHERE instance_id = $1 AND collector_kind = $2`

const projectedTerminalFailureAckInstancesQuery = `SELECT instance_id, collector_kind, extension_hosted, projection_current
FROM collector_instances
WHERE instance_id = ANY($1::text[])`

// NewProjectedTerminalFailureAckStore returns a store that reads instance
// values from the projection. Not implemented yet.
func NewProjectedTerminalFailureAckStore(database db.ExecQueryer, beginner db.Beginner) *TerminalFailureAckStore {
	store := NewTerminalFailureAckStore(database, beginner)
	store.instances = projectedTerminalFailureInstances{}
	return store
}

type projectedTerminalFailureInstances struct{}

var errProjectedNotImplemented = errors.New("projected terminal failure instance source is not implemented")

func (projectedTerminalFailureInstances) activeInstance(context.Context, db.Queryer, string, string) (ackInstanceValues, bool, error) {
	return ackInstanceValues{}, false, errProjectedNotImplemented
}

func (projectedTerminalFailureInstances) hostedFlags(context.Context, db.Queryer, []TerminalFailureAckRecord, []string) ([]bool, error) {
	return nil, errProjectedNotImplemented
}
