// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

// Typed failure classes. Every host error wraps exactly one of these with %w so
// retry and dead-letter classification downstream never parses error text.
var (
	// ErrConfig marks an invalid host, runner, or manifest configuration.
	ErrConfig = errors.New("reducer extension host configuration invalid")
	// ErrBuiltinDomain marks a claim whose domain collides with a built-in
	// reducer domain. Plugins never run under a core-owned domain name.
	ErrBuiltinDomain = errors.New("reducer extension claim uses a built-in domain")
	// ErrGrantDenied marks a surface, or the whole run, that a gate refused.
	ErrGrantDenied = errors.New("reducer extension grant denied")
	// ErrLaunch marks a plugin that could not be started or that exited
	// non-zero.
	ErrLaunch = errors.New("reducer extension launch failed")
	// ErrExecutionTimeout marks a plugin that outlived MaxExecutionDuration or
	// the claim deadline.
	ErrExecutionTimeout = errors.New("reducer extension execution timed out")
	// ErrStdoutLimit marks a plugin whose stdout exceeded the host byte limit.
	ErrStdoutLimit = errors.New("reducer extension stdout limit exceeded")
	// ErrProtocol marks stream framing, claim echo, count, or terminal
	// violations. Quota and content violations wrap the SDK sentinels too.
	ErrProtocol = errors.New("reducer extension protocol violation")
	// ErrAdmission marks an intent that core admission refused: an unroutable
	// shape, an identity the graph schema does not allow, or an unsafe value.
	ErrAdmission = errors.New("reducer extension admission refused")
	// ErrIntentCollision marks two intents in one claim that target the same
	// node, edge, or edge source. Nothing is committed.
	ErrIntentCollision = errors.New("reducer extension intents collide")
	// ErrWrite marks a graph writer failure after admission. Writes are
	// idempotent under retry, so the claim is safe to retry.
	ErrWrite = errors.New("reducer extension graph write failed")
	// ErrPluginFailed marks a terminal or retryable state the plugin itself
	// reported. Nothing is committed.
	ErrPluginFailed = errors.New("reducer extension reported failure")
)

// GrantDeniedError carries the gate decision behind an ErrGrantDenied.
type GrantDeniedError struct {
	Stage   Stage
	Surface reducercontract.ReducerSurface
	Name    string
	Reason  reducercontract.GrantReason
}

// Error implements error.
func (e *GrantDeniedError) Error() string {
	if e.Name == "" {
		return fmt.Sprintf("reducer extension grant denied at %s gate: %s", e.Stage, e.Reason)
	}
	return fmt.Sprintf("reducer extension grant denied at %s gate: %s %q: %s", e.Stage, e.Surface, e.Name, e.Reason)
}

// Unwrap lets errors.Is match ErrGrantDenied.
func (e *GrantDeniedError) Unwrap() error { return ErrGrantDenied }

// Retryable reports whether a failed run is safe to retry: the plugin ran or
// the writers failed for a reason a later attempt may not repeat. Grant,
// config, collision, and admission failures are deterministic and never
// retryable; protocol, limit, and plugin-reported terminal failures are also
// final so a broken plugin does not loop the queue.
func Retryable(err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrWrite), errors.Is(err, ErrLaunch), errors.Is(err, ErrExecutionTimeout):
		return true
	case errors.Is(err, ErrPluginFailed):
		var failed *PluginFailedError
		return errors.As(err, &failed) && failed.State == reducer.StateRetryable
	default:
		return false
	}
}

// PluginFailedError reports a plugin-declared non-complete terminal state.
type PluginFailedError struct {
	State reducer.State
}

// Error implements error.
func (e *PluginFailedError) Error() string {
	return fmt.Sprintf("reducer extension reported %s state", e.State)
}

// Unwrap lets errors.Is match ErrPluginFailed.
func (e *PluginFailedError) Unwrap() error { return ErrPluginFailed }

// classifyStreamError wraps an SDK stream or guard error in ErrProtocol while
// keeping the SDK sentinel visible to errors.Is.
func classifyStreamError(err error) error {
	if errors.Is(err, stream.ErrCanceled) {
		return fmt.Errorf("%w: %w", ErrExecutionTimeout, err)
	}
	return fmt.Errorf("%w: %w", ErrProtocol, err)
}
