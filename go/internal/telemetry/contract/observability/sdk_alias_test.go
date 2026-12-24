// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"testing"

	sdkobservability "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/observability"
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic observability span literals from base commit 93fdea6fba
	// alongside SDK alias-identity checks.
	literals := []struct {
		name string
		got  string
		sdk  string
		want string
	}{
		{"SpanGrafanaFetch", SpanGrafanaFetch, sdkobservability.SpanGrafanaFetch, "grafana.fetch"},
		{"SpanGrafanaObserve", SpanGrafanaObserve, sdkobservability.SpanGrafanaObserve, "grafana.observe"},
		{"SpanLokiFetch", SpanLokiFetch, sdkobservability.SpanLokiFetch, "loki.fetch"},
		{"SpanLokiObserve", SpanLokiObserve, sdkobservability.SpanLokiObserve, "loki.observe"},
		{"SpanPrometheusMimirFetch", SpanPrometheusMimirFetch, sdkobservability.SpanPrometheusMimirFetch, "prometheus_mimir.fetch"},
		{"SpanPrometheusMimirObserve", SpanPrometheusMimirObserve, sdkobservability.SpanPrometheusMimirObserve, "prometheus_mimir.observe"},
		{"SpanTempoFetch", SpanTempoFetch, sdkobservability.SpanTempoFetch, "tempo.fetch"},
		{"SpanTempoObserve", SpanTempoObserve, sdkobservability.SpanTempoObserve, "tempo.observe"},
	}
	for _, tc := range literals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}
}
