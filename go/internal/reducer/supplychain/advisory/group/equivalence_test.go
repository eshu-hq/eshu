// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"reflect"
	"testing"

	contractcontractadvisoryx "github.com/eshu-hq/eshu/go/internal/contract/advisory"
)

var (
	_ = Definition
	_ = BuildGroup
	_ = ExactImageDigest
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "WinnerRow", want: reflect.TypeOf((*WinnerRow)(nil)).Elem()},
		{name: "WinnersFullSweepState", want: reflect.TypeOf((*WinnersFullSweepState)(nil)).Elem()},
		{name: "WinnersReader", want: reflect.TypeOf((*WinnersReader)(nil)).Elem()},
		{name: "Writer", want: reflect.TypeOf((*Writer)(nil)).Elem()},
		{name: "ImpactWriter", want: reflect.TypeOf((*ImpactWriter)(nil)).Elem()},
		{name: "Handler", want: reflect.TypeOf((*Handler)(nil)).Elem()},
		{name: "Edge", want: reflect.TypeOf((*Edge)(nil)).Elem()},
		{name: "Group", want: reflect.TypeOf((*Group)(nil)).Elem()},
		{name: "WriteStats", want: reflect.TypeOf((*WriteStats)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		EntityKeyPrefix,
		WinnersWatermarkNotReadyFailureClass,
		WinnersWatermarkStaleFailureClass,
		PayloadKeyFirstUnderlyingDataAt,
		AdvisoryOriginNVD,
		AdvisoryOriginGHSA,
		AdvisoryOriginOther,
		EntityKey,
		GroupIDFromEntityKey,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*WinnerRow)(nil)).Elem(), reflect.TypeOf((*contractcontractadvisoryx.WinnerRow)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("WinnerRow = %v, want identical to contract WinnerRow = %v", got, want)
	}
	if got, want := reflect.TypeOf((*WinnersFullSweepState)(nil)).Elem(), reflect.TypeOf((*contractcontractadvisoryx.WinnersFullSweepState)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("WinnersFullSweepState = %v, want identical to contract WinnersFullSweepState = %v", got, want)
	}
	if got, want := reflect.TypeOf((*WinnersReader)(nil)).Elem(), reflect.TypeOf((*contractcontractadvisoryx.WinnersReader)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("WinnersReader = %v, want identical to contract WinnersReader = %v", got, want)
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
	if got, want := any(EntityKey), any(contractcontractadvisoryx.EntityKey); !sameValue(got, want) {
		t.Errorf("EntityKey = %v, want identical to contract EntityKey = %v", got, want)
	}
	if got, want := any(GroupIDFromEntityKey), any(contractcontractadvisoryx.GroupIDFromEntityKey); !sameValue(got, want) {
		t.Errorf("GroupIDFromEntityKey = %v, want identical to contract GroupIDFromEntityKey = %v", got, want)
	}
	if got, want := any(WinnersWatermarkNotReadyFailureClass), any(contractcontractadvisoryx.WinnersWatermarkNotReadyFailureClass); !sameValue(got, want) {
		t.Errorf("WinnersWatermarkNotReadyFailureClass = %v, want identical to contract WinnersWatermarkNotReadyFailureClass = %v", got, want)
	}
}
