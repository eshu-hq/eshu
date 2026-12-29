// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
	"time"
)

// HolderKeyRangeHexDigits are the split points of the key ranges. A finding
// fact_id is the fact kind, a colon, and a hex digest, so its first digest
// digit is uniform and 16 ranges split a hot id's rows evenly. Coverage does
// not depend on that format: the ranges partition the whole text key space,
// so any fact_id falls in exactly one range; only the balance does.
const HolderKeyRangeHexDigits = "0123456789abcdef"

// HolderKeyRangeMassGate is the routing-mass bound above which a hot
// singleton holder id reads as fact_id key-range statements (#10972 H2 A2,
// retuned by the fanout-holder-read-cost lane). The H2 shim proved the
// shipped singleton at a warm ~1.3 s isolated on the hottest 156,870-row
// advisory ids but p95 3.45 s at 4-parallel (over the 2 s per-statement
// bar), while the 16-statement key-range read passed every set isolated
// (warm max 362 ms) and concurrent (p95 323 ms). The executing QA-replica
// shim then convicted the below-gate middle band the old gate admitted: a
// direct-only 29,417-row singleton runs the shipped statement in 2.36 s
// partly-cold (over the bar), a 9,032-row one in 1.67 s mixed-cache (no
// margin), while a 6,006-row one passes at 0.13 s warm — and the same
// 29,417-row id reads as key ranges in 0.56 s total at 0.105 s max per
// statement with a byte-identical holder set. The gate is the largest
// comfortably-passing singleton mass halved for margin (6006/2, rounded to
// 3000); member-heavy mixes land above it and small-hot direct-only ids
// stay below it on the cheap shipped statement. The mass probe saturates
// at HolderMassProbeCap, so the comparison needs routing masses from
// HolderRoutingMassEstimator, never the capped probe mass.
const HolderKeyRangeMassGate = 3000

// HolderMassProbeFillToCapRows bounds the group-members arm of the holder-mass
// probe (#10681 design B). The arm counts through a per-id LATERAL with
// LIMIT HolderMassProbeFillToCapRows+1 and reports HolderMassProbeCap above
// that many rows, exact at or under it. It sits far under
// fanOutHolderHotMassRows, so cold ids (exact, <= 100 member rows) pack
// exactly as before while the per-id heap fetch stays bounded at cold cost;
// the residual overestimate (a 101st..threshold member row reports the cap)
// only splits more, never less. The postgres probe builds its arm-3 LIMIT
// and CASE from this constant, and the probe-cap guard test pins the value,
// so the number lives here alone beside HolderMassProbeCap.
const HolderMassProbeFillToCapRows = 100

// HolderMassProbeCap bounds the per-id mass the holder-mass probe reports
// (#10681). It sits one row over fanOutHolderHotMassRows, so a capped report
// decides exactly like the true count for the cheap arms and the total: at
// or under the threshold the probe is exact and cold ids pack the same way,
// over the threshold the probe reports the cap and the id still runs alone.
// The member arm is exact at or under HolderMassProbeFillToCapRows and
// saturates above it (split-safe). Operators read the probe mass saturated:
// a probe-hot singleton's max_id_mass_rows tops out at the cap. Routing
// masses top out at gate+1, under the cap since the gate retune
// (fanout-holder-read-cost lane), so the routing update below never exceeds
// HolderMassProbeCap bounds the per-id mass the holder-mass probe reports
// (#10681). It sits one row over FanOutHolderHotMassRows, so a capped report
// decides exactly like the true count for the cheap arms and the total: at
// or under the threshold the probe is exact and cold ids pack the same way,
// over the threshold the probe reports the cap and the id still runs alone.
const HolderMassProbeCap = FanOutHolderHotMassRows + 1

// FanOutHolderHotMassRows is the per-id row-mass threshold that isolates
// one lookup id into its own holder-read statement (#10643). A 5-id
// statement over 67k candidate rows ran 9.8 s cold against the 10 s guard,
// so 10k rows sits about 7x under the observed timeout mass at the same
// query shape; a linear read of the single-hot-id shim worst case
// (~0.78 s) puts a 10k-row statement near 0.5 s, 4x under the 2 s
// per-statement bar. The same budget caps a multi-id statement's combined
// mass, so no statement of two or more ids can rebuild the timed-out
// shape out of sub-threshold ids. A singleton hot id may exceed the
// threshold alone; at or under the routing gate it still runs the shipped
// single holder statement, which passes isolated on direct-only ids.
// Above the gate it reads as key ranges (#10972 H2: member-carrying
// singletons time out as shipped singletons and concurrent direct-only
// singletons breach the 2 s p95 bar, while the key-range read passes
// every set).
const FanOutHolderHotMassRows = 10000

// HolderRoutingMassEstimator is the optional seam behind the #10972 H2 A2
// key-range gate (routing-mass semantics since Lane-1b). The production
// probe reports every hot id's mass capped at HolderMassProbeCap, which
// cannot separate a 5k-row mid-band id from a 157k-row hot one; this seam
// reports the routing mass per requested lookup id so the router can
// compare it against HolderKeyRangeMassGate. At or under the gate the
// report is the unsaturated summed per-arm count for direct-only and
// member<=100 ids (still overestimating distinct rows via per-arm
// double-count and superseded generations); above it the report saturates
// at HolderKeyRangeMassGate+1 everywhere else (saturating high is
// the safe direction: a member mass over 100 rows ranges, so the member
// blind band can only over-route, never under-route). It reports one entry
// for every requested id (zero for no match), runs under the same 10 s
// guard as the holder read, and fails the same way, so a pass never routes
// on unmeasured ids.
type HolderRoutingMassEstimator interface {
	// EstimateHolderRoutingMasses returns the routing mass per lookup id:
	// the unsaturated summed per-arm count at or under
	// HolderKeyRangeMassGate for direct-only and member<=100 ids,
	// saturating at HolderKeyRangeMassGate+1 above it.
	EstimateHolderRoutingMasses(ctx context.Context, lookupIDs []string) (map[string]int64, error)
}

// HolderKeyRangeRead is the result of one key-range holder read: the holder
// scopes and every statement that ran, in order, including a failed last one.
type HolderKeyRangeRead struct {
	Scopes     []string
	Statements []HolderReadStatement
	// Fallback is true when a lookup id was too long to be tokenized, so the
	// read ran as one shipped holder statement instead of the key ranges.
	Fallback bool
}

// HolderReadStatement is one statement of a key-range holder read: its read
// kind (telemetry.FanOutReadKindHoldersKeyRange, or
// telemetry.FanOutReadKindHolders for the one fallback statement of
// HolderKeyRangeRead.Fallback), how long it ran, and its error, if any. The
// handler records each into the fan-out read-duration histogram.
type HolderReadStatement struct {
	Kind string
	// Range is the statement's 1-based index in its HolderKeyRanges read.
	Range    int
	Duration time.Duration
	Err      error
}

// HolderKeyRange is one half-open fact_id key range [Lower, Upper) of a
// ranged holder read. An empty Lower is unbounded below and an empty Upper is
// unbounded above.
type HolderKeyRange struct {
	Lower string
	Upper string
}

// HolderMassEstimator is the optional mass probe behind adaptive holder-read
// splitting (#10643). The production probe reports, per requested lookup
// id, how many live finding rows name that id, capped at HolderMassProbeCap
// with one entry for every requested id (zero for no match). Member-arm
// counts above HolderMassProbeFillToCapRows saturate to the cap, so
// mid-band ids intentionally read hot. A port without
// it keeps the legacy shape: one statement per fanOutHolderReadChunk-sized
// chunk. The probe runs under the same 10 s guard as the holder read and
// fails the same way, so a blind pass never proceeds on unmeasured ids.
type HolderMassEstimator interface {
	// EstimateHolderMasses returns the live finding-row count per lookup id.
	EstimateHolderMasses(ctx context.Context, lookupIDs []string) (map[string]int64, error)
}

// HolderKeyRangeReader is the optional seam behind bounded hot-id holder reads
// (#10643, gated by HolderKeyRangeMassGate since #10972 H2 A2). A hot
// singleton id whose routing mass (HolderRoutingMassEstimator) sits above
// the gate reads as one statement per HolderKeyRanges range. Each statement carries
// the cve_id and advisory_id arms over its fact_id range and the
// advisory-group member arm as a foreign-member token arm over its share of
// the token buckets (#10643 PR 2), so no statement reads all of the id's rows
// from any arm. All of them run in one read-only REPEATABLE READ transaction,
// so they share one snapshot and their union equals FindHolderScopes for that
// id on that snapshot, a generation flip mid-read included. Each statement
// keeps the 10 s holder-read guard and the typed timeout error. A lookup id
// over 1,024 bytes has no foreign-member token, so such a read runs the
// shipped singleton statement on the same snapshot and reports
// HolderKeyRangeRead.Fallback (#10643 PR 2, ruling 10643m). A port without
// the seam keeps the shipped singleton statement.
type HolderKeyRangeReader interface {
	// FindHolderScopesByKeyRange returns the scopes, other than ownScopeID,
	// holding an active finding row for lookupIDs, read as one statement per
	// range on one snapshot. On error the
	// returned read still lists the statements that ran.
	FindHolderScopesByKeyRange(ctx context.Context, ownScopeID string, lookupIDs []string, ranges []HolderKeyRange) (HolderKeyRangeRead, error)
}
