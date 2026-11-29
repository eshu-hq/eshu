// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// TestKindCanaryIgnoresAReusedAliasInANestedScope is the seeded pair for an
// alias name reused inside a nested subquery or CTE body: the inner ref's
// kind predicate is not the outer ref's, so the outer unfiltered ref stays
// kindless. The outer ref's own predicate beside a nested subquery still counts.
func TestKindCanaryIgnoresAReusedAliasInANestedScope(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		sql  string
		want []string
	}{
		"a CTE body reusing the alias": {
			sql: `WITH x AS (SELECT fr.fact_id FROM fact_records fr WHERE fr.fact_kind = 'repository')
				SELECT fr.payload FROM fact_records fr JOIN x ON x.fact_id = fr.fact_id`,
			want: []string{"fr"},
		},
		"an EXISTS subquery reusing the alias": {
			sql:  `SELECT fr.payload FROM fact_records fr WHERE EXISTS (SELECT 1 FROM fact_records fr WHERE fr.fact_kind = 'repository')`,
			want: []string{"fr"},
		},
		"an unaliased ref reused in a subquery": {
			sql:  `SELECT 1 FROM fact_records WHERE EXISTS (SELECT 1 FROM fact_records WHERE fact_kind = 'repository')`,
			want: []string{"fact_records"},
		},
		"a join tree in a subquery reusing the alias": {
			sql: `SELECT fr.payload FROM fact_records fr WHERE EXISTS (SELECT 1
				FROM (fact_records fr JOIN ingestion_scopes s ON s.scope_id = fr.scope_id) WHERE fr.fact_kind = 'repository')`,
			want: []string{"fr"},
		},
		"a subquery selecting the outer alias's column": {
			sql: `SELECT fr.payload FROM fact_records fr WHERE fr.scope_id IN (
				SELECT fr.scope_id FROM ingestion_scopes s WHERE fr.fact_kind = 'file')`,
		},
		"an unaliased ref's correlated predicate in a subquery": {
			sql: `SELECT 1 FROM fact_records WHERE EXISTS (
				SELECT 1 FROM ingestion_scopes s WHERE fact_records.fact_kind = 'repository')`,
		},
		"the outer ref's own predicate beside a subquery": {
			sql: `SELECT fr.payload FROM fact_records fr
				WHERE fr.fact_kind = 'file' AND EXISTS (SELECT 1 FROM fact_records g WHERE g.fact_kind = 'repository')`,
		},
		"a resolved LIKE only in a nested subquery": {
			sql:  `SELECT fr.payload FROM fact_records fr WHERE EXISTS (SELECT 1 FROM fact_records fr WHERE fr.fact_kind LIKE 'work_item.%')`,
			want: []string{"fr"},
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
