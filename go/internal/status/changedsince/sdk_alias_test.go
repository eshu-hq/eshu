// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package changedsince

import (
	"testing"

	sdkchangedsince "github.com/eshu-hq/eshu-sdk/runtimecontract/status/changedsince"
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

	if Added != sdkchangedsince.Added || CategoryFacts != sdkchangedsince.CategoryFacts {
		t.Fatal("changedsince constant alias diverged from pinned runtimecontract SDK")
	}
	if len(Categories) != len(sdkchangedsince.Categories) ||
		(len(Categories) > 0 && Categories[0] != sdkchangedsince.Categories[0]) {
		t.Fatalf("Categories = %v, want %v", Categories, sdkchangedsince.Categories)
	}
}
