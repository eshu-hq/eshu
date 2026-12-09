// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudowner runs the #12438 CloudResource owner-stamp backfill at
// reducer boot.
//
// [StampBackfillRunner] starts the backfill that stamps pre-#12438
// graph_node_owner winning rows with their winning fact's scope, generation,
// and liveness verdicts and records the completion marker the
// count_cloud_resources reader gates its stamped query on. The cadence is
// boot-only: one successful pass per process life, never periodic, so a
// marker-present pass that repairs post-marker unstamped rows runs on the
// next reducer boot. Every reducer replica on the maintenance lane runs it;
// each page update is idempotent and the marker insert is ON CONFLICT DO
// NOTHING, so concurrent passes are safe. The backfill's retry, backoff, and
// logs live behind the [StampBackfiller] port; the runner owns only the
// process lifetime and treats a cancelled context as a clean stop.
package cloudowner
