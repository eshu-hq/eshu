// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
)

// Compatibility aliases for the workflow control store, which now lives in
// workflow/control. External callers keep resolving the root names until
// the repoint change moves them to the leaf import; the aliases are types,
// constants, and constructor variables only, never forwarding functions, so
// reachability and the deadcode baseline see the leaf definitions directly.
type (
	// WorkflowControlStore is the workflow control store.
	WorkflowControlStore = control.WorkflowControlStore

	// ClaimSelector selects one claimable work item.
	ClaimSelector = control.ClaimSelector

	// ClaimMutation mutates one claimed work item.
	ClaimMutation = control.ClaimMutation

	// RetiredUnclaimedItem is one retired never-claimed work item.
	RetiredUnclaimedItem = control.RetiredUnclaimedItem

	// CollectorInstanceProjectionBackfillSuppressedError reports a suppressed backfill.
	CollectorInstanceProjectionBackfillSuppressedError = control.CollectorInstanceProjectionBackfillSuppressedError
)

// NewWorkflowControlStore constructs the workflow control store.
var NewWorkflowControlStore = control.NewWorkflowControlStore

// WorkflowControlSchemaSQL returns the workflow control schema DDL.
var WorkflowControlSchemaSQL = control.WorkflowControlSchemaSQL

// WorkflowCoordinatorStateSchemaSQL returns the coordinator state DDL.
var WorkflowCoordinatorStateSchemaSQL = control.WorkflowCoordinatorStateSchemaSQL

// BackfillCollectorInstanceProjections repairs collector projections.
var BackfillCollectorInstanceProjections = control.BackfillCollectorInstanceProjections

// ErrWorkflowClaimRejected reports a rejected workflow claim.
var ErrWorkflowClaimRejected = control.ErrWorkflowClaimRejected

// ErrWorkflowRetireInstanceActive reports retirement of an active instance.
var ErrWorkflowRetireInstanceActive = control.ErrWorkflowRetireInstanceActive

// ErrWorkflowRetireUnknownInstance reports retirement of an unknown instance.
var ErrWorkflowRetireUnknownInstance = control.ErrWorkflowRetireUnknownInstance

// ErrScannerTargetNotAuthorized reports an unauthorized scanner target.
var ErrScannerTargetNotAuthorized = control.ErrScannerTargetNotAuthorized

// ErrScannerDiscoveryCursorAdvanced reports an advanced discovery cursor.
var ErrScannerDiscoveryCursorAdvanced = control.ErrScannerDiscoveryCursorAdvanced

// ErrPublicAdvisoryClaimNotCurrent reports a stale advisory claim.
var ErrPublicAdvisoryClaimNotCurrent = control.ErrPublicAdvisoryClaimNotCurrent

// ErrCollectorInstanceProjectionBackfillSuppressed reports a suppressed backfill.
var ErrCollectorInstanceProjectionBackfillSuppressed = control.ErrCollectorInstanceProjectionBackfillSuppressed

const (
	// DefaultWorkflowClaimLeaseTTL is the default workflow claim lease TTL.
	DefaultWorkflowClaimLeaseTTL = control.DefaultWorkflowClaimLeaseTTL

	// DefaultWorkflowClaimHeartbeatInterval is the default workflow claim heartbeat interval.
	DefaultWorkflowClaimHeartbeatInterval = control.DefaultWorkflowClaimHeartbeatInterval

	// DefaultWorkflowExpiredClaimRequeueDelay is the default expired claim requeue delay.
	DefaultWorkflowExpiredClaimRequeueDelay = control.DefaultWorkflowExpiredClaimRequeueDelay

	// DefaultQuotaFloorGrantsPerHour is the default quota floor grants per hour.
	DefaultQuotaFloorGrantsPerHour = control.DefaultQuotaFloorGrantsPerHour
)
