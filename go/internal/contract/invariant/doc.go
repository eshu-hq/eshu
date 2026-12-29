// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package invariant provides lightweight Always and Never assertions that
// guard core data-platform transitions (monotonic queue attempt counts,
// valid canonical repository remote keys, positive lease tokens) at the
// boundary that performs them, instead of only in isolated test suites.
// Assertion names are the closed Name constants in names.go: production
// call sites pass a constant, never a raw string, so the metric label set
// cannot drift by typo.
//
// In tests (testing.Testing) and in builds with -tags=invariants, a violated
// assertion panics immediately so the offending caller fails loudly. In
// production a violation never panics: it logs a structured ERROR record and
// invokes the reporter installed with SetViolationReporter, which each
// runtime main wires with telemetry.InvariantReporter to the
// eshu_dp_runtime_invariant_violations_total{invariant} counter (the telemetry
// package itself cannot install it: its leaf ban forbids go/internal imports).
// With no reporter installed the log record is the only operator signal.
//
// The package imports only the standard library, so any package can assert
// without creating an import cycle with the telemetry registry.
package invariant
