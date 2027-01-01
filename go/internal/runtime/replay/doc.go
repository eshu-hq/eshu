// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package replay replays bounded metric deltas reported by short-lived
// out-of-process extensions into core's cumulative OpenTelemetry
// MeterProvider.
//
// An extension process lives for one claim, so it cannot keep cumulative
// counters. It reports per-invocation counter and histogram deltas on its
// result or terminal record; the host validates them and a Replayer adds them
// to long-lived instruments. Replay is defensive: only eshu_dp_* metric names
// pass, label keys that could carry identity, location, tenancy, or principal
// values are rejected, negative values and mismatched histogram bounds are
// dropped, and instrument, per-metric series, and total series counts are
// capped. Every dropped or truncated observation increments the counter named
// by Options.Drops with a closed reason label, and replay never returns an
// error, so it can never fail a claim.
//
// Both the collector and the reducer extension host use this package. Replay
// takes the collector SDK Telemetry type; the reducer host converts its own
// copy first.
package replay
