// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package capture persists and diffs the differential statement
// recordings that issue #6782's capture wrappers
// ([backendconformance.WrapGraphQuery] and
// [backendconformance.WrapExecutor]) produce during a golden-corpus replay.
//
// The capture wrappers stream statements through a recorder; the services
// under test run as separate binaries (bootstrap-index, projector, reducer,
// api, mcp-server), so a recording must survive its process to be compared. A [Session]
// holds one process's recorder and streams it as JSONL to the directory
// named by ESHU_DIFFERENTIAL_CAPTURE_DIR as statements execute — the
// replay binaries die by SIGTERM, so waiting for close would lose the
// whole recording. [LoadDir] reads both backends' files back, and
// [Compare] diffs them with [backendconformance.CompareRecordings],
// excusing divergences the [Allowlist] names.
//
// Capture stays out of the hot path: [Open] returns a nil session unless
// [backendconformance.CaptureEnabled] opts in and a directory is set, and
// every decorator is a passthrough on a nil session. Recordings contain
// statement parameters, so capture refuses to run against non-gate query
// profiles (see [Open]).
//
// Recording is bounded and never silent (#12106): the session recorder
// streams without retaining, each recording file stops at
// [DefaultMaxRecordingBytes] with [ErrRecordingTooLarge], an enabled
// session logs a startup warning naming the directory and cap, and the
// first streaming append failure is logged as it happens.
package capture
