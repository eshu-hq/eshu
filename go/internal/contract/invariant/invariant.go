// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
)

// ViolationReporter receives one call per invariant violation on the
// production path (log plus callback, never panic). name is the string
// form of the closed Name passed to Always or Never; attrs carries the
// call-site context as slog-style key/value pairs. The parameter stays a
// plain string, not Name, so the telemetry package can provide the
// reporter without importing this package (its leaf ban forbids
// go/internal imports). Implementations must be safe for concurrent use
// and must never panic.
type ViolationReporter func(name string, attrs ...any)

type reporterHolder struct {
	report ViolationReporter
}

// activeReporter holds the installed production reporter, if any.
var activeReporter atomic.Pointer[reporterHolder]

// prodPathForTest forces the production path (structured log plus reporter,
// no panic) even while testing.Testing reports true. Tests set it; production
// code never touches it.
var prodPathForTest atomic.Bool

// SetViolationReporter installs the production violation reporter. A nil
// reporter clears the previous one, leaving the structured log as the only
// operator signal. The last installed reporter wins.
func SetViolationReporter(r ViolationReporter) {
	if r == nil {
		activeReporter.Store(nil)
		return
	}
	activeReporter.Store(&reporterHolder{report: r})
}

// Always requires cond to hold. A false cond is an invariant violation: it
// panics in tests and -tags=invariants builds, and logs plus reports in
// production. A true cond is a no-op. name must be one of the closed Name
// constants in names.go.
func Always(cond bool, name Name, attrs ...any) {
	if cond {
		return
	}
	violated(name, attrs)
}

// Never forbids cond. A true cond is an invariant violation: it panics in
// tests and -tags=invariants builds, and logs plus reports in production.
// A false cond is a no-op. name must be one of the closed Name constants
// in names.go.
func Never(cond bool, name Name, attrs ...any) {
	if !cond {
		return
	}
	violated(name, attrs)
}

// violated handles a failed assertion on the caller-independent path.
func violated(name Name, attrs []any) {
	if invariantBuildTag || (!prodPathForTest.Load() && testing.Testing()) {
		panic(fmt.Sprintf("invariant violation: %s attrs=%v", name, attrs))
	}
	args := make([]any, 0, len(attrs)+2)
	args = append(args, "invariant", name.String())
	args = append(args, attrs...)
	slog.Default().Error("invariant violation", args...)
	if h := activeReporter.Load(); h != nil {
		// A panicking reporter must not take down the runtime it
		// instruments: the violation is already logged above, so
		// record the reporter failure and keep serving.
		func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Default().Error("invariant violation reporter panicked", "invariant", name.String(), "panic", r)
				}
			}()
			h.report(name.String(), attrs...)
		}()
	}
}
