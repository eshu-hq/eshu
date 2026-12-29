// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"reflect"
	"testing"

	contractmaintobligationx "github.com/eshu-hq/eshu/go/internal/contract/maint/obligation"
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
		HoldCatalogChanged,
		HoldNoMemoBaseline,
		HoldClosureTooDeep,
		HoldFactLoadBudgetExceeded,
		DefaultActivationLease,
		DefaultActivationPollInterval,
		DefaultActivationWorkers,
		OutcomeCompleted,
		OutcomePhaseNotReady,
		OutcomeWorkPending,
		OutcomeObsolete,
		OutcomeNotOwner,
		OutcomeMissing,
		OutcomeInapplicable,
		ErrLeaseLost,
		ErrFinalizeLockTimeout,
		ErrInapplicable,
		ErrCatalogChanged,
		ErrFactLoadBudgetExceeded,
		HoldReasons,
		Hold,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*HoldError)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.HoldError)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("HoldError = %v, want identical to contract HoldError = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Obligation)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.Obligation)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Obligation = %v, want identical to contract Obligation = %v", got, want)
	}
	if got, want := reflect.TypeOf((*FinalizeResult)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.FinalizeResult)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("FinalizeResult = %v, want identical to contract FinalizeResult = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CatchUpPage)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.CatchUpPage)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CatchUpPage = %v, want identical to contract CatchUpPage = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Stats)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.Stats)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Stats = %v, want identical to contract Stats = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Store)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.Store)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Store = %v, want identical to contract Store = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Maintainer)(nil)).Elem(), reflect.TypeOf((*contractmaintobligationx.Maintainer)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Maintainer = %v, want identical to contract Maintainer = %v", got, want)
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
	if got, want := any(ErrLeaseLost), any(contractmaintobligationx.ErrLeaseLost); !sameValue(got, want) {
		t.Errorf("ErrLeaseLost = %v, want identical to contract ErrLeaseLost = %v", got, want)
	}
	if got, want := any(ErrFinalizeLockTimeout), any(contractmaintobligationx.ErrFinalizeLockTimeout); !sameValue(got, want) {
		t.Errorf("ErrFinalizeLockTimeout = %v, want identical to contract ErrFinalizeLockTimeout = %v", got, want)
	}
	if got, want := any(ErrInapplicable), any(contractmaintobligationx.ErrInapplicable); !sameValue(got, want) {
		t.Errorf("ErrInapplicable = %v, want identical to contract ErrInapplicable = %v", got, want)
	}
	if got, want := any(ErrCatalogChanged), any(contractmaintobligationx.ErrCatalogChanged); !sameValue(got, want) {
		t.Errorf("ErrCatalogChanged = %v, want identical to contract ErrCatalogChanged = %v", got, want)
	}
	if got, want := any(ErrFactLoadBudgetExceeded), any(contractmaintobligationx.ErrFactLoadBudgetExceeded); !sameValue(got, want) {
		t.Errorf("ErrFactLoadBudgetExceeded = %v, want identical to contract ErrFactLoadBudgetExceeded = %v", got, want)
	}
	if got, want := any(HoldReasons), any(contractmaintobligationx.HoldReasons); !sameValue(got, want) {
		t.Errorf("HoldReasons = %v, want identical to contract HoldReasons = %v", got, want)
	}
	if got, want := any(Hold), any(contractmaintobligationx.Hold); !sameValue(got, want) {
		t.Errorf("Hold = %v, want identical to contract Hold = %v", got, want)
	}
	if got, want := any(HoldFactLoadBudgetExceeded), any(contractmaintobligationx.HoldFactLoadBudgetExceeded); !sameValue(got, want) {
		t.Errorf("HoldFactLoadBudgetExceeded = %v, want identical to contract HoldFactLoadBudgetExceeded = %v", got, want)
	}
	if got, want := any(DefaultActivationPollInterval), any(contractmaintobligationx.DefaultActivationPollInterval); !sameValue(got, want) {
		t.Errorf("DefaultActivationPollInterval = %v, want identical to contract DefaultActivationPollInterval = %v", got, want)
	}
}
