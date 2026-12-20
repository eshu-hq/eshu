// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudowner runs the #12444 CloudResource origin-inputs materializer
// (and its wired #12976 allowlisted-attributes backfill companion) at reducer
// boot.
//
// [OriginBackfillRunner] starts the materializer that expands active
// identity/tfstate facts into cloud_resource_origin_inputs and records its
// completion marker so readers can leave the legacy fact-backed origin path.
// Every reducer replica on the maintenance lane runs it; each page upsert is
// idempotent and the marker insert is ON CONFLICT DO UPDATE, so concurrent
// passes are safe. Marker-present repair passes repeat on the
// implementation's interval, so a new generation's origin inputs are adopted
// within one interval plus pass duration (the repair-window freshness bound).
// The materializer's retry, backoff, and logs live behind the
// [OriginBackfiller] port; the runner owns only the process lifetime and
// treats a cancelled context as a clean stop.
package cloudowner
