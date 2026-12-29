// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// ScopeGenerationWork captures one claimed scope generation for projection.
type ScopeGenerationWork struct {
	Scope                 scope.IngestionScope
	Generation            scope.ScopeGeneration
	WorkItemID            string
	AttemptCount          int
	AdmissionWaitAttempts int
	SourcePacedWaits      int
	ReplayAttemptBaseline int
}

// ProjectorWorkSource claims queued scope generations for projection.
type ProjectorWorkSource interface {
	Claim(context.Context) (ScopeGenerationWork, bool, error)
}

// ProjectionWriteMarker records that a claimed generation is about to write
// the canonical graph and content store.
type ProjectionWriteMarker interface {
	MarkProjectionWriteStarted(context.Context, ScopeGenerationWork) error
}

// ErrGenerationFetchTimeout fails a projector generation-fact load when a
// bounded fact page dies to a statement timeout or a context deadline.
var ErrGenerationFetchTimeout = errors.New("projector generation fact fetch timed out")

type generationFetchTimeoutError struct{ cause error }

// NewGenerationFetchTimeoutError wraps a statement-timeout or deadline cause
// so the fetch failure stays retryable while keeping the cause detectable.
func NewGenerationFetchTimeoutError(cause error) error {
	return generationFetchTimeoutError{cause: cause}
}

func (e generationFetchTimeoutError) Error() string {
	if e.cause == nil {
		return ErrGenerationFetchTimeout.Error()
	}
	return ErrGenerationFetchTimeout.Error() + ": " + e.cause.Error()
}

func (e generationFetchTimeoutError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrGenerationFetchTimeout}
	}
	return []error{ErrGenerationFetchTimeout, e.cause}
}

func (generationFetchTimeoutError) Retryable() bool { return true }
