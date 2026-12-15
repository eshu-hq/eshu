// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// Posture read-budget configuration (#12852).
const (
	// PostureTimeoutEnv names the operator variable that sets the total read
	// budget for one GET /api/v0/security/posture fan-out.
	PostureTimeoutEnv = "ESHU_QUERY_SECURITY_POSTURE_TIMEOUT"
	// DefaultPostureTimeout is the budget used when PostureTimeoutEnv is unset,
	// unparseable, or out of range.
	DefaultPostureTimeout = 15 * time.Second
	// MinPostureTimeout is the smallest accepted budget.
	MinPostureTimeout = 1 * time.Second
	// MaxPostureTimeout is the largest accepted budget. It stays under the 30s
	// MCP tool dispatch limit so a posture call made through MCP degrades into
	// truth.omissions instead of the dispatcher cancelling the whole tool call.
	MaxPostureTimeout = 25 * time.Second
)

// ResolvePostureTimeout reads PostureTimeoutEnv through getenv. An unset or
// blank value returns DefaultPostureTimeout. An unparseable or out-of-range
// value logs a WARN (when logger is non-nil) and returns DefaultPostureTimeout,
// so a bad value never blocks startup and never widens the budget past
// MaxPostureTimeout.
func ResolvePostureTimeout(getenv func(string) string, logger *slog.Logger) time.Duration {
	if getenv == nil {
		return DefaultPostureTimeout
	}
	raw := strings.TrimSpace(getenv(PostureTimeoutEnv))
	if raw == "" {
		return DefaultPostureTimeout
	}
	d, err := time.ParseDuration(raw)
	if err == nil && validPostureTimeout(d) {
		return d
	}
	if logger != nil {
		reason := "out of range"
		if err != nil {
			reason = "unparseable"
		}
		logger.Warn("invalid security posture timeout; using default",
			slog.String("env", PostureTimeoutEnv),
			slog.String("value", raw),
			slog.String("reason", reason),
			slog.Duration("min", MinPostureTimeout),
			slog.Duration("max", MaxPostureTimeout),
			slog.Duration("default", DefaultPostureTimeout),
		)
	}
	return DefaultPostureTimeout
}

func validPostureTimeout(d time.Duration) bool {
	return d >= MinPostureTimeout && d <= MaxPostureTimeout
}

// postureBudget returns the configured budget, or DefaultPostureTimeout when
// the handler was built without one or with a value outside the accepted range.
func (h *Handler) postureBudget() time.Duration {
	if h == nil || !validPostureTimeout(h.PostureTimeout) {
		return DefaultPostureTimeout
	}
	return h.PostureTimeout
}

// effectivePostureBudget is the budget a timed-out leg actually had: the
// configured budget, or the time left on an earlier parent deadline. It is
// used in omission detail text so "timed out after" names the real limit.
func effectivePostureBudget(parent context.Context, budget time.Duration) time.Duration {
	dl, ok := parent.Deadline()
	if !ok {
		return budget
	}
	if remaining := time.Until(dl); remaining < budget {
		if remaining <= 0 {
			return time.Millisecond
		}
		return remaining.Round(time.Millisecond)
	}
	return budget
}
