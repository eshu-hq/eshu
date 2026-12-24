// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"testing"

	sdktelemetrycontract "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if CollectorRunOutcomeSuccess != sdktelemetrycontract.CollectorRunOutcomeSuccess ||
		ExtensionResultStateComplete != sdktelemetrycontract.ExtensionResultStateComplete ||
		SpanSecurityAlertFetch != sdktelemetrycontract.SpanSecurityAlertFetch {
		t.Fatal("telemetry contract constant alias diverged from pinned runtimecontract SDK")
	}
	if AttrStage("discover") != sdktelemetrycontract.AttrStage("discover") ||
		AttrLanguage("go") != sdktelemetrycontract.AttrLanguage("go") {
		t.Fatal("telemetry contract attr helper alias diverged from pinned runtimecontract SDK")
	}
}
