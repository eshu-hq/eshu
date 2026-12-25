// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"testing"

	sdktelemetrycontract "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/telemetry/contract",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract",
		PeerPartitionPkgs: []string{
			"github.com/eshu-hq/eshu/go/internal/telemetry",
		},
		Pins: sdklockstep.MergePins(t, sdkAliasMetricPins(), sdkAliasSpanPins()),
	})

	stageAttr := AttrStage("discover")
	if stageAttr != sdktelemetrycontract.AttrStage("discover") ||
		string(stageAttr.Key) != "stage" ||
		stageAttr.Value.AsString() != "discover" {
		t.Fatalf("AttrStage() = %+v, want stage=discover", stageAttr)
	}
	langAttr := AttrLanguage("go")
	if langAttr != sdktelemetrycontract.AttrLanguage("go") ||
		string(langAttr.Key) != "language" ||
		langAttr.Value.AsString() != "go" {
		t.Fatalf("AttrLanguage() = %+v, want language=go", langAttr)
	}
}
