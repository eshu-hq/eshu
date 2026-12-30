// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func metricCounterValue(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	metricName string,
	attrKey string,
	attrValue string,
) int64 {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want Sum[int64]", metricName, m.Data)
			}
			for _, pt := range sum.DataPoints {
				for _, attr := range pt.Attributes.ToSlice() {
					if string(attr.Key) == attrKey && attr.Value.AsString() == attrValue {
						return pt.Value
					}
				}
			}
		}
	}
	return 0
}
