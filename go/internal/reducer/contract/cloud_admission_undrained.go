// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"context"
	"errors"
)

// ErrCloudAdmissionUndrained is the sentinel the #6887 cloud-resource
// live-check wraps when some scope's active generation still has a
// nonterminal cloud_inventory_admission work item. reducer_cloud_resource_identity
// is reducer output written by that separate, unfenced work item, so until it
// drains the scope has no admission rows for its active generation and every
// uid it still holds would read dead to another scope's retract. The check
// refuses to prove death instead. The storage layer wraps this sentinel with
// the scopes it found; the reducer handler classifies it as a non-counting
// readiness miss (CloudAdmissionNotReadyFailureClass) so the durable queue
// retries the intent without eroding its attempt budget. It lives in this
// package because storage/postgres raises it and internal/reducer inspects
// it, and neither may import the other.
var ErrCloudAdmissionUndrained = errors.New("cloud inventory admission not drained for an active generation")

// CloudResourceNodeRetracter deletes globally-dead CloudResource node uids
// under the owner-ledger gate (graphowner.CloudResourceRetracter in
// production). Implementations MUST be idempotent by uid — handlers call it on
// every attempt including retries and replays — and MUST only delete uids the
// global live-check proved dead in every scope, never a per-scope subset. A
// nil retracter skips the retract.
type CloudResourceNodeRetracter interface {
	RetractDeadCloudResourceNodes(ctx context.Context, uids []string, evidenceSource string) (retracted int, err error)
}

// CloudAdmissionNotReadyFailureClass identifies an in-handler readiness-gate
// miss on the #6887 cloud-resource retract: the live-check found an
// active-generation cloud_inventory_admission work item still nonterminal
// (see ErrCloudAdmissionUndrained) and refused to prove death, so the whole
// materialization intent defers.
const CloudAdmissionNotReadyFailureClass = "cloud_admission_not_ready"

type cloudAdmissionNotReadyError struct {
	cause error
}

func (e cloudAdmissionNotReadyError) Error() string { return e.cause.Error() }

func (e cloudAdmissionNotReadyError) Unwrap() error { return e.cause }

func (cloudAdmissionNotReadyError) Retryable() bool { return true }

func (cloudAdmissionNotReadyError) FailureClass() string {
	return CloudAdmissionNotReadyFailureClass
}

// ClassifyCloudRetractError maps a retract failure to the queue's readiness
// vocabulary: an error wrapping ErrCloudAdmissionUndrained becomes a Retryable,
// non-counting readiness error that still unwraps to the sentinel; any other
// error is returned unchanged.
func ClassifyCloudRetractError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCloudAdmissionUndrained) {
		return cloudAdmissionNotReadyError{cause: err}
	}
	return err
}
