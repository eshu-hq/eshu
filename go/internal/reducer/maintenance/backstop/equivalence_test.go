// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"reflect"
	"testing"

	contractmaintbackstopx "github.com/eshu-hq/eshu/go/internal/contract/maint/backstop"
)

var _ = DetectPartitionDrift

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Partition", want: reflect.TypeOf((*Partition)(nil)).Elem()},
		{name: "DriftCandidate", want: reflect.TypeOf((*DriftCandidate)(nil)).Elem()},
		{name: "CorpusState", want: reflect.TypeOf((*CorpusState)(nil)).Elem()},
		{name: "WindowSnapshot", want: reflect.TypeOf((*WindowSnapshot)(nil)).Elem()},
		{name: "RepairResult", want: reflect.TypeOf((*RepairResult)(nil)).Elem()},
		{name: "LeaseStore", want: reflect.TypeOf((*LeaseStore)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "Config", want: reflect.TypeOf((*Config)(nil)).Elem()},
		{name: "MaintenanceGate", want: reflect.TypeOf((*MaintenanceGate)(nil)).Elem()},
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
		DefaultShardCount,
		DefaultWindowLimit,
		DefaultPollInterval,
		DefaultWorkers,
		DefaultLeaseTTL,
		LeaseDomain,
		ErrLeaseLost,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*Partition)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.Partition)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Partition = %v, want identical to contract Partition = %v", got, want)
	}
	if got, want := reflect.TypeOf((*DriftCandidate)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.DriftCandidate)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("DriftCandidate = %v, want identical to contract DriftCandidate = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CorpusState)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.CorpusState)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CorpusState = %v, want identical to contract CorpusState = %v", got, want)
	}
	if got, want := reflect.TypeOf((*WindowSnapshot)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.WindowSnapshot)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("WindowSnapshot = %v, want identical to contract WindowSnapshot = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RepairResult)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.RepairResult)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("RepairResult = %v, want identical to contract RepairResult = %v", got, want)
	}
	if got, want := reflect.TypeOf((*LeaseStore)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.LeaseStore)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("LeaseStore = %v, want identical to contract LeaseStore = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Store)(nil)).Elem(), reflect.TypeOf((*contractmaintbackstopx.Store)(nil)).Elem(); !sameValue(got, want) {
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
	if got, want := any(ErrLeaseLost), any(contractmaintbackstopx.ErrLeaseLost); !sameValue(got, want) {
		t.Errorf("ErrLeaseLost = %v, want identical to contract ErrLeaseLost = %v", got, want)
	}
	if got, want := any(DefaultPollInterval), any(contractmaintbackstopx.DefaultPollInterval); !sameValue(got, want) {
		t.Errorf("DefaultPollInterval = %v, want identical to contract DefaultPollInterval = %v", got, want)
	}
}
