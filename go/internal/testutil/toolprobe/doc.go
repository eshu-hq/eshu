// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package toolprobe builds schema-valid example tool calls for tests that
// drive the read-only tool catalog without a real caller: the catalog's
// own Resolve coverage and the query store audit probes.
//
// This package is intended for tests only. The helpers live in ordinary
// (non-_test.go) files on purpose: a symbol declared in a _test.go file is
// not part of the importable package, so another package's tests could not
// reach it at all. No production file may import this package; the values
// it mints are placeholders shaped by a JSON schema, never real selectors.
package toolprobe
