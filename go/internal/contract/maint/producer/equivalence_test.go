// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"reflect"
	"testing"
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
