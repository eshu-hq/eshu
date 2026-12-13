// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"database/sql/driver"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

type wantArg struct {
	scalar any
	arr    []string
}

func extractWhereClause(t *testing.T, query string) (string, bool) {
	t.Helper()
	const whereMarker = "\nWHERE "
	const orderMarker = "\nORDER BY "
	orderIdx := strings.Index(query, orderMarker)
	if orderIdx < 0 {
		t.Fatalf("query missing %q:\n%s", orderMarker, query)
	}
	whereIdx := strings.Index(query[:orderIdx], whereMarker)
	if whereIdx < 0 {
		return "", false
	}
	return query[whereIdx+len(whereMarker) : orderIdx], true
}

func assertSQLArgsExact(t *testing.T, got []any, want []wantArg) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("args len = %d (%#v), want %d (%#v)", len(got), got, len(want), want)
	}
	for i := range want {
		if want[i].arr != nil {
			gotArr, ok := got[i].(*array.StringArray)
			if !ok {
				t.Fatalf("arg[%d] type = %T (%#v), want *array.StringArray(%v)", i, got[i], got[i], want[i].arr)
			}
			if !slices.Equal([]string(*gotArr), want[i].arr) {
				t.Fatalf("arg[%d] elements = %v, want %v", i, []string(*gotArr), want[i].arr)
			}
			gotVal, err := gotArr.Value()
			if err != nil {
				t.Fatalf("arg[%d] Value(): %v", i, err)
			}
			wantVal, err := array.StringArray(want[i].arr).Value()
			if err != nil {
				t.Fatalf("want arg[%d] Value(): %v", i, err)
			}
			if gotVal != wantVal {
				t.Fatalf("arg[%d] driver value = %v, want %v", i, gotVal, wantVal)
			}
			continue
		}
		if _, isValuer := got[i].(driver.Valuer); isValuer {
			t.Fatalf("arg[%d] unexpectedly implements driver.Valuer (%T), want scalar %#v", i, got[i], want[i].scalar)
		}
		if got[i] != want[i].scalar {
			t.Fatalf("arg[%d] = %#v (%T), want %#v (%T)", i, got[i], got[i], want[i].scalar, want[i].scalar)
		}
	}
}

func TestBuildListSBOMComponentsQueryGrantPredicatesAndArgs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		filter         SBOMComponentFilter
		wantHasWhere   bool
		wantWhere      string
		forbidInWhere  []string
		wantLimitToken string
		wantArgs       []wantArg
	}{
		{
			name: "both_arms_or_unfiltered",
			filter: SBOMComponentFilter{
				Grant: Grant{
					AllowedScopeIDs:      []string{"scope:a", "scope:c"},
					AllowedRepositoryIDs: []string{"repository:r_b"},
				},
				Limit: 25,
			},
			wantHasWhere:   true,
			wantWhere:      "(scope_id = ANY($1) OR repository_ids && $2)",
			wantLimitToken: "\nLIMIT $3",
			wantArgs: []wantArg{
				{arr: []string{"scope:a", "scope:c"}},
				{arr: []string{"repository:r_b"}},
				{scalar: 25},
			},
		},
		{
			name: "both_arms_or_with_match_shifts_params",
			filter: SBOMComponentFilter{
				Match: SBOMComponentMatch{Ecosystem: "npm"},
				Grant: Grant{
					AllowedScopeIDs:      []string{"scope:a"},
					AllowedRepositoryIDs: []string{"repository:r_b"},
				},
				Limit: 10,
			},
			wantHasWhere:   true,
			wantWhere:      "ecosystem = $1 AND ecosystem <> ''\n  AND (scope_id = ANY($2) OR repository_ids && $3)",
			wantLimitToken: "\nLIMIT $4",
			wantArgs: []wantArg{
				{scalar: "npm"},
				{arr: []string{"scope:a"}},
				{arr: []string{"repository:r_b"}},
				{scalar: 10},
			},
		},
		{
			name: "repo_only_grant",
			filter: SBOMComponentFilter{
				Grant: Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
				Limit: 25,
			},
			wantHasWhere:   true,
			wantWhere:      "repository_ids && $1",
			forbidInWhere:  []string{"scope_id"},
			wantLimitToken: "\nLIMIT $2",
			wantArgs: []wantArg{
				{arr: []string{"repository:r_a"}},
				{scalar: 25},
			},
		},
		{
			name: "scope_only_grant",
			filter: SBOMComponentFilter{
				Grant: Grant{AllowedScopeIDs: []string{"scope:b"}},
				Limit: 25,
			},
			wantHasWhere:   true,
			wantWhere:      "scope_id = ANY($1)",
			forbidInWhere:  []string{"repository_ids"},
			wantLimitToken: "\nLIMIT $2",
			wantArgs: []wantArg{
				{arr: []string{"scope:b"}},
				{scalar: 25},
			},
		},
		{
			name: "empty_grant_fails_closed",
			filter: SBOMComponentFilter{
				Grant: Grant{},
				Limit: 25,
			},
			wantHasWhere:   true,
			wantWhere:      "FALSE",
			forbidInWhere:  []string{"scope_id", "repository_ids"},
			wantLimitToken: "\nLIMIT $1",
			wantArgs: []wantArg{
				{scalar: 25},
			},
		},
		{
			name: "all_scopes_omits_grant_predicate",
			filter: SBOMComponentFilter{
				Grant: Grant{AllScopes: true},
				Limit: 25,
			},
			wantHasWhere:   false,
			wantLimitToken: "\nLIMIT $1",
			wantArgs: []wantArg{
				{scalar: 25},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			query, args := BuildListSBOMComponentsQuery(tc.filter)
			where, hasWhere := extractWhereClause(t, query)
			if hasWhere != tc.wantHasWhere {
				t.Fatalf("hasWhere = %v (where=%q), want %v\nquery:\n%s", hasWhere, where, tc.wantHasWhere, query)
			}
			if where != tc.wantWhere {
				t.Fatalf("WHERE clause = %q, want %q\nquery:\n%s", where, tc.wantWhere, query)
			}
			for _, forbidden := range tc.forbidInWhere {
				if strings.Contains(where, forbidden) {
					t.Fatalf("WHERE clause must not contain %q: %q", forbidden, where)
				}
			}
			if !strings.HasSuffix(query, tc.wantLimitToken) {
				t.Fatalf("query does not end with %q:\n%s", tc.wantLimitToken, query)
			}
			assertSQLArgsExact(t, args, tc.wantArgs)
		})
	}
}

func TestBuildListScanningAlertsQueryGrantPredicatesAndArgs(t *testing.T) {
	t.Parallel()

	for _, alertKind := range []string{AlertKindCodeScanning, AlertKindSecretScanning} {
		t.Run(alertKind, func(t *testing.T) {
			t.Parallel()
			cases := []struct {
				name           string
				filter         ScanningAlertFilter
				wantWhere      string
				forbidInWhere  []string
				wantLimitToken string
				wantArgs       []wantArg
			}{
				{
					name: "both_arms_or_unfiltered",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind},
						Grant: Grant{
							AllowedScopeIDs:      []string{"scope:a"},
							AllowedRepositoryIDs: []string{"repository:r_b", "repository:r_c"},
						},
						Limit: 50,
					},
					wantWhere:      "alert_kind = $1\n  AND (scope_id = ANY($2) OR repository_id = ANY($3))",
					wantLimitToken: "\nLIMIT $4",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{arr: []string{"scope:a"}},
						{arr: []string{"repository:r_b", "repository:r_c"}},
						{scalar: 50},
					},
				},
				{
					name: "both_arms_or_with_match_shifts_params",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind, State: "open"},
						Grant: Grant{
							AllowedScopeIDs:      []string{"scope:a"},
							AllowedRepositoryIDs: []string{"repository:r_b"},
						},
						Limit: 20,
					},
					wantWhere:      "alert_kind = $1\n  AND state = $2\n  AND (scope_id = ANY($3) OR repository_id = ANY($4))",
					wantLimitToken: "\nLIMIT $5",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{scalar: "open"},
						{arr: []string{"scope:a"}},
						{arr: []string{"repository:r_b"}},
						{scalar: 20},
					},
				},
				{
					name: "repo_only_grant",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind},
						Grant: Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
						Limit: 50,
					},
					wantWhere:      "alert_kind = $1\n  AND repository_id = ANY($2)",
					forbidInWhere:  []string{"scope_id"},
					wantLimitToken: "\nLIMIT $3",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{arr: []string{"repository:r_a"}},
						{scalar: 50},
					},
				},
				{
					name: "scope_only_grant",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind},
						Grant: Grant{AllowedScopeIDs: []string{"scope:b"}},
						Limit: 50,
					},
					wantWhere:      "alert_kind = $1\n  AND scope_id = ANY($2)",
					forbidInWhere:  []string{"repository_id"},
					wantLimitToken: "\nLIMIT $3",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{arr: []string{"scope:b"}},
						{scalar: 50},
					},
				},
				{
					name: "empty_grant_fails_closed",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind},
						Grant: Grant{},
						Limit: 50,
					},
					wantWhere:      "alert_kind = $1\n  AND FALSE",
					forbidInWhere:  []string{"scope_id", "repository_id"},
					wantLimitToken: "\nLIMIT $2",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{scalar: 50},
					},
				},
				{
					name: "all_scopes_omits_grant_predicate",
					filter: ScanningAlertFilter{
						Match: ScanningAlertMatch{AlertKind: alertKind},
						Grant: Grant{AllScopes: true},
						Limit: 50,
					},
					wantWhere:      "alert_kind = $1",
					forbidInWhere:  []string{"scope_id", "repository_id", "FALSE"},
					wantLimitToken: "\nLIMIT $2",
					wantArgs: []wantArg{
						{scalar: alertKind},
						{scalar: 50},
					},
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					query, args := BuildListScanningAlertsQuery(tc.filter)
					where, hasWhere := extractWhereClause(t, query)
					if !hasWhere {
						t.Fatalf("missing WHERE clause:\n%s", query)
					}
					if where != tc.wantWhere {
						t.Fatalf("WHERE clause = %q, want %q\nquery:\n%s", where, tc.wantWhere, query)
					}
					for _, forbidden := range tc.forbidInWhere {
						if strings.Contains(where, forbidden) {
							t.Fatalf("WHERE clause must not contain %q: %q", forbidden, where)
						}
					}
					if !strings.HasSuffix(query, tc.wantLimitToken) {
						t.Fatalf("query does not end with %q:\n%s", tc.wantLimitToken, query)
					}
					assertSQLArgsExact(t, args, tc.wantArgs)
				})
			}
		})
	}
}
