// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import (
	"reflect"
	"testing"

	contractvaluecleanupx "github.com/eshu-hq/eshu/go/internal/contract/code/value/cleanup"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "MaintenanceGate", want: reflect.TypeOf((*MaintenanceGate)(nil)).Elem()},
		{name: "CurrentGeneration", want: reflect.TypeOf((*CurrentGeneration)(nil)).Elem()},
		{name: "CurrentGenerationReader", want: reflect.TypeOf((*CurrentGenerationReader)(nil)).Elem()},
		{name: "TaintStaleEvidenceRetractor", want: reflect.TypeOf((*TaintStaleEvidenceRetractor)(nil)).Elem()},
		{name: "InterprocStaleEvidenceRetractor", want: reflect.TypeOf((*InterprocStaleEvidenceRetractor)(nil)).Elem()},
		{name: "RunnerConfig", want: reflect.TypeOf((*RunnerConfig)(nil)).Elem()},
		{name: "Result", want: reflect.TypeOf((*Result)(nil)).Elem()},
		{name: "Runner", want: reflect.TypeOf((*Runner)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		LoopCodeValueFlowStaleCleanup,
		ErrCurrentGenerationsRequired,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*CurrentGeneration)(nil)).Elem(), reflect.TypeOf((*contractvaluecleanupx.CurrentGeneration)(nil)).Elem(); got != want {
		t.Errorf("CurrentGeneration = %v, want identical to contract CurrentGeneration = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CurrentGenerationReader)(nil)).Elem(), reflect.TypeOf((*contractvaluecleanupx.CurrentGenerationReader)(nil)).Elem(); got != want {
		t.Errorf("CurrentGenerationReader = %v, want identical to contract CurrentGenerationReader = %v", got, want)
	}
}
