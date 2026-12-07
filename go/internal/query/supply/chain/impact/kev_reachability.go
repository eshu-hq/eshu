// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// KEV and reachability filters for the supply-chain impact aggregates
// (#12259, Lane 2A). The reducer persists known_exploited as a JSON boolean
// and reachability as the {state} envelope on every impact finding payload, so
// every read model below filters them from the payload: the fact CTE and the
// per-support table carry no denormalized columns for either signal. Both
// filters are rank filters in the arbiter Q2 sense (#10880 PR-B1): they apply
// to the picked row, so a count equals the number of rows the list returns
// for the same filters. The grouped inventory SQL (grouped_inventory_sql.go,
// Lane 1D's file) cannot bind new parameters in this lane, so grouped calls
// ignore both filters until that surface lands; the derivation below keeps
// $27/$28 out of the grouped text to pin that.
//
// The reachability filter is coarse by design: the reducer's state vocabulary
// (reachable, not_called, unknown, unavailable, missing_evidence, or no
// envelope on older rows) partitions into the three filter values. reachable
// admits only state='reachable' (proven reachable); unreachable admits only
// state='not_called' (the analyzer proved the symbol uncalled); unknown admits
// every other state, including a missing envelope. The three buckets are
// mutually exclusive and exhaustive, so no finding is double-counted or lost.
// The list and MCP lanes must mirror this partition for the same filters.

// ValidReachabilityState reports whether state is one of the closed
// reachability filter values (reachable, unreachable, unknown).
func ValidReachabilityState(state string) bool {
	switch state {
	case "reachable", "unreachable", "unknown":
		return true
	default:
		return false
	}
}

// ParseKEVFilter parses the optional kev query parameter from r, returning
// "" (no filter) when the caller omits it, and an error when the raw value is
// not true or false. The contract mirrors the advisory catalog kev flag.
func ParseKEVFilter(r *http.Request) (string, error) {
	raw := querycontract.QueryParam(r, "kev")
	switch raw {
	case "", "true", "false":
		return raw, nil
	default:
		return "", fmt.Errorf("kev must be true or false")
	}
}

// ParseReachabilityFilter parses the optional reachability query parameter
// from r, returning "" (no filter) when the caller omits it, and an error
// when the raw value is outside the closed enumeration. See the package
// comment for how the three values partition the reducer's state vocabulary.
func ParseReachabilityFilter(r *http.Request) (string, error) {
	raw := querycontract.QueryParam(r, "reachability")
	if raw == "" || ValidReachabilityState(raw) {
		return raw, nil
	}
	return "", fmt.Errorf("reachability must be reachable, unreachable, or unknown")
}

// The aggregate SQL spells the two predicates literally so the derivation
// markers and the shape tests can pin the exact text:
//
//	($27 = '' OR <column> = ($27 = 'true'))
//	($28 = '' OR <column> = $28)
//
// Empty binds admit every row, so every aggregate route binds the same shape
// whether or not the caller filters.
