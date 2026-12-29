// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"

	factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
)

// CompletionChangedSignal is the result sub-signal that carries a ci_cd pass's
// changed verdict to the queue acknowledgement.
const CompletionChangedSignal = "cicd_completion_changed"

// PayloadKeyCompletionOwed is the work-item payload key of the durable
// completion-owed marker.
const PayloadKeyCompletionOwed = "cicd_completion_owed"

// PayloadKeyCompletionOwedAttempt records the UTC claim timestamp of the
// earliest unacknowledged pass that set PayloadKeyCompletionOwed.
const PayloadKeyCompletionOwedAttempt = "cicd_completion_owed_attempt"

// CompletionOwedRecorder marks the calling pass's own work item as owing a
// completion event, inside the writer's transaction.
type CompletionOwedRecorder interface {
	RecordCompletionOwed(ctx context.Context, exec factwrite.Execer) error
}

// ShouldEmitCompletion reports whether an acknowledged ci_cd result earns a
// completion event based on its superseded status and result sub-signals.
func ShouldEmitCompletion(superseded bool, subSignals map[string]float64) bool {
	if superseded {
		return false
	}
	changed, ok := subSignals[CompletionChangedSignal]
	if !ok {
		return true
	}
	return changed > 0
}
