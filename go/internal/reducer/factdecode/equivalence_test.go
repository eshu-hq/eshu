// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factdecode

import (
	"reflect"
	"testing"

	contractfactdecodex "github.com/eshu-hq/eshu/go/internal/contract/fact/decode"
)

var (
	_ = NewFactDecodeError
	_ = PartitionDecodeFailures
	_ = QuarantinedAttributeShapeFact
	_ = AttributeShapeAsFactDecodeError
	_ = BlankIdentityError
	_ = DedupeQuarantined
	_ = InputInvalidSubSignals
	_ = RecordQuarantinedFacts
	_ = WithQuarantineWriter
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "QuarantinedFact", want: reflect.TypeOf((*QuarantinedFact)(nil)).Elem()},
		{name: "QuarantinedFactRecord", want: reflect.TypeOf((*QuarantinedFactRecord)(nil)).Elem()},
		{name: "QuarantinedFactWriter", want: reflect.TypeOf((*QuarantinedFactWriter)(nil)).Elem()},
		{name: "FactDecodeError", want: reflect.TypeOf((*FactDecodeError)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ErrBlankIdentity,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*QuarantinedFact)(nil)).Elem(), reflect.TypeOf((*contractfactdecodex.QuarantinedFact)(nil)).Elem(); got != want {
		t.Errorf("QuarantinedFact = %v, want identical to contract QuarantinedFact = %v", got, want)
	}
	if got, want := reflect.TypeOf((*QuarantinedFactRecord)(nil)).Elem(), reflect.TypeOf((*contractfactdecodex.QuarantinedFactRecord)(nil)).Elem(); got != want {
		t.Errorf("QuarantinedFactRecord = %v, want identical to contract QuarantinedFactRecord = %v", got, want)
	}
	if got, want := reflect.TypeOf((*QuarantinedFactWriter)(nil)).Elem(), reflect.TypeOf((*contractfactdecodex.QuarantinedFactWriter)(nil)).Elem(); got != want {
		t.Errorf("QuarantinedFactWriter = %v, want identical to contract QuarantinedFactWriter = %v", got, want)
	}
}
