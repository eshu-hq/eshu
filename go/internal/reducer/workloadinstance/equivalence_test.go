// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"reflect"
	"testing"
)

var (
	_ = Check
	_ = AnchorKey
	_ = ParseAnchorKey
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ProvenanceSourceKind", want: reflect.TypeOf((*ProvenanceSourceKind)(nil)).Elem()},
		{name: "ProvenanceTarget", want: reflect.TypeOf((*ProvenanceTarget)(nil)).Elem()},
		{name: "ProvenanceCandidateWorkload", want: reflect.TypeOf((*ProvenanceCandidateWorkload)(nil)).Elem()},
		{name: "ProvenanceWorkloadLookup", want: reflect.TypeOf((*ProvenanceWorkloadLookup)(nil)).Elem()},
		{name: "GraphProvenanceWorkloadLookup", want: reflect.TypeOf((*GraphProvenanceWorkloadLookup)(nil)).Elem()},
		{name: "CypherExecutor", want: reflect.TypeOf((*CypherExecutor)(nil)).Elem()},
		{name: "ProvenanceInstanceRow", want: reflect.TypeOf((*ProvenanceInstanceRow)(nil)).Elem()},
		{name: "ProvenanceInstanceWriter", want: reflect.TypeOf((*ProvenanceInstanceWriter)(nil)).Elem()},
		{name: "ProvenanceInstanceRetractCandidateLookup", want: reflect.TypeOf((*ProvenanceInstanceRetractCandidateLookup)(nil)).Elem()},
		{name: "CypherProvenanceInstanceWriter", want: reflect.TypeOf((*CypherProvenanceInstanceWriter)(nil)).Elem()},
		{name: "GraphQueryRunner", want: reflect.TypeOf((*GraphQueryRunner)(nil)).Elem()},
		{name: "GraphExistenceLookup", want: reflect.TypeOf((*GraphExistenceLookup)(nil)).Elem()},
		{name: "Anchor", want: reflect.TypeOf((*Anchor)(nil)).Elem()},
		{name: "ExistenceLookup", want: reflect.TypeOf((*ExistenceLookup)(nil)).Elem()},
		{name: "NotReadyError", want: reflect.TypeOf((*NotReadyError)(nil)).Elem()},
		{name: "Decision", want: reflect.TypeOf((*Decision)(nil)).Elem()},
		{name: "Wait", want: reflect.TypeOf((*Wait)(nil)).Elem()},
		{name: "Evaluation", want: reflect.TypeOf((*Evaluation)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ProvenanceEvidenceSource,
		ProvenanceSourceImageBuiltFrom,
		ProvenanceSourceAppliedState,
		ProvenanceSourceImageAndApplied,
		NotReadyFailureClass,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
