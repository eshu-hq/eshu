// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestKindCanaryAcceptsAResolvedLikeOfItsOwnRef is the seeded pair for the
// kind canary and a LIKE the classifier resolves against the registry
// (#11212 lane 0d): a fact_records alias whose own restricting conjunct is
// such a LIKE carries its kinds, and one whose scope holds only another
// alias's LIKE, or a LIKE the registry cannot resolve, does not.
func TestKindCanaryAcceptsAResolvedLikeOfItsOwnRef(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		sql  string
		want []string
	}{
		"an unaliased NOT LIKE": {
			sql: `SELECT 1 FROM fact_records WHERE is_tombstone = FALSE AND fact_kind NOT LIKE 'reducer\_%'`,
		},
		"an aliased LIKE": {
			sql: `SELECT 1 FROM fact_records AS f WHERE f.fact_kind LIKE 'work_item.%' AND f.scope_id = $1`,
		},
		"another alias's LIKE": {
			sql:  `SELECT 1 FROM fact_records a JOIN fact_records b ON TRUE WHERE a.fact_kind LIKE 'work_item.%'`,
			want: []string{"b"},
		},
		"a LIKE the registry cannot resolve": {
			sql:  `SELECT 1 FROM fact_records AS f WHERE f.fact_kind LIKE 'red%'`,
			want: []string{"f"},
		},
		"a LIKE in an OR arm": {
			sql:  `SELECT 1 FROM fact_records AS f WHERE f.scope_id = $1 OR f.fact_kind LIKE 'work_item.%'`,
			want: []string{"f"},
		},
	}
	for name, tc := range cases {
		got, err := audit.KindlessFactRecordsAliases(tc.sql)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: kindless aliases = %v, want %v", name, got, tc.want)
		}
	}
}
