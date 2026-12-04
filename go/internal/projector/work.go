// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import "github.com/eshu-hq/eshu/go/internal/scope"

// ScopeGenerationWork captures one claimed scope generation for projection.
type ScopeGenerationWork struct {
	Scope      scope.IngestionScope
	Generation scope.ScopeGeneration
	// WorkItemID is the queue row this claim holds. A scope generation can
	// have more than one projector row (the canonical row and a refinalize_
	// sibling), so Heartbeat, Ack, Fail and the write marker fence on this id
	// together with AttemptCount (#11185). Claim sets it; it is never empty
	// for a claimed item.
	WorkItemID string
	// AttemptCount is the durable number of claims already consumed for this
	// work item. It increments on every claim and no writer lowers it, so with
	// WorkItemID it is the claim fence under the shared lease owner every
	// projector worker in a process uses (#11185).
	AttemptCount int
	// AdmissionWaitAttempts is the durable number of those claims that
	// ended in a backpressure admission-timeout wait (reducer queue above
	// the admission marks) rather than a genuine projection failure.
	// Fail refunds admission waits from the projection attempt budget:
	// the projection budget is measured as AttemptCount minus
	// AdmissionWaitAttempts, while admission-timeout failures retry
	// against their own finite admission budget (#10671).
	AdmissionWaitAttempts int
	// SourcePacedWaits counts claims released by per-source backpressure
	// (#10882); Fail refunds them like admission waits and they never dead-letter.
	SourcePacedWaits int
	// ReplayAttemptBaseline is the AttemptCount the row had when an operator
	// replay (#11182), or a reconcile re-open or refinalize re-enqueue of a
	// finished row (#11185), last moved it back to pending, or 0 when none
	// has. Fail subtracts it from the projection budget and the backoff input
	// so the row gets a new row's retries while AttemptCount stays the claim
	// fence. Each of those writers also resets AdmissionWaitAttempts and
	// SourcePacedWaits.
	ReplayAttemptBaseline int
}
