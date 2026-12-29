// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

// CountProbeExecutor is an optional capability an Executor implementation
// can add to answer how many rows a read-only COUNT statement matches,
// without mutating the graph. It aliases the Layer 0 contract so guards in
// this package and in contractwrite map the same sentinel with errors.Is;
// the fail-safe direction, the no-retry rule, and the all-or-nothing
// forwarding rule live on contractwrite.CountProbeExecutor and apply
// unchanged here.
type CountProbeExecutor = contractwrite.CountProbeExecutor

// ErrCountProbeUnsupported is the shared sentinel every wrapper's
// ExecuteCountProbe fail-closed path reports (wrapping its own specific
// error) when the inner executor lacks the CountProbeExecutor capability.
// It aliases the Layer 0 contract sentinel so errors.Is matches across both
// packages; guards map it to the probe_unsupported outcome.
var ErrCountProbeUnsupported = contractwrite.ErrCountProbeUnsupported

// CountProbeIntValue converts the Bolt integer types a COUNT query can
// return. It delegates to contractwrite.CountProbeIntValue, the single
// source of truth, so the projector and ingester executors share one
// implementation instead of drifting copies.
func CountProbeIntValue(v any) (int64, bool) {
	return contractwrite.CountProbeIntValue(v)
}
