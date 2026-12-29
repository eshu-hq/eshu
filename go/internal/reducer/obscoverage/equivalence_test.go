// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"reflect"
	"testing"
)

var (
	_ = BuildObservabilityCoverageDecisionsWithSiblings
	_ = ExtractObservabilityCoverageEdgeRowsWithSiblings
	_ = MaterializationDomainDefinition
	_ = ObservabilityCoverageEvidenceSource
	_ = ExtractObservabilityTopologyRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ObservabilityCoverageCorrelationOutcome", want: reflect.TypeOf((*ObservabilityCoverageCorrelationOutcome)(nil)).Elem()},
		{name: "ObservabilityCoverageCorrelationDecision", want: reflect.TypeOf((*ObservabilityCoverageCorrelationDecision)(nil)).Elem()},
		{name: "ObservabilityCoverageCorrelationWrite", want: reflect.TypeOf((*ObservabilityCoverageCorrelationWrite)(nil)).Elem()},
		{name: "ObservabilityCoverageCorrelationWriteResult", want: reflect.TypeOf((*ObservabilityCoverageCorrelationWriteResult)(nil)).Elem()},
		{name: "ObservabilityCoverageCorrelationWriter", want: reflect.TypeOf((*ObservabilityCoverageCorrelationWriter)(nil)).Elem()},
		{name: "ObservabilityAssetsProjector", want: reflect.TypeOf((*ObservabilityAssetsProjector)(nil)).Elem()},
		{name: "ObservabilityCoverageCorrelationHandler", want: reflect.TypeOf((*ObservabilityCoverageCorrelationHandler)(nil)).Elem()},
		{name: "PostgresObservabilityCoverageCorrelationWriter", want: reflect.TypeOf((*PostgresObservabilityCoverageCorrelationWriter)(nil)).Elem()},
		{name: "ObservabilityCoverageEdgeWriter", want: reflect.TypeOf((*ObservabilityCoverageEdgeWriter)(nil)).Elem()},
		{name: "ObservabilityCoverageMaterializationHandler", want: reflect.TypeOf((*ObservabilityCoverageMaterializationHandler)(nil)).Elem()},
		{name: "ObservabilityTopologyWriter", want: reflect.TypeOf((*ObservabilityTopologyWriter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ObservabilityCoverageExact,
		ObservabilityCoverageDerived,
		ObservabilityCoverageAmbiguous,
		ObservabilityCoverageUnresolved,
		ObservabilityCoverageStale,
		ObservabilityCoverageRejected,
		ObservabilityCoverageDrifted,
		ObservabilityCoveragePermissionHidden,
		ObservabilityCoverageNodesNotReadyFailureClass,
		AWSCoverageMaterializationBinding,
		ObservabilityCoverageCorrelationBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
