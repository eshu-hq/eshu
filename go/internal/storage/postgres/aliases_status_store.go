// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// Compatibility aliases for the status store cluster, which now lives in
// status/store. External callers keep resolving the root names until the
// repoint change moves them to the leaf import; the aliases are types,
// constants, and constructor variables only, never forwarding functions, so
// reachability and the deadcode baseline see the leaf definitions directly.
type (
	// SQLQueryer adapts a *sql.DB into the status query surface.
	SQLQueryer = statusstore.SQLQueryer

	// StatusStore reads live operator status aggregates.
	StatusStore = statusstore.StatusStore

	// LiveActivityStore reads the bounded live-activity read model.
	LiveActivityStore = statusstore.LiveActivityStore

	// StatusSummaryReader is the process-wide stored-summary reader.
	StatusSummaryReader = statusstore.StatusSummaryReader

	// CoordinatorStatusClient reads coordinator status from the workflow claim plane.
	CoordinatorStatusClient = statusstore.CoordinatorStatusClient
)

// NewStatusStore constructs a read-only status store.
var NewStatusStore = statusstore.NewStatusStore

// NewInstrumentedStatusStore constructs an instrumented status store.
var NewInstrumentedStatusStore = statusstore.NewInstrumentedStatusStore

// NewInstrumentedStatusStoreFromEnv constructs an instrumented status store from getenv.
var NewInstrumentedStatusStoreFromEnv = statusstore.NewInstrumentedStatusStoreFromEnv

// NewLiveActivityStore constructs a live-activity store.
var NewLiveActivityStore = statusstore.NewLiveActivityStore

// NewInstrumentedLiveActivityStore constructs an instrumented live-activity store.
var NewInstrumentedLiveActivityStore = statusstore.NewInstrumentedLiveActivityStore

// NewStatusSummaryReader builds the stored-summary reader from the environment.
var NewStatusSummaryReader = statusstore.NewStatusSummaryReader

// NewStatusSummaryReaderWithConfig builds the stored-summary reader from explicit settings.
var NewStatusSummaryReaderWithConfig = statusstore.NewStatusSummaryReaderWithConfig

// ActiveWorkSummarySourceSHA256 returns the active-work summary source digest.
var ActiveWorkSummarySourceSHA256 = statusstore.ActiveWorkSummarySourceSHA256

// ReadActiveWorkSummaryEntries reads the stored active-work summary entries.
var ReadActiveWorkSummaryEntries = statusstore.ReadActiveWorkSummaryEntries

// CoordinatorSummarySourceSHA256 returns the coordinator summary source digest.
var CoordinatorSummarySourceSHA256 = statusstore.CoordinatorSummarySourceSHA256

// ReadCoordinatorSummaryEntries reads the stored coordinator summary entries.
var ReadCoordinatorSummaryEntries = statusstore.ReadCoordinatorSummaryEntries

// ReadCoordinatorSummaryEntriesWithConfig reads coordinator entries with backpressure settings.
var ReadCoordinatorSummaryEntriesWithConfig = statusstore.ReadCoordinatorSummaryEntriesWithConfig

// ReadCoordinatorSummaryEntriesWithClient reads coordinator entries from the workflow claim plane when client is non-nil.
var ReadCoordinatorSummaryEntriesWithClient = statusstore.ReadCoordinatorSummaryEntriesWithClient

const (
	// AWSWarningFactKind is the AWS warning fact kind.
	AWSWarningFactKind = statusstore.AWSWarningFactKind

	// LiveActivityDefaultLimit is the default live-activity page limit.
	LiveActivityDefaultLimit = statusstore.LiveActivityDefaultLimit

	// LiveActivityMaxLimit is the maximum live-activity page limit.
	LiveActivityMaxLimit = statusstore.LiveActivityMaxLimit
)

// Unexported bindings for root files that still compose the leaf's shared
// terminal-failure fragments (collector terminal-failure acknowledgement and
// list reads) and the coordinator instance list. These bind the leaf's
// exported definitions directly; no SQL is copied.
const (
	workflowTerminalFailureResolvedBy = statusstore.WorkflowTerminalFailureResolvedBy
	workflowTerminalFailureAckCovers  = statusstore.WorkflowTerminalFailureAckCovers
)

var (
	terminalFailureCutoff             = statusstore.TerminalFailureCutoff
	listCoordinatorCollectorInstances = statusstore.ListCoordinatorCollectorInstances
)
