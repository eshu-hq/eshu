// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cvss is the canonical CVSS scoring and severity-bucket contract:
// base-score computation for CVSS v3.0, v3.1, and v4.0 vectors, severity
// derivation from a reported score, a vector, or a label, and the SQL CASE
// expression that buckets a finding payload in Postgres exactly as
// DeriveSeverity does in Go.
//
// The package is pure: no I/O, no logging, no clock, no shared state, and no
// imports beyond the standard library. It never panics on input and never
// invents a score: a malformed or unsupported vector returns an error, and a
// label yields a bucket but never a number.
//
// Layer 0 neutrality: this package imports nothing outside the standard
// library, so both the reducer family (score derivation) and the storage
// layer (BucketSQL in winner and support reads) share one bucket definition
// with no upward edge.
package cvss
