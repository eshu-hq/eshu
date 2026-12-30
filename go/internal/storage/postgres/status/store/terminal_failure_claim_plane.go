// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// terminalFailureAcknowledgementsQuery loads every acknowledgement of the
// eligible instances bound as ($1 kinds, $2 instance ids); the cover rule
// itself runs in Go over the claim-plane failures (#13558).
const (
	terminalFailureAcknowledgementsQuery = `
SELECT collector_kind, collector_instance_id, scope_id,
       COALESCE(failure_class, ''), failure_at, acknowledged_at
FROM collector_terminal_failure_acknowledgements
WHERE (collector_kind, collector_instance_id) IN (
    SELECT * FROM unnest($1::text[], $2::text[])
)
ORDER BY collector_kind ASC, collector_instance_id ASC, scope_id ASC, acknowledged_at ASC
`
)

// terminalFailureAcknowledgement is one core-owned acknowledgement row.
type terminalFailureAcknowledgement struct {
	collectorKind  string
	instanceID     string
	scopeID        string
	failureClass   string
	failureAt      time.Time
	acknowledgedAt time.Time
}

// covers applies the workflowTerminalFailureAckCovers rule in Go: same
// target, and either the failure is not newer than the acknowledged one,
// or it repeats the acknowledged class with no completion (recovery)
// after the acknowledged failure.
func (k terminalFailureAcknowledgement) covers(f workflowv1.UnresolvedTerminalFailure) bool {
	if k.collectorKind != string(f.CollectorKind) || k.instanceID != f.InstanceID || k.scopeID != f.ScopeID {
		return false
	}
	if !f.ObservedAt.After(k.failureAt) {
		return true
	}
	return f.FailureClass == k.failureClass &&
		(f.PriorCompletedAt.IsZero() || !f.PriorCompletedAt.After(k.failureAt))
}

// claimPlaneTerminalFailures reproduces workflowCollectorTerminalFailuresQuery
// over the wire failures: per enabled, non-deactivated instance, the newest
// uncovered and the newest covered failure inside that instance's window.
func claimPlaneTerminalFailures(
	ctx context.Context,
	queryer db.Queryer,
	instances []collector.InstanceSummary,
	wire []workflowv1.UnresolvedTerminalFailure,
	asOf time.Time,
) ([]collector.TerminalFailure, error) {
	eligible := map[string]collector.InstanceSummary{}
	for _, in := range instances {
		if in.Enabled && in.DeactivatedAt.IsZero() {
			eligible[in.CollectorKind+"\x00"+in.InstanceID] = in
		}
	}
	candidates := map[string][]workflowv1.UnresolvedTerminalFailure{}
	for _, f := range wire {
		key := string(f.CollectorKind) + "\x00" + f.InstanceID
		in, ok := eligible[key]
		if !ok || f.ObservedAt.Before(TerminalFailureCutoff(asOf, in.ScanInterval)) {
			continue
		}
		candidates[key] = append(candidates[key], f)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	acks, err := readTerminalFailureAcknowledgements(ctx, queryer, instances)
	if err != nil {
		return nil, err
	}
	var failures []collector.TerminalFailure
	for _, group := range candidates {
		slices.SortFunc(group, func(a, b workflowv1.UnresolvedTerminalFailure) int {
			if c := b.ObservedAt.Compare(a.ObservedAt); c != 0 {
				return c
			}
			return strings.Compare(a.WorkItemID, b.WorkItemID)
		})
		var uncovered, covered *collector.TerminalFailure
		for _, f := range group {
			failure := collector.TerminalFailure{
				CollectorKind: string(f.CollectorKind), InstanceID: f.InstanceID, ScopeID: f.ScopeID,
				WorkItemID: f.WorkItemID, FailureClass: f.FailureClass, FailureOperation: f.FailureOperation,
				ObservedAt: f.ObservedAt.UTC(),
			}
			ack, ok := coveringAcknowledgement(acks, f)
			switch {
			case ok && covered == nil:
				failure.Acknowledged = true
				failure.AcknowledgedAt = ack.acknowledgedAt.UTC()
				covered = &failure
			case !ok && uncovered == nil:
				uncovered = &failure
			}
			if uncovered != nil && covered != nil {
				break
			}
		}
		if uncovered != nil {
			failures = append(failures, *uncovered)
		}
		if covered != nil {
			failures = append(failures, *covered)
		}
	}
	slices.SortFunc(failures, func(a, b collector.TerminalFailure) int {
		if c := strings.Compare(a.CollectorKind, b.CollectorKind); c != 0 {
			return c
		}
		if c := strings.Compare(a.InstanceID, b.InstanceID); c != 0 {
			return c
		}
		return boolCompare(a.Acknowledged, b.Acknowledged)
	})
	return failures, nil
}

// boolCompare orders false before true.
func boolCompare(a, b bool) int {
	if a == b {
		return 0
	}
	if !a {
		return -1
	}
	return 1
}

// coveringAcknowledgement returns the first acknowledgement covering f.
func coveringAcknowledgement(acks []terminalFailureAcknowledgement, f workflowv1.UnresolvedTerminalFailure) (terminalFailureAcknowledgement, bool) {
	for _, k := range acks {
		if k.covers(f) {
			return k, true
		}
	}
	return terminalFailureAcknowledgement{}, false
}

// readTerminalFailureAcknowledgements loads the acknowledgements for the
// eligible instances; no statement runs when none is eligible, mirroring
// readWorkflowCollectorTerminalFailures.
func readTerminalFailureAcknowledgements(
	ctx context.Context, queryer db.Queryer, instances []collector.InstanceSummary,
) ([]terminalFailureAcknowledgement, error) {
	kinds := make([]string, 0, len(instances))
	ids := make([]string, 0, len(instances))
	for _, in := range instances {
		if !in.Enabled || !in.DeactivatedAt.IsZero() {
			continue
		}
		kinds = append(kinds, in.CollectorKind)
		ids = append(ids, in.InstanceID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := queryer.QueryContext(ctx, terminalFailureAcknowledgementsQuery, kinds, ids)
	if err != nil {
		return nil, fmt.Errorf("read collector terminal failure acknowledgements: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var acks []terminalFailureAcknowledgement
	for rows.Next() {
		var k terminalFailureAcknowledgement
		if err := rows.Scan(&k.collectorKind, &k.instanceID, &k.scopeID, &k.failureClass, &k.failureAt, &k.acknowledgedAt); err != nil {
			return nil, fmt.Errorf("read collector terminal failure acknowledgements: %w", err)
		}
		k.failureAt = k.failureAt.UTC()
		k.acknowledgedAt = k.acknowledgedAt.UTC()
		acks = append(acks, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read collector terminal failure acknowledgements: %w", err)
	}
	return acks, nil
}
