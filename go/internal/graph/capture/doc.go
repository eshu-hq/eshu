// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package capture persists Neo4j statement recordings produced by
// [backendconformance.WrapGraphQuery] and [backendconformance.WrapExecutor]
// during golden-corpus statement-coverage and writer-coverage gate runs
// (#6783, #7212).
//
// The capture wrappers stream statements through a recorder; the services
// under test run as separate binaries (bootstrap-index, projector, reducer,
// api, mcp-server), so recordings must survive process exit. A [Session]
// holds one process's recorder and streams records as JSONL to the directory
// named by ESHU_DIFFERENTIAL_CAPTURE_DIR as statements execute — the
// replay binaries die by SIGTERM, so waiting for close would lose the
// whole recording. [LoadDir] reads Neo4j recording files back for
// statement-coverage and writer-coverage verification.
//
// Capture stays out of the hot path: [Open] returns a nil session unless
// [backendconformance.CaptureEnabled] opts in and a directory is set, and
// every decorator is a passthrough on a nil session.
//
// Recording is bounded and never silent (#12106): the session recorder
// streams without retaining, each recording file stops at
// [DefaultMaxRecordingBytes] with [ErrRecordingTooLarge], an enabled
// session logs a startup warning naming the directory and cap, and the
// first streaming append failure is logged as it happens.
package capture
