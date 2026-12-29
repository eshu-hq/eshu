// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"reflect"
	"testing"
)

var (
	_ = NewStore
	_ = Insert
	_ = IsInapplicable
	_ = InsertProducerActivation
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CatchUpPage", want: reflect.TypeOf((*CatchUpPage)(nil)).Elem()},
		{name: "Stats", want: reflect.TypeOf((*Stats)(nil)).Elem()},
		{name: "State", want: reflect.TypeOf((*State)(nil)).Elem()},
		{name: "Outcome", want: reflect.TypeOf((*Outcome)(nil)).Elem()},
		{name: "Obligation", want: reflect.TypeOf((*Obligation)(nil)).Elem()},
		{name: "FinalizeResult", want: reflect.TypeOf((*FinalizeResult)(nil)).Elem()},
		{name: "Database", want: reflect.TypeOf((*Database)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "RunnerStore", want: reflect.TypeOf((*RunnerStore)(nil)).Elem()},
		{name: "ProducerState", want: reflect.TypeOf((*ProducerState)(nil)).Elem()},
		{name: "ProducerStats", want: reflect.TypeOf((*ProducerStats)(nil)).Elem()},
		{name: "ProducerOutcome", want: reflect.TypeOf((*ProducerOutcome)(nil)).Elem()},
		{name: "ProducerObligation", want: reflect.TypeOf((*ProducerObligation)(nil)).Elem()},
		{name: "ProducerSettleResult", want: reflect.TypeOf((*ProducerSettleResult)(nil)).Elem()},
		{name: "ProducerSettleTx", want: reflect.TypeOf((*ProducerSettleTx)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		StatePending,
		StateLeased,
		StateCompleted,
		StateObsolete,
		StateInapplicable,
		OutcomeCompleted,
		OutcomePhaseNotReady,
		OutcomeWorkPending,
		OutcomeObsolete,
		OutcomeNotOwner,
		OutcomeMissing,
		OutcomeInapplicable,
		WakeBatchLimit,
		WorkPendingRetryDelay,
		ProducerStatePending,
		ProducerStateLeased,
		ProducerStateCompleted,
		ProducerStateObsolete,
		ProducerStateInapplicable,
		ProducerCompleted,
		ProducerObsolete,
		ProducerNotOwner,
		ProducerMissing,
		ProducerInapplicable,
		AllStates,
		ErrLeaseLost,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
