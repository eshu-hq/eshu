// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package affected

import (
	"reflect"
	"testing"

	contractvalueaffectedx "github.com/eshu-hq/eshu/go/internal/contract/code/value/affected"
)

var (
	_ = WithRefreshSignal
	_ = ReposWithCloudCallers
	_ = ReposWithCloudCallersForWorkloads
	_ = ReposWithCloudCallersForPrincipals
	_ = ReposWithCloudCallersForResources
	_ = BeginRefreshGateEvaluation
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Runner", want: reflect.TypeOf((*Runner)(nil)).Elem()},
		{name: "RefreshGateTelemetry", want: reflect.TypeOf((*RefreshGateTelemetry)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		RefreshAffectedReposSignal,
		RefreshGateAffected,
		RefreshGateSuppressed,
		RefreshGateFailOpen,
		ShouldEmitRefresh,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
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
	if got, want := any(ShouldEmitRefresh), any(contractvalueaffectedx.ShouldEmitRefresh); !sameValue(got, want) {
		t.Errorf("ShouldEmitRefresh = %v, want identical to contract ShouldEmitRefresh = %v", got, want)
	}
}
