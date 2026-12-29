// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package value

import (
	"reflect"
	"testing"

	contractcodevaluex "github.com/eshu-hq/eshu/go/internal/contract/code/value"
)

var (
	_ = NewFixpointCache
	_ = SolveProgramIncremental
	_ = SolveProgramIncrementalDurable
	_ = SolveSnapshotIncrementalDurable
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ProgramInput", want: reflect.TypeOf((*ProgramInput)(nil)).Elem()},
		{name: "CallEdge", want: reflect.TypeOf((*CallEdge)(nil)).Elem()},
		{name: "ProgramAssemblyStats", want: reflect.TypeOf((*ProgramAssemblyStats)(nil)).Elem()},
		{name: "BackfillStateMarker", want: reflect.TypeOf((*BackfillStateMarker)(nil)).Elem()},
		{name: "GraphCloudSinkTargetLoader", want: reflect.TypeOf((*GraphCloudSinkTargetLoader)(nil)).Elem()},
		{name: "FixpointCache", want: reflect.TypeOf((*FixpointCache)(nil)).Elem()},
		{name: "FixpointCacheStats", want: reflect.TypeOf((*FixpointCacheStats)(nil)).Elem()},
		{name: "FixpointComponentStore", want: reflect.TypeOf((*FixpointComponentStore)(nil)).Elem()},
		{name: "FunctionSummarySnapshotLoader", want: reflect.TypeOf((*FunctionSummarySnapshotLoader)(nil)).Elem()},
		{name: "FunctionSourceSnapshotLoader", want: reflect.TypeOf((*FunctionSourceSnapshotLoader)(nil)).Elem()},
		{name: "FunctionGraphIDSnapshotLoader", want: reflect.TypeOf((*FunctionGraphIDSnapshotLoader)(nil)).Elem()},
		{name: "CloudSinkTarget", want: reflect.TypeOf((*CloudSinkTarget)(nil)).Elem()},
		{name: "FunctionCloudSinkTargetLoader", want: reflect.TypeOf((*FunctionCloudSinkTargetLoader)(nil)).Elem()},
		{name: "FixpointEvidenceLoader", want: reflect.TypeOf((*FixpointEvidenceLoader)(nil)).Elem()},
		{name: "FixpointProjectionResult", want: reflect.TypeOf((*FixpointProjectionResult)(nil)).Elem()},
		{name: "FixpointEvidenceProjector", want: reflect.TypeOf((*FixpointEvidenceProjector)(nil)).Elem()},
		{name: "GraphQueryRunner", want: reflect.TypeOf((*GraphQueryRunner)(nil)).Elem()},
		{name: "ProgramInputLoader", want: reflect.TypeOf((*ProgramInputLoader)(nil)).Elem()},
		{name: "ProgramAssemblyRunnerConfig", want: reflect.TypeOf((*ProgramAssemblyRunnerConfig)(nil)).Elem()},
		{name: "ProgramAssemblyResult", want: reflect.TypeOf((*ProgramAssemblyResult)(nil)).Elem()},
		{name: "ProgramAssemblyRunner", want: reflect.TypeOf((*ProgramAssemblyRunner)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		CloudSinkWorkloadRowsCypher,
		CloudSinkTargetsByPairCypher,
		BuildProgram,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*ProgramInput)(nil)).Elem(), reflect.TypeOf((*contractcodevaluex.ProgramInput)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("ProgramInput = %v, want identical to contract ProgramInput = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CallEdge)(nil)).Elem(), reflect.TypeOf((*contractcodevaluex.CallEdge)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CallEdge = %v, want identical to contract CallEdge = %v", got, want)
	}
	if got, want := reflect.TypeOf((*ProgramAssemblyStats)(nil)).Elem(), reflect.TypeOf((*contractcodevaluex.ProgramAssemblyStats)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("ProgramAssemblyStats = %v, want identical to contract ProgramAssemblyStats = %v", got, want)
	}
}

func sameValue(got, want any) bool {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	if gv.Kind() == reflect.Func || wv.Kind() == reflect.Func {
		return gv.Kind() == wv.Kind() && gv.Pointer() == wv.Pointer()
	}
	return reflect.DeepEqual(got, want)
}

func TestContractAliasValueEquivalence(t *testing.T) {
	if got, want := any(BuildProgram), any(contractcodevaluex.BuildProgram); !sameValue(got, want) {
		t.Errorf("BuildProgram = %v, want identical to contract BuildProgram = %v", got, want)
	}
}
