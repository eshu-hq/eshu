// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"strings"
	"testing"
)

// TestBoundedReadOnlyCypherInnerLimitStillCapped pins issue #10203 finding
// L4: boundedReadOnlyCypher must treat only a terminal LIMIT as bounding the
// final result. An inner `WITH ... LIMIT n` bounds an intermediate row
// stream, so the outer cap must still be appended; previously any LIMIT
// token suppressed the appended cap and left the final RETURN unbounded.
// A `CALL { ... LIMIT n }` subquery never reaches the limit logic because
// the read-only validator rejects the CALL keyword outright, so that shape
// is pinned through terminalCypherLimit directly below.
func TestBoundedReadOnlyCypherInnerLimitStillCapped(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		query      string
		limit      int
		wantSuffix string
		wantErr    bool
	}{
		{
			name:       "inner with-limit appends terminal cap",
			query:      "MATCH (n) WITH n LIMIT 5 RETURN n",
			limit:      10,
			wantSuffix: "LIMIT 11",
		},
		{
			name:       "inner with-limit then further match appends terminal cap",
			query:      "MATCH (n) WITH n LIMIT 5 MATCH (m) RETURN m",
			limit:      10,
			wantSuffix: "LIMIT 11",
		},
		{
			name:       "no limit appends terminal cap",
			query:      "MATCH (n) RETURN n",
			limit:      10,
			wantSuffix: "LIMIT 11",
		},
		{
			name:       "terminal limit honored unchanged",
			query:      "MATCH (n) RETURN n LIMIT 3",
			limit:      10,
			wantSuffix: "LIMIT 3",
		},
		{
			name:       "inner and terminal limit keeps terminal",
			query:      "MATCH (n) WITH n LIMIT 5 RETURN n LIMIT 4",
			limit:      10,
			wantSuffix: "LIMIT 4",
		},
		{
			name:    "terminal limit above requested rejected",
			query:   "MATCH (n) RETURN n LIMIT 99",
			limit:   10,
			wantErr: true,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _, err := boundedReadOnlyCypher(tc.query, tc.limit)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("boundedReadOnlyCypher(%q) error = nil, want error", tc.query)
				}
				return
			}
			if err != nil {
				t.Fatalf("boundedReadOnlyCypher(%q) error = %v, want nil", tc.query, err)
			}
			if !strings.HasSuffix(strings.ToUpper(strings.TrimSpace(got)), tc.wantSuffix) {
				t.Fatalf("boundedReadOnlyCypher(%q) = %q, want suffix %q", tc.query, got, tc.wantSuffix)
			}
		})
	}
}

// TestTerminalCypherLimitIgnoresCallSubqueryLimit covers the CALL-subquery
// half of #10203 L4: a LIMIT inside `CALL { ... }` bounds only the subquery,
// so it must not register as the query's terminal cap.
func TestTerminalCypherLimitIgnoresCallSubqueryLimit(t *testing.T) {
	t.Parallel()

	_, hasTerminal, err := terminalCypherLimit("CALL { MATCH (n) RETURN n LIMIT 5 } RETURN n")
	if err != nil {
		t.Fatalf("terminalCypherLimit() error = %v, want nil", err)
	}
	if hasTerminal {
		t.Fatal("terminalCypherLimit() hasTerminal = true, want false for a subquery-only LIMIT")
	}
}
