// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"errors"

	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/collector"
)

// RepositoryCollectionError marks a failure that belongs to one repository's
// satellite run: a terminal result, a protocol failure after the stream began,
// or a non-zero exit after streaming started. It opts into
// collector.QuarantinableError so Service.Run dead-letters the generation and
// moves on instead of stopping every other repository.
//
// It is never produced for spawn or readiness failures, context
// cancellation, ErrMissingDeltaIncremental, or any database or commit
// infrastructure error. Class is one of the closed collector.Quarantine*
// values, so it is safe as a metric label.
type RepositoryCollectionError struct {
	// Class is the bounded collector.Quarantine* failure class.
	Class string
	// Err is the underlying failure, including sanitized stderr.
	Err error
}

// Error returns the underlying message unchanged.
func (e *RepositoryCollectionError) Error() string { return e.Err.Error() }

// Unwrap exposes the underlying failure to errors.Is and errors.As.
func (e *RepositoryCollectionError) Unwrap() error { return e.Err }

// Quarantine satisfies collector.QuarantinableError.
func (*RepositoryCollectionError) Quarantine() bool { return true }

// QuarantineFailureClass satisfies collector.QuarantineClassifier.
func (e *RepositoryCollectionError) QuarantineFailureClass() string { return e.Class }

// midStreamQuarantineClass maps a read-loop error to a quarantine class, or ""
// when the failure must stay fatal: no frame was read yet, the host canceled
// the run, or the error is not one of the closed protocol failures.
func midStreamQuarantineClass(readErr error, out runOutcome) string {
	if !out.framesRead || out.ctxErr != nil ||
		errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) ||
		errors.Is(readErr, stream.ErrCanceled) || errors.Is(readErr, ErrMissingDeltaIncremental) {
		return ""
	}
	switch {
	case errors.Is(readErr, stream.ErrMissingTerminal):
		return collector.QuarantineClassMissingTerminal
	case errors.Is(readErr, stream.ErrFrameTooLarge):
		return collector.QuarantineClassFrameTooLarge
	case errors.Is(readErr, stream.ErrInvalidFrame):
		return collector.QuarantineClassInvalidFrame
	default:
		return ""
	}
}
