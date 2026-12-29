// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

var (
	defaultExecutionClaimRejected atomic.Pointer[error]
	fallbackExecutionClaimErr     = errors.New("reducer execution claim rejected")
)

// RegisterExecutionClaimRejected registers the canonical
// ErrExecutionClaimRejected sentinel unwrapped by BatchAckSupersededError.
func RegisterExecutionClaimRejected(err error) {
	if err == nil {
		return
	}
	defaultExecutionClaimRejected.Store(&err)
}

func executionClaimRejectedErr() error {
	if ptr := defaultExecutionClaimRejected.Load(); ptr != nil && *ptr != nil {
		return *ptr
	}
	return fallbackExecutionClaimErr
}

// IntentClaimInspector extracts identity fields from a reducer intent type I
// so BatchAckSupersededError can format and match dropped claims without
// importing go/internal/reducer/contract.
type IntentClaimInspector[I any] struct {
	IntentID   func(I) string
	ClaimEpoch func(I) int64
	ClaimedAt  func(I) *time.Time
}

var defaultInspector atomic.Value

// RegisterIntentClaimInspector registers the claim inspector for intent type I.
func RegisterIntentClaimInspector[I any](inspector IntentClaimInspector[I]) {
	defaultInspector.Store(inspector)
}

// BatchAckSupersededError reports a batch ACK in which the queue dropped one
// or more superseded claims without attempting an UPDATE.
type BatchAckSupersededError[I any] struct {
	Superseded    []I
	KeptCommitted bool
}

// Error names the superseded work items.
func (e *BatchAckSupersededError[I]) Error() string {
	ids := make([]string, 0, len(e.Superseded))
	inspector, hasInspector := defaultInspector.Load().(IntentClaimInspector[I])
	for _, intent := range e.Superseded {
		if hasInspector && inspector.IntentID != nil {
			ids = append(ids, inspector.IntentID(intent))
		} else {
			ids = append(ids, fmt.Sprint(intent))
		}
	}
	return fmt.Sprintf(
		"batch ack superseded claims [%s]: %v",
		strings.Join(ids, ", "),
		executionClaimRejectedErr(),
	)
}

// Unwrap exposes the canonical ErrExecutionClaimRejected sentinel.
func (e *BatchAckSupersededError[I]) Unwrap() error {
	return executionClaimRejectedErr()
}

// Supersedes reports whether intent is one of the dropped claims.
func (e *BatchAckSupersededError[I]) Supersedes(intent I) bool {
	inspector, hasInspector := defaultInspector.Load().(IntentClaimInspector[I])
	if !hasInspector || inspector.IntentID == nil || inspector.ClaimEpoch == nil || inspector.ClaimedAt == nil {
		return false
	}
	wantID := inspector.IntentID(intent)
	wantEpoch := inspector.ClaimEpoch(intent)
	wantAt := inspector.ClaimedAt(intent)
	for _, dropped := range e.Superseded {
		if inspector.IntentID(dropped) == wantID &&
			inspector.ClaimEpoch(dropped) == wantEpoch &&
			sameBatchAckClaimedAt(inspector.ClaimedAt(dropped), wantAt) {
			return true
		}
	}
	return false
}

func sameBatchAckClaimedAt(left, right *time.Time) bool {
	switch {
	case left == nil && right == nil:
		return true
	case left == nil || right == nil:
		return false
	default:
		return left.Equal(*right)
	}
}
