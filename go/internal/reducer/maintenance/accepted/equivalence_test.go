// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package accepted

import (
	"reflect"
	"testing"

	contractmaintacceptedx "github.com/eshu-hq/eshu/go/internal/contract/maint/accepted"
)

var (
	_ = IncompleteScopeIDs
	_ = GateOnActive
	_ = GatePrefetchOnActive
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RelationshipGenerationActiveLookup", want: reflect.TypeOf((*RelationshipGenerationActiveLookup)(nil)).Elem()},
		{name: "RelationshipGenerationsCompleteLookup", want: reflect.TypeOf((*RelationshipGenerationsCompleteLookup)(nil)).Elem()},
		{name: "RelationshipGenerationsIncompleteScopesLookup", want: reflect.TypeOf((*RelationshipGenerationsIncompleteScopesLookup)(nil)).Elem()},
		{name: "Lookup", want: reflect.TypeOf((*Lookup)(nil)).Elem()},
		{name: "Prefetch", want: reflect.TypeOf((*Prefetch)(nil)).Elem()},
	}
	for _, tt := range tests {
		// Func-type aliases are unnamed in reflection; named types must match.
		if tt.want.Kind() != reflect.Func && tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*RelationshipGenerationActiveLookup)(nil)).Elem(), reflect.TypeOf((*contractmaintacceptedx.RelationshipGenerationActiveLookup)(nil)).Elem(); got != want {
		t.Errorf("RelationshipGenerationActiveLookup = %v, want identical to contract RelationshipGenerationActiveLookup = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RelationshipGenerationsCompleteLookup)(nil)).Elem(), reflect.TypeOf((*contractmaintacceptedx.RelationshipGenerationsCompleteLookup)(nil)).Elem(); got != want {
		t.Errorf("RelationshipGenerationsCompleteLookup = %v, want identical to contract RelationshipGenerationsCompleteLookup = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RelationshipGenerationsIncompleteScopesLookup)(nil)).Elem(), reflect.TypeOf((*contractmaintacceptedx.RelationshipGenerationsIncompleteScopesLookup)(nil)).Elem(); got != want {
		t.Errorf("RelationshipGenerationsIncompleteScopesLookup = %v, want identical to contract RelationshipGenerationsIncompleteScopesLookup = %v", got, want)
	}
}
