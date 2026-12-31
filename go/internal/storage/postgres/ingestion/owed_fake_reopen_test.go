// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// fakeOwedState is the #11728 owed-set state a fakeTx answers by query
// identity, ahead of the positional responses so the two owed reads never
// consume a response a pre-#11728 fixture staged for another statement. A nil
// state is an empty owed set with zero reopen-attributable in-flight.
type fakeOwedState struct {
	// rows answer listMaintenanceReopenOwedQuery: scope_id, generation_id,
	// owed_since.
	rows [][]any
	// inflight answers listMaintenanceReopenInFlightQuery with this many
	// synthetic ids (wi-inflight-N), none of them a listed item.
	inflight int
	// inflightIDs are extra in-flight ids answered verbatim (they may name
	// listed items, modelling a pass that committed between the listing and
	// the in-flight read).
	inflightIDs []string
}

// owedRead answers the two owed-set reads. ok is false for any other query.
func (f *fakeTx) owedRead(query string) (db.Rows, bool) {
	switch query {
	case listMaintenanceReopenOwedQuery:
		if f.owed == nil {
			return &queueFakeRows{}, true
		}
		return &queueFakeRows{rows: f.owed.rows}, true
	case listMaintenanceReopenInFlightQuery:
		rows := [][]any{}
		if f.owed != nil {
			for i := 0; i < f.owed.inflight; i++ {
				rows = append(rows, []any{fmt.Sprintf("wi-inflight-%d", i)})
			}
			for _, id := range f.owed.inflightIDs {
				rows = append(rows, []any{id})
			}
		}
		return &queueFakeRows{rows: rows}, true
	default:
		return nil, false
	}
}
