// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"errors"
)

// Bounded failure classes for the quarantine metric and log. The closed set
// keeps eshu_dp_collector_generation_quarantined_total{failure_class}
// cardinality fixed no matter what a satellite reports.
const (
	QuarantineClassTerminalFailure = "terminal_failure"
	QuarantineClassMissingTerminal = "missing_terminal"
	QuarantineClassFrameTooLarge   = "frame_too_large"
	QuarantineClassInvalidFrame    = "invalid_frame"
	QuarantineClassProcessExit     = "process_exit"
	QuarantineClassOther           = "other"
)

// QuarantinableError marks a collection failure that is the fault of one
// repository (or its satellite run) and not of shared infrastructure. Service
// dead-letters such a generation and keeps polling instead of tearing down
// the collector. It is a separate opt-in from RetryableError: a quarantined
// generation is not retried on its own.
type QuarantinableError interface {
	error
	Quarantine() bool
}

// QuarantineClassifier optionally supplies the bounded failure class for a
// QuarantinableError. Values outside the closed Quarantine* set are reported
// as QuarantineClassOther.
type QuarantineClassifier interface {
	QuarantineFailureClass() string
}

// IsQuarantinable reports whether every failure in err's tree opts into
// quarantine. A join or multi-%w wrap holding any error that does not opt in
// (a database, commit, cancellation, or other infrastructure fault) is not
// quarantinable: infrastructure errors always win and stay fatal.
func IsQuarantinable(err error) bool {
	if err == nil {
		return false
	}
	if u, ok := err.(interface{ Unwrap() []error }); ok {
		children := u.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !IsQuarantinable(child) {
				return false
			}
		}
		return true
	}
	if q, ok := err.(QuarantinableError); ok {
		return q.Quarantine()
	}
	if u, ok := err.(interface{ Unwrap() error }); ok {
		return IsQuarantinable(u.Unwrap())
	}
	return false
}

// QuarantineFailureClass returns the bounded failure class of the first
// QuarantineClassifier in err's chain, or QuarantineClassOther.
func QuarantineFailureClass(err error) string {
	var classifier QuarantineClassifier
	if !errors.As(err, &classifier) {
		return QuarantineClassOther
	}
	switch class := classifier.QuarantineFailureClass(); class {
	case QuarantineClassTerminalFailure, QuarantineClassMissingTerminal,
		QuarantineClassFrameTooLarge, QuarantineClassInvalidFrame, QuarantineClassProcessExit:
		return class
	default:
		return QuarantineClassOther
	}
}
