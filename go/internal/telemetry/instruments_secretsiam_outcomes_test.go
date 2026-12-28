// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestSecretsIAMAWSIdentityOutcomesRegistered proves the direct AWS
// identity outcome counter is wired into NewInstruments and emits only the
// bounded outcome label, so the secrets/IAM trust-chain handler's direct
// (no-Vault) IRSA signal cannot silently go missing or widen cardinality.
func TestSecretsIAMAWSIdentityOutcomesRegistered(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("secretsiam-outcomes"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SecretsIAMAWSIdentityOutcomes == nil {
		t.Fatal("SecretsIAMAWSIdentityOutcomes is nil after NewInstruments")
	}

	ctx := context.Background()
	inst.SecretsIAMAWSIdentityOutcomes.Add(ctx, 2, metric.WithAttributes(AttrOutcome("direct_exact")))
	inst.SecretsIAMAWSIdentityOutcomes.Add(ctx, 1, metric.WithAttributes(AttrOutcome("missing_iam_principal")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_secrets_iam_aws_identity_outcomes_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range sum.DataPoints {
				for _, kv := range point.Attributes.ToSlice() {
					if string(kv.Key) != MetricDimensionOutcome {
						t.Fatalf("unexpected label %q on secrets/IAM AWS identity outcomes counter", kv.Key)
					}
					got[kv.Value.AsString()] += point.Value
				}
			}
		}
	}
	want := map[string]int64{"direct_exact": 2, "missing_iam_principal": 1}
	if len(got) != len(want) {
		t.Fatalf("outcomes = %v, want %v", got, want)
	}
	for outcome, wantValue := range want {
		if got[outcome] != wantValue {
			t.Fatalf("outcome %q = %d, want %d (all %v)", outcome, got[outcome], wantValue, got)
		}
	}
}
