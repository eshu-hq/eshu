// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudowner runs the #12438 CloudResource owner-stamp backfill and
// the #12444 origin-inputs materializer at reducer boot.
//
// [StampBackfillRunner] starts the backfill that stamps pre-#12438
// graph_node_owner winning rows with their winning fact's scope, generation,
// and liveness verdicts and records the completion marker the
// count_cloud_resources reader gates its stamped query on. After the first
// successful pass the cadence is periodic repair: marker-present passes
// repeat on the implementation's repair interval, so a post-marker
// unstamped row leaves the stamped summary only until a later repair pass
// reaches it. Every
// reducer replica on the maintenance lane runs it;
// each page update is idempotent and the marker insert is ON CONFLICT DO
// NOTHING, so concurrent passes are safe. The backfill's retry, backoff, and
// logs live behind the [StampBackfiller] port; the runner owns only the
// process lifetime and treats a cancelled context as a clean stop.
// [OriginBackfillRunner] is the #12444 companion: it runs the
// materializer that expands active identity/tfstate facts into
// cloud_resource_origin_inputs and records its marker. Readers leave the
// legacy fact-backed origin path only when both markers exist.
// Marker-present repair passes repeat on the implementation's interval,
// so a new generation's origin inputs are adopted within one interval
// plus pass duration (the repair-window freshness bound).
package cloudowner
