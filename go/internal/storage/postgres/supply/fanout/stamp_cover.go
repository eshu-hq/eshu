// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"encoding/json"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// The #10972 cover rule: does a queued holder row's next pass already derive a
// fan-out's change? The queued-holder prefilter drops a holder only when every
// matched row is covered, and the reopen widens the stamp of a queued or
// flagged row that is not. Both read these fragments, so they cannot disagree.
//
// The fragments mirror the Go pass rules in reducer/supplychain/core:
// fanOutOneHop (stamped, claim attempt at most 1, not owed) and
// scopedPassCVEIDs (a bounded stamp set scopes the pass; no set, an empty set,
// or the sentinel runs it full). Every disagreement falls on the side of
// keeping a holder: a cves array with no usable string id runs full in Go but
// is not "unbounded" here, so it is kept and widened. Each fragment is written
// so it can never evaluate to NULL, because bool_and ignores NULL rows and a
// NULL arm would drop a holder whose other row is covered. jsonb_array_length
// is only reached inside a CASE branch that has already proved an array.

// FanOutStampSQL is the stored stamp of the row the statement reads.
const FanOutStampSQL = `work.payload->'` + contractsupply.PayloadKeyFanOutOrigin + `'`

// FanOutStampAbsentSQL is TRUE when the stamp expression is absent: the key is
// missing, JSON null, or not an object. It is the one place the absent rule
// lives (arbiter ruling, Amendment 1): an absent stamp is not an owed set. A
// queued or flagged row with no stamp runs a genuine full pass, so it covers
// any change and is never written; an unflagged in-flight row with no stamp
// takes the incoming stamp as is when it is flagged. Never NULL.
func FanOutStampAbsentSQL(stamp string) string {
	return `(jsonb_typeof(` + stamp + `) IS DISTINCT FROM 'object')`
}

// FanOutStampUnboundedSQL is TRUE when the stamp expression names no bounded
// set: no stamp object (missing, JSON null, or another JSON type), no cves
// array, an empty array, or the sentinel. A pass with such a stamp derives
// every CVE, so it covers any change. Never NULL.
func FanOutStampUnboundedSQL(stamp string) string {
	cves := stamp + `->'` + contractsupply.FanOutStampCVEKey + `'`
	return `(CASE
            WHEN ` + FanOutStampAbsentSQL(stamp) + ` THEN TRUE
            WHEN jsonb_typeof(` + cves + `) IS DISTINCT FROM 'array' THEN TRUE
            WHEN jsonb_array_length(` + cves + `) = 0 THEN TRUE
            ELSE ` + cves + ` @> '["` + contractsupply.FanOutStampSentinel + `"]'::jsonb
        END)`
}

// FanOutStampCoversSQL is TRUE when the stamp expression's set already names
// the incoming change: the stamp is unbounded, or the change is bounded
// (boundedArg) and the stored set contains every id of cvesArg. An unbounded
// change is covered only by an unbounded stamp. Never NULL.
func FanOutStampCoversSQL(stamp, cvesArg, boundedArg string) string {
	cves := stamp + `->'` + contractsupply.FanOutStampCVEKey + `'`
	return `COALESCE(` + FanOutStampUnboundedSQL(stamp) + `
            OR (` + boundedArg + ` AND ` + cves + ` @> ` + cvesArg + `), FALSE)`
}

// FanOutQueuedRowCoversSQL is TRUE for a pending or retrying row whose next
// pass covers the incoming change: it runs full because the item owes a
// fan-out, because its claim attempt will exceed 1 (the claim's own
// arithmetic: a retrying row in a non-counting class keeps its count, from
// pgshared.ReducerNonCountingFailureClassPredicateSQL, the predicate the claim uses),
// or because its stamp is unbounded; or its scoped pass already names every
// id of the change. FALSE for every other status. Never NULL.
func FanOutQueuedRowCoversSQL(cvesArg, boundedArg string) string {
	return `COALESCE(work.status IN ('pending', 'retrying') AND (
            (work.payload->'` + contractsupply.PayloadKeyFanOutOwed + `' = 'true'::jsonb) IS TRUE
         OR work.attempt_count + CASE WHEN work.status = 'retrying' AND ` +
		pgshared.ReducerNonCountingFailureClassPredicateSQL("work") + ` THEN 0 ELSE 1 END > 1
         OR ` + FanOutStampCoversSQL(FanOutStampSQL, cvesArg, boundedArg) + `
        ), FALSE)`
}

// FanOutChangeArgs returns the two bind values the cover rule reads for a
// fan-out's stamp set: the ids as a jsonb array and whether they are bounded.
// stampOut is already canonical (CapFanOutStampCVEIDs). An empty set or the
// sentinel means the change is unbounded, so only an unbounded stamp or a
// full next pass covers it, and the array is bound as [] so no arm reads NULL.
func FanOutChangeArgs(stampOut []string) (string, bool, error) {
	bounded := len(stampOut) > 0
	for _, id := range stampOut {
		if id == contractsupply.FanOutStampSentinel {
			bounded = false
		}
	}
	if !bounded {
		return "[]", false, nil
	}
	encoded, err := json.Marshal(stampOut)
	if err != nil {
		return "", false, fmt.Errorf("marshal supply chain impact fan-out change set: %w", err)
	}
	return string(encoded), true, nil
}
