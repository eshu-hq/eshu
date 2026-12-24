// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"testing"

	sdktelemetrycontract "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic telemetry contract literals from base commit 93fdea6fba
	// alongside SDK alias-identity checks.
	literals := []struct {
		name string
		got  string
		sdk  string
		want string
	}{
		{"CollectorRunOutcomeSuccess", CollectorRunOutcomeSuccess, sdktelemetrycontract.CollectorRunOutcomeSuccess, "success"},
		{"ExtensionResultStateComplete", ExtensionResultStateComplete, sdktelemetrycontract.ExtensionResultStateComplete, "complete"},
		{"SpanSecurityAlertFetch", SpanSecurityAlertFetch, sdktelemetrycontract.SpanSecurityAlertFetch, "security_alert.fetch"},
		{"SpanCollectorSnapshotStage", SpanCollectorSnapshotStage, sdktelemetrycontract.SpanCollectorSnapshotStage, "collector.snapshot_stage"},
		{"MetricDimensionStage", MetricDimensionStage, sdktelemetrycontract.MetricDimensionStage, "stage"},
		{"MetricDimensionLanguage", MetricDimensionLanguage, sdktelemetrycontract.MetricDimensionLanguage, "language"},
	}
	for _, tc := range literals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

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
