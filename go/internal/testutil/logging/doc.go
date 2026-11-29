// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package logging captures the process-global loggers in tests without data
// races.
//
// CaptureStandardLogger points the standard log package logger at a Buffer
// and CaptureSlogDefault installs a slog default whose handler writes to
// one; both restore every piece of global logger state they changed in
// t.Cleanup. Buffer serializes Write and String on a mutex, so a goroutine
// still logging cannot race the test reading the capture.
//
// Both captures require a sequential test and enforce it through t.Setenv,
// which panics when the test or an ancestor called t.Parallel. A capture of a
// process-global sink inside a parallel test is the bug this package exists
// to prevent: the parallel sibling tests write into it, and a plain
// bytes.Buffer read then races their writes (#11754).
//
// This package is intended for tests only. The helpers live in ordinary
// (non-_test.go) files so other packages' tests can import them. No
// production file may import this package.
package logging
