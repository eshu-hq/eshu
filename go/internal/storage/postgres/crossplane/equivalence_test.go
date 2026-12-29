// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"reflect"
	"testing"
)

var (
	_ = NewCrossplaneCompositionTargetStore
	_ = NewCrossplaneRedriveTargetLedgerStore
	_ = NewCrossplaneRedriveStateStore
	_ = QueryCrossplaneRedriveTargetScopes
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CrossplaneCompositionTargetStore", want: reflect.TypeOf((*CrossplaneCompositionTargetStore)(nil)).Elem()},
		{name: "CrossplaneRedriveTargetLedgerStore", want: reflect.TypeOf((*CrossplaneRedriveTargetLedgerStore)(nil)).Elem()},
		{name: "CrossplaneRedriveClaim", want: reflect.TypeOf((*CrossplaneRedriveClaim)(nil)).Elem()},
		{name: "CrossplaneRedriveStateStore", want: reflect.TypeOf((*CrossplaneRedriveStateStore)(nil)).Elem()},
		{name: "CrossplaneRedriveSweepResult", want: reflect.TypeOf((*CrossplaneRedriveSweepResult)(nil)).Elem()},
		{name: "CrossplaneRedriveIntentReplayer", want: reflect.TypeOf((*CrossplaneRedriveIntentReplayer)(nil)).Elem()},
		{name: "CrossplaneSatisfiedByRedriveSweeper", want: reflect.TypeOf((*CrossplaneSatisfiedByRedriveSweeper)(nil)).Elem()},
		{name: "CrossplaneRedriveTargetScope", want: reflect.TypeOf((*CrossplaneRedriveTargetScope)(nil)).Elem()},
		{name: "CrossplaneRedriveTargetPage", want: reflect.TypeOf((*CrossplaneRedriveTargetPage)(nil)).Elem()},
		{name: "CrossplaneRedriveDeltaBaseTargetLister", want: reflect.TypeOf((*CrossplaneRedriveDeltaBaseTargetLister)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ListCrossplaneCompositionRedriveTargetScopesQuery,
		ListCrossplaneRedriveTargetScopesQuery,
		CrossplaneRedriveDeltaBaseGenerationParam,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
