// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"testing"

	sdkobservability "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/observability"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if SpanGrafanaFetch != sdkobservability.SpanGrafanaFetch ||
		SpanGrafanaObserve != sdkobservability.SpanGrafanaObserve ||
		SpanLokiFetch != sdkobservability.SpanLokiFetch ||
		SpanLokiObserve != sdkobservability.SpanLokiObserve ||
		SpanPrometheusMimirFetch != sdkobservability.SpanPrometheusMimirFetch ||
		SpanPrometheusMimirObserve != sdkobservability.SpanPrometheusMimirObserve ||
		SpanTempoFetch != sdkobservability.SpanTempoFetch ||
		SpanTempoObserve != sdkobservability.SpanTempoObserve {
		t.Fatal("observability span constant alias diverged from pinned runtimecontract SDK")
	}
}
