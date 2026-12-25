// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package changedsince

import (
	"slices"
	"testing"

	sdkchangedsince "github.com/eshu-hq/eshu-sdk/runtimecontract/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *Category          = (*sdkchangedsince.Category)(nil)
	_ *CategoryDelta     = (*sdkchangedsince.CategoryDelta)(nil)
	_ *Classification    = (*sdkchangedsince.Classification)(nil)
	_ *Counts            = (*sdkchangedsince.Counts)(nil)
	_ *Filter            = (*sdkchangedsince.Filter)(nil)
	_ *Summary           = (*sdkchangedsince.Summary)(nil)
	_ *UnavailableReason = (*sdkchangedsince.UnavailableReason)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/changedsince",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/changedsince",
		Pins: map[string]sdklockstep.Pin{
			"Added":                            {Local: Added, SDK: sdkchangedsince.Added, Want: "added"},
			"CategoryContentEntities":          {Local: CategoryContentEntities, SDK: sdkchangedsince.CategoryContentEntities, Want: "content_entities"},
			"CategoryDependencies":             {Local: CategoryDependencies, SDK: sdkchangedsince.CategoryDependencies, Want: "dependencies"},
			"CategoryDeployment":               {Local: CategoryDeployment, SDK: sdkchangedsince.CategoryDeployment, Want: "deployment"},
			"CategoryDocs":                     {Local: CategoryDocs, SDK: sdkchangedsince.CategoryDocs, Want: "docs"},
			"CategoryFacts":                    {Local: CategoryFacts, SDK: sdkchangedsince.CategoryFacts, Want: "facts"},
			"CategoryFiles":                    {Local: CategoryFiles, SDK: sdkchangedsince.CategoryFiles, Want: "files"},
			"CategoryIncidents":                {Local: CategoryIncidents, SDK: sdkchangedsince.CategoryIncidents, Want: "incidents"},
			"CategoryOwnership":                {Local: CategoryOwnership, SDK: sdkchangedsince.CategoryOwnership, Want: "ownership"},
			"CategoryRuntime":                  {Local: CategoryRuntime, SDK: sdkchangedsince.CategoryRuntime, Want: "runtime"},
			"CategoryVulnerabilities":          {Local: CategoryVulnerabilities, SDK: sdkchangedsince.CategoryVulnerabilities, Want: "vulnerabilities"},
			"DefaultSampleLimit":               {Local: DefaultSampleLimit, SDK: sdkchangedsince.DefaultSampleLimit, Want: 25},
			"MaxSampleLimit":                   {Local: MaxSampleLimit, SDK: sdkchangedsince.MaxSampleLimit, Want: 200},
			"MaxSampleOffset":                  {Local: MaxSampleOffset, SDK: sdkchangedsince.MaxSampleOffset, Want: 10000},
			"MaxServiceScopeCandidates":        {Local: MaxServiceScopeCandidates, SDK: sdkchangedsince.MaxServiceScopeCandidates, Want: 20},
			"Retired":                          {Local: Retired, SDK: sdkchangedsince.Retired, Want: "retired"},
			"Superseded":                       {Local: Superseded, SDK: sdkchangedsince.Superseded, Want: "superseded"},
			"UnavailableBaselineNotComparable": {Local: UnavailableBaselineNotComparable, SDK: sdkchangedsince.UnavailableBaselineNotComparable, Want: "baseline_not_comparable"},
			"UnavailableRetentionExpired":      {Local: UnavailableRetentionExpired, SDK: sdkchangedsince.UnavailableRetentionExpired, Want: "retention_expired"},
			"Unchanged":                        {Local: Unchanged, SDK: sdkchangedsince.Unchanged, Want: "unchanged"},
			"Updated":                          {Local: Updated, SDK: sdkchangedsince.Updated, Want: "updated"},
		},
	})

	wantCategories := []Category{"files", "content_entities", "facts"}
	if !slices.Equal(Categories, sdkchangedsince.Categories) || !slices.Equal(Categories, wantCategories) {
		t.Fatalf("Categories = %v (sdk=%v), want %v", Categories, sdkchangedsince.Categories, wantCategories)
	}
}
