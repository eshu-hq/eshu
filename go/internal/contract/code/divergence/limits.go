// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package divergence

// MaxCandidatesPerEntity is the per-entity verification budget from the
// #6834 theory proof (§6): each entity verifies at most K partners, ordered
// by shared-band count desc. K = 200 preserves 100% of measured ship-band
// recall with work bounded per entity regardless of mega-row size (this
// replaces the disproven row-cap-50). Entities that exhaust the budget are
// counted in telemetry, never silently dropped.
const MaxCandidatesPerEntity = 200

// MaxBandBucketSize caps the band buckets the nomination joins: a
// (band_no, band_hash) bucket with more members than the per-entity
// budget nominates no pairs (#7228). A bucket that big hands every
// member more same-bucket partners than the budget verifies, so it is
// non-discriminating by the query's own semantics (an LSH stop band),
// and joining it is quadratic in the bucket size. Buckets at or under
// the cap nominate exactly as before. Skipped buckets are counted in
// telemetry, never silently dropped.
const MaxBandBucketSize = MaxCandidatesPerEntity
