// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reduceradmission

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
)

// ProjectorAdmissionPrechecker is the pre-load global admission consult
// surface the projector service takes (projector.AdmissionPrechecker has the
// identical method set, #11435). AdmissionPrecheckerFromWriter returns it as
// an interface so a disabled global gate is an untyped nil.
type ProjectorAdmissionPrechecker interface {
	CheckAdmission(ctx context.Context) error
}

// AdmissionPrecheckerFromWriter exposes the shared global admission pre-check
// backed by writer's admissionDepthHolder and graph-write-pressure hysteresis
// state (#11435). When writer is unwrapped or its global database-protection
// marks are unset (including a standalone projector running only the
// per-source backpressure leg), it returns an untyped nil.
func AdmissionPrecheckerFromWriter(writer runtime.ReducerIntentWriter) ProjectorAdmissionPrechecker {
	if w, ok := writer.(reducerAdmissionWriter); ok && w.config.enabled() {
		return w
	}
	return nil
}

// CheckAdmission performs one non-parking global admission verdict check
// before the projector loads generation facts (#11435). It reuses the exact
// same admissionDecision (graph-write-pressure before total-depth high-water),
// shared admissionDepthHolder, and hysteresis state as Enqueue.
//
// Depth-read errors fail open when ctx is still active so an unavailable queue
// depth signal never stalls projection. A deferred verdict advances the shared
// holder backoff, records the deferral counter and structured log, and returns
// a retryable admission-timeout error (unwrapping to ErrReducerAdmissionTimeout
// with IsAdmissionTimeout() == true and FailureClass() == "admission_timeout")
// without sleeping or parking the worker.
func (w reducerAdmissionWriter) CheckAdmission(ctx context.Context) error {
	if !w.config.enabled() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("reducer admission pre-check: %w", err)
	}
	if w.depthReader == nil {
		return nil
	}
	verdict, err := w.admissionDecision(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("reducer admission pre-check: %w", ctxErr)
		}
		if w.logger != nil {
			w.logger.WarnContext(ctx,
				"reducer admission pre-check depth read failed; failing open",
				slog.String("error", err.Error()),
			)
		}
		return nil
	}
	if verdict.reason == "" {
		if w.holder != nil {
			w.holder.admitted(ctx)
		}
		return nil
	}
	if w.holder != nil {
		_ = w.holder.deferred(ctx, verdict.seq, verdict.readAt)
	}
	w.recordDeferral(ctx, verdict.reason, verdict.failureClass, "", verdict.depth, 0)
	return reducerAdmissionTimeoutError{
		preflight: true,
		maxWait:   w.config.MaxWait,
		reason:    verdict.reason,
		depth:     verdict.depth,
	}
}
