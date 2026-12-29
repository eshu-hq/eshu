// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"errors"
	"reflect"
	"testing"
)

var (
	_ = HoldReasons
	_ = Hold
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "HoldError", want: reflect.TypeOf((*HoldError)(nil)).Elem()},
		{name: "Obligation", want: reflect.TypeOf((*Obligation)(nil)).Elem()},
		{name: "FinalizeResult", want: reflect.TypeOf((*FinalizeResult)(nil)).Elem()},
		{name: "CatchUpPage", want: reflect.TypeOf((*CatchUpPage)(nil)).Elem()},
		{name: "Stats", want: reflect.TypeOf((*Stats)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "Maintainer", want: reflect.TypeOf((*Maintainer)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		HoldCatalogChanged,
		HoldNoMemoBaseline,
		HoldClosureTooDeep,
		HoldFactLoadBudgetExceeded,
		DefaultActivationLease,
		DefaultActivationPollInterval,
		DefaultActivationWorkers,
		ErrLeaseLost,
		ErrFinalizeLockTimeout,
		ErrInapplicable,
		ErrCatalogChanged,
		ErrFactLoadBudgetExceeded,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestHoldReasonsAndHold(t *testing.T) {
	reasons := HoldReasons()
	if len(reasons) != 4 {
		t.Fatalf("HoldReasons = %v, want 4 closed reasons", reasons)
	}
	found := false
	for _, reason := range reasons {
		if reason == HoldCatalogChanged {
			found = true
		}
	}
	if !found {
		t.Fatalf("HoldReasons %v missing %q", reasons, HoldCatalogChanged)
	}
	cause := errors.New("boom")
	held := Hold(HoldCatalogChanged, cause)
	var holdErr *HoldError
	if !errors.As(held, &holdErr) {
		t.Fatalf("Hold(%q) = %v, want a *HoldError", HoldCatalogChanged, held)
	}
	if got := Hold("__unknown_reason__", cause); got != cause {
		t.Fatalf("Hold with unknown reason = %v, want the cause unchanged", got)
	}
}
