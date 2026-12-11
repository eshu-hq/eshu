// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"strings"
	"testing"
)

// TestBuildCloudResourceIdentityListQueryMergesMultiKindProviderBranches pins
// the #12489 provider page shape: a provider that maps to several collector
// kinds is selected as one ordered, bounded branch per kind, so each branch
// rides the (collector_kind, resource_type, uid) page index with an equality
// on its leading column instead of probing every provider row before a sort.
func TestBuildCloudResourceIdentityListQueryMergesMultiKindProviderBranches(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		provider string
		kinds    []string
	}{
		{"aws", []string{"aws", "aws_cloud"}},
		{"AWS_Cloud", []string{"aws", "aws_cloud"}},
		{"gcp", []string{"gcp", "gcp_cloud"}},
		{"azure", []string{"azure", "azure_cloud"}},
	} {
		for _, scoped := range []bool{false, true} {
			filter := CloudResourceListPageFilter{
				Provider:          tc.provider,
				ResourceType:      "aws_ec2_instance",
				AfterResourceType: "aws_ec2_instance",
				AfterID:           "uid-a",
				Limit:             101,
				AllScopes:         !scoped,
			}
			if scoped {
				filter.AllowedRepositoryIDs = []string{"repository:allowed"}
				filter.AllowedScopeIDs = []string{"scope:allowed"}
			}
			query, args := buildCloudResourceIdentityListQuery(filter)
			single := filter
			single.Provider = "single-kind-provider"
			_, singleArgs := buildCloudResourceIdentityListQuery(single)
			// The single-kind provider binds its value; the multi-kind branch
			// uses fixed literals, so it binds exactly one value fewer.
			if got, want := len(args), len(singleArgs)-1; got != want {
				t.Fatalf("%s scoped=%v: args=%d, want %d (each value bound once)", tc.provider, scoped, got, want)
			}
			limitArg := fmt.Sprintf("$%d", len(args))
			if strings.Contains(query, "= ANY(ARRAY[") {
				t.Fatalf("%s: provider must not be an array predicate on the page index:\n%s", tc.provider, query)
			}
			branches := strings.Split(query, "UNION ALL")
			if len(branches) != len(tc.kinds) {
				t.Fatalf("%s: branches=%d, want %d:\n%s", tc.provider, len(branches), len(tc.kinds), query)
			}
			for i, kind := range tc.kinds {
				branch := branches[i]
				for _, want := range []string{
					"FROM graph_node_owner AS owner",
					"owner.winning_row->>'collector_kind' = '" + kind + "'",
					"fact.fact_id = owner.winning_row->>'source_fact_id'",
					"generation.status = 'active'",
					"fact.is_tombstone = FALSE",
					"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key'",
					"(owner.winning_row->>'resource_type', owner.uid) > (",
					"ORDER BY owner.winning_row->>'resource_type', owner.uid",
					"LIMIT " + limitArg,
				} {
					if !strings.Contains(branch, want) {
						t.Errorf("%s scoped=%v branch %d missing %q:\n%s", tc.provider, scoped, i, want, branch)
					}
				}
				if scoped && !strings.Contains(branch, "scope.source_key = ANY(") {
					t.Errorf("%s branch %d lost the caller grant:\n%s", tc.provider, i, branch)
				}
			}
			trimmed := strings.TrimSpace(query)
			if !strings.HasSuffix(trimmed, "ORDER BY page.resource_type, page.uid\nLIMIT "+limitArg) {
				t.Fatalf("%s: merged page must re-order and bound by the keyset:\n%s", tc.provider, query)
			}
		}
	}
}

// TestBuildCloudResourceIdentityListQueryKeepsSingleKindProviderShape pins
// that a provider with one collector kind keeps the single ordered scan with
// a bound value (the 344 methodology-contract variants hash that shape).
func TestBuildCloudResourceIdentityListQueryKeepsSingleKindProviderShape(t *testing.T) {
	t.Parallel()

	query, args := buildCloudResourceIdentityListQuery(CloudResourceListPageFilter{
		Provider:  "oracle",
		Limit:     11,
		AllScopes: true,
	})
	if strings.Contains(query, "UNION ALL") {
		t.Fatalf("single-kind provider must not split into branches:\n%s", query)
	}
	if !strings.Contains(query, "owner.winning_row->>'collector_kind' = $1") || args[0] != "oracle" {
		t.Fatalf("single-kind provider must bind its value: args=%#v\n%s", args, query)
	}
}
