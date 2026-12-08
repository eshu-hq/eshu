// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MetricDimensionInvariant labels
// eshu_dp_runtime_invariant_violations_total with the closed assertion name
// that failed (issue #12388). The value space is the typed Name constants in
// go/internal/invariant/names.go, never row data: no ID, path, token, or
// count reaches this label.
const MetricDimensionInvariant = "invariant"

// AttrInvariant returns an invariant attribute naming the failed assertion.
// v must be one of the closed Name constants in
// go/internal/invariant/names.go, in string form.
func AttrInvariant(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionInvariant, v)
}

// registerRuntimeInvariant appends the invariant metric dimension key
// (issue #12388).
func registerRuntimeInvariant() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionInvariant)
}

// registerRuntimeInvariantInstruments registers the runtime invariant
// violation counter of #12388 on inst. The counter stays at zero while every
// Always/Never assertion holds; each increment names one failed assertion.
func registerRuntimeInvariantInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.InvariantViolations, err = meter.Int64Counter(
		"eshu_dp_runtime_invariant_violations_total",
		metric.WithDescription("Core data-platform invariant violations caught by go/internal/invariant Always/Never assertions, by assertion name (issue #12388). Issue #12388 names the series eshu_runtime_invariant_violations_total; it is registered under the frozen eshu_dp_ prefix this contract requires."),
	); err != nil {
		return fmt.Errorf("register InvariantViolations counter: %w", err)
	}
	return nil
}

// RecordInvariantViolation counts one failed invariant assertion named name.
// A nil Instruments or an unregistered counter records nothing, so lanes
// without a built registry keep running without this signal.
func RecordInvariantViolation(ctx context.Context, inst *Instruments, name string) {
	if inst == nil || inst.InvariantViolations == nil {
		return
	}
	inst.InvariantViolations.Add(ctx, 1, metric.WithAttributes(AttrInvariant(name)))
}

// InvariantReporter returns a production violation callback for
// invariant.SetViolationReporter that counts every reported name on inst.
// Each runtime main wires one line:
//
//	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
//
// The returned function never panics; with a nil inst (or a nil counter) it
// records nothing, leaving the invariant package's structured log as the
// only signal. The context is Background: the violation carries no request
// scope, only the assertion name.
func InvariantReporter(inst *Instruments) func(name string, attrs ...any) {
	return func(name string, attrs ...any) {
		RecordInvariantViolation(context.Background(), inst, name)
	}
}
