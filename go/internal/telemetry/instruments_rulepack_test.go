// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"reflect"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRulePackInstrumentsRegisterAndRecord(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("rulepack-test")
	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()
	attrs := metric.WithAttributes(attribute.String("domain", "d"), attribute.String("outcome", "written"))
	inst.RulePackOutputs.Add(ctx, 2, attrs)
	inst.RulePackSkipped.Add(ctx, 1, attrs)
	inst.RulePackStageDuration.Record(ctx, 0.01, attrs)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"eshu_dp_rule_pack_outputs_total",
		"eshu_dp_rule_pack_skipped_total",
		"eshu_dp_rule_pack_stage_duration_seconds",
	} {
		if !seen[name] {
			t.Errorf("metric %s not recorded", name)
		}
	}
}

func TestInstrumentsStructExcludesRetiredAWSPilotCounters(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(Instruments{})
	for _, retired := range []string{
		"S3LogsToEdges",
		"S3LogsToSkipped",
		"EC2UsesProfileEdges",
		"EC2UsesProfileSkipped",
		"IAMInstanceProfileRoleEdges",
		"IAMInstanceProfileRoleSkipped",
		"EC2BlockDeviceKMSPostureDecisions",
		"EC2BlockDeviceKMSPostureSkipped",
		"SecurityGroupEndpointNodes",
		"IAMCanAssumeEdges",
		"S3InternetExposureDecisions",
		"S3InternetExposureSkipped",
	} {
		if _, exists := typ.FieldByName(retired); exists {
			t.Errorf("Instruments still declares retired counter %q", retired)
		}
	}
}
