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
// for the same filters on the same route (every read-time pick breaks
// priority-score ties KEV-first, identically). The baked winners table is
// picked by the reducer maintainer, which still ranks without the KEV
// tie-break: on a key whose top-tied copies mix KEV and non-KEV rows, a
// winners-served route can keep or drop the key while a read-time route does
// the opposite. Moving the maintainer pick is a follow-up outside this lane;
// the parity corpus carries no such ties, so the byte-identical claims there
// still hold. The grouped inventory SQL (grouped_inventory_sql.go, Lane 1D's
// file) cannot bind new parameters in this lane, so the grouped handler
// rejects both with 400 instead of serving buckets that silently ignore an
// explicit filter; the derivation below keeps $27/$28 out of the grouped
// text to pin that.
//
// The reachability filter is coarse by design: the reducer's state vocabulary
// (reachable, not_called, unknown, unavailable, missing_evidence, or no
// envelope on older rows) partitions into the three filter values. reachable
// admits only state='reachable' (proven reachable); unreachable admits only
// state='not_called' (the analyzer proved the symbol uncalled); unknown admits
// every other state, including a missing envelope. The three buckets are
// mutually exclusive and exhaustive, so no finding is double-counted or lost.
// The list reads (legacy, supports, image, static and dynamic winners, route V
// supplement) and the MCP routes mirror this partition for the same filters,
// so a list page carries exactly the rows the count reports on the same
// route. Cross-route (read-time pick versus baked winners pick) agreement on
// KEV-mixed ties is bounded above: the maintainer pick is the follow-up.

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

// The SQL spells the two predicates literally so the derivation markers and
// the shape tests can pin the exact text. KEV compares the COALESCE'd flag
// (a missing key reads as non-exploited, never as NULL, so kev=false keeps
// unknown rows instead of dropping them); reachability partitions the
// COALESCE'd state vocabulary:
//
//	($27 = '' OR fact.known_exploited = ($27 = 'true'))
//	($28 = '' OR ($28 = 'reachable' AND fact.reachability_state = 'reachable') OR ($28 = 'unreachable' AND fact.reachability_state = 'not_called') OR ($28 = 'unknown' AND fact.reachability_state NOT IN ('reachable', 'not_called')))
//
// Empty binds admit every row, so every read binds the same shape whether or
// not the caller filters. The grouped derivations bind neither: the grouped
// handler rejects both filters with 400.

// appendWinnersKEVReachabilityPredicates adds the KEV and reachability rank
// filters on the winner row to a dynamic winners list build, mirroring the
// legacy and supports canonical_facts. It emits each predicate only when its
// filter is set, so unset filters keep the exact historical statement and
// binds.
func appendWinnersKEVReachabilityPredicates(b *winnersQueryBuilder, predicates []string, filter FindingFilter) []string {
	if filter.KEV != "" {
		predicates = append(predicates, "(COALESCE(w.payload->>'known_exploited', 'false') = 'true') = ("+b.bind(filter.KEV)+" = 'true')")
	}
	if filter.Reachability != "" {
		// The same coarse partition the static reads spell: reachable admits
		// only state='reachable', unreachable only 'not_called', unknown
		// everything else. One bind; a value outside the closed enumeration
		// matches nothing (the handler rejects it first).
		p := b.bind(filter.Reachability)
		state := "COALESCE(w.payload->'reachability'->>'state', '')"
		predicates = append(predicates, "("+p+" = 'reachable' AND "+state+" = 'reachable') OR ("+p+" = 'unreachable' AND "+state+" = 'not_called') OR ("+p+" = 'unknown' AND "+state+" NOT IN ('reachable', 'not_called'))")
	}
	return predicates
}
