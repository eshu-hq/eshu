// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shard

import (
	"testing"

	sdkshard "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var _ *Leaf = (*sdkshard.Leaf)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/scope/org/shard",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/org/shard",
		Pins: map[string]sdklockstep.Pin{
			"Marker":                  {Local: Marker, SDK: sdkshard.Marker, Want: "#shard-"},
			"MaxDepth":                {Local: MaxDepth, SDK: sdkshard.MaxDepth, Want: 32},
			"MaxRepositories":         {Local: MaxRepositories, SDK: sdkshard.MaxRepositories, Want: 100},
			"MaxSuffixLength":         {Local: MaxSuffixLength, SDK: sdkshard.MaxSuffixLength, Want: 39},
			"RetirementFreshnessHint": {Local: RetirementFreshnessHint, SDK: sdkshard.RetirementFreshnessHint, Want: "security_alert_retired:v1"},
			"RetirementMarker":        {Local: RetirementMarker, SDK: sdkshard.RetirementMarker, Want: "#retire"},
		},
	})
}
