// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import "testing"

// assertObservedListTfstateGrants pins the #12563 anti-join answers inside
// TestCloudResourceOriginStampedDifferentialLive. listDifferential has
// already proven the stamped rows equal the legacy rows; this also proves
// each tfstate leg removes an owner exactly when a granted live managed row
// matches it, and keeps the owner otherwise:
//
//   - u-tf-arn matches tfstate_arn, u-gcp matches tfstate_mc. Both leave the
//     observed list when the state scope or its config repo is granted.
//   - Neither leaves it when the grant sees neither, so the NOT EXISTS probe
//     applies the same live-and-granted filter the old lateral did.
//   - u-data-mode (a data-mode state row), u-tf-idonly (no state key match),
//     and u-observed (no state row at all) always stay.
//   - u-mc-arn carries tf-gcp's multi-cloud key in arn. The tfstate_mc leg
//     admits only owners with no arn, so it always stays too.
func assertObservedListTfstateGrants(
	t *testing.T,
	listDifferential func(string, CloudResourceListPageFilter) []string,
	scopeCloud, scopeTF string,
) {
	t.Helper()
	const config = "repository:infra-12444"
	for _, tc := range []struct {
		name        string
		filter      CloudResourceListPageFilter
		wantAbsent  []string
		wantPresent []string
	}{
		{"all_scopes", CloudResourceListPageFilter{AllScopes: true}, []string{"u-tf-arn", "u-gcp"}, nil},
		{"cloud_only", CloudResourceListPageFilter{AllowedScopeIDs: []string{scopeCloud}}, nil, []string{"u-tf-arn", "u-gcp"}},
		{"cloud_plus_tf", CloudResourceListPageFilter{AllowedScopeIDs: []string{scopeCloud, scopeTF}}, []string{"u-tf-arn", "u-gcp"}, nil},
		{"cloud_plus_config", CloudResourceListPageFilter{AllowedScopeIDs: []string{scopeCloud}, AllowedRepositoryIDs: []string{config}}, []string{"u-tf-arn"}, []string{"u-gcp"}},
	} {
		filter := tc.filter
		filter.ManagementOrigin, filter.Limit = "observed", 50
		got := listDifferential("list/observed/tfstate/"+tc.name, filter)
		for _, uid := range tc.wantAbsent {
			if containsString(got, uid) {
				t.Errorf("%s: observed list %v includes %s despite a granted live tfstate match", tc.name, got, uid)
			}
		}
		for _, uid := range append(tc.wantPresent, "u-data-mode", "u-tf-idonly", "u-observed", "u-mc-arn") {
			if !containsString(got, uid) {
				t.Errorf("%s: observed list %v lacks %s", tc.name, got, uid)
			}
		}
	}
}
