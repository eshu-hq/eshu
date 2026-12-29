// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"reflect"
	"testing"

	contractmaintproducerx "github.com/eshu-hq/eshu/go/internal/contract/maint/producer"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Activation", want: reflect.TypeOf((*Activation)(nil)).Elem()},
		{name: "SettleResult", want: reflect.TypeOf((*SettleResult)(nil)).Elem()},
		{name: "Stats", want: reflect.TypeOf((*Stats)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "Config", want: reflect.TypeOf((*Config)(nil)).Elem()},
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
		OutcomeCompleted,
		OutcomeObsolete,
		OutcomeNotOwner,
		OutcomeMissing,
		OutcomeInapplicable,
		ErrLeaseLost,
		ErrSettleLockTimeout,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*Activation)(nil)).Elem(), reflect.TypeOf((*contractmaintproducerx.Activation)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Activation = %v, want identical to contract Activation = %v", got, want)
	}
	if got, want := reflect.TypeOf((*SettleResult)(nil)).Elem(), reflect.TypeOf((*contractmaintproducerx.SettleResult)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("SettleResult = %v, want identical to contract SettleResult = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Stats)(nil)).Elem(), reflect.TypeOf((*contractmaintproducerx.Stats)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Stats = %v, want identical to contract Stats = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Store)(nil)).Elem(), reflect.TypeOf((*contractmaintproducerx.Store)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Store = %v, want identical to contract Store = %v", got, want)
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
	if got, want := any(ErrLeaseLost), any(contractmaintproducerx.ErrLeaseLost); !sameValue(got, want) {
		t.Errorf("ErrLeaseLost = %v, want identical to contract ErrLeaseLost = %v", got, want)
	}
	if got, want := any(ErrSettleLockTimeout), any(contractmaintproducerx.ErrSettleLockTimeout); !sameValue(got, want) {
		t.Errorf("ErrSettleLockTimeout = %v, want identical to contract ErrSettleLockTimeout = %v", got, want)
	}
	if got, want := any(OutcomeInapplicable), any(contractmaintproducerx.OutcomeInapplicable); !sameValue(got, want) {
		t.Errorf("OutcomeInapplicable = %v, want identical to contract OutcomeInapplicable = %v", got, want)
	}
}
