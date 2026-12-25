// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"testing"

	sdkobservability "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/observability"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/telemetry/contract/observability",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/observability",
		Pins: map[string]sdklockstep.Pin{
			"SpanGrafanaFetch":           {Local: SpanGrafanaFetch, SDK: sdkobservability.SpanGrafanaFetch, Want: "grafana.fetch"},
			"SpanGrafanaObserve":         {Local: SpanGrafanaObserve, SDK: sdkobservability.SpanGrafanaObserve, Want: "grafana.observe"},
			"SpanLokiFetch":              {Local: SpanLokiFetch, SDK: sdkobservability.SpanLokiFetch, Want: "loki.fetch"},
			"SpanLokiObserve":            {Local: SpanLokiObserve, SDK: sdkobservability.SpanLokiObserve, Want: "loki.observe"},
			"SpanPrometheusMimirFetch":   {Local: SpanPrometheusMimirFetch, SDK: sdkobservability.SpanPrometheusMimirFetch, Want: "prometheus_mimir.fetch"},
			"SpanPrometheusMimirObserve": {Local: SpanPrometheusMimirObserve, SDK: sdkobservability.SpanPrometheusMimirObserve, Want: "prometheus_mimir.observe"},
			"SpanTempoFetch":             {Local: SpanTempoFetch, SDK: sdkobservability.SpanTempoFetch, Want: "tempo.fetch"},
			"SpanTempoObserve":           {Local: SpanTempoObserve, SDK: sdkobservability.SpanTempoObserve, Want: "tempo.observe"},
		},
	})
}
