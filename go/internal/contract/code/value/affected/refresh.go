// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package affected

// RefreshAffectedReposSignal is the Result.SubSignals key carrying the
// affected-repo count for the value-flow refresh ACK: the ACK emits a
// completion event only when CanonicalWrites is positive and this signal is
// absent (unwired producers fail open) or positive. Producers report an
// explicit zero when the gate runs empty so the ACK can tell "gated, none
// affected" from "gate not wired".
const RefreshAffectedReposSignal = "refresh_affected_repos"

// ShouldEmitRefresh decides whether a producer ACK emits a value-flow refresh
// completion event. CanonicalWrites must be positive (an empty run changes no
// cloud-sink inputs), and an explicit zero affected-repo signal suppresses the
// event ("gated, none affected"). An absent signal fails open so unwired
// producers still trigger the refresh rather than silently starving it.
func ShouldEmitRefresh(canonicalWrites int, signals map[string]float64) bool {
	if canonicalWrites <= 0 {
		return false
	}
	affected, ok := signals[RefreshAffectedReposSignal]
	if !ok {
		return true
	}
	return affected > 0
}
