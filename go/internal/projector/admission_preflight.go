// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"time"
)

// AdmissionPrechecker checks whether global reducer admission can accept new
// work before the projector starts a heartbeat or loads a generation's facts
// (#11435). Implementations perform one non-parking verdict read per attempt
// and fail open on depth-read errors so a signal outage never stalls
// projection. A non-nil error causes processWork to fail the claim fast
// through WorkSink.Fail without calling LoadProjectionFacts.
type AdmissionPrechecker interface {
	CheckAdmission(ctx context.Context) error
}

// preflightAdmission consults AdmissionPrechecker once after
// releaseIfSourcePaced and before startHeartbeat, acquireLargeGenSem, and
// LoadProjectionFacts (#11435). On a deferred verdict it fails fast through
// failWork so the retryable admission cause refunds the projection attempt
// budget without reading a multi-GB generation from page one. Shutdown
// cancellation stops without failing the item. handled reports that
// processWork must stop.
func (s Service) preflightAdmission(
	ctx context.Context,
	work ScopeGenerationWork,
	start time.Time,
	workerID int,
) (handled bool, err error) {
	if s.AdmissionPrechecker == nil {
		return false, nil
	}
	cause := s.AdmissionPrechecker.CheckAdmission(ctx)
	if cause == nil {
		return false, nil
	}
	if projectorShutdownCanceled(ctx, cause) {
		s.recordProjectionShutdownCanceled(ctx, work, start, 0, cause, workerID)
		return true, nil
	}
	return true, s.failWork(ctx, work, start, 0, cause, workerID)
}
