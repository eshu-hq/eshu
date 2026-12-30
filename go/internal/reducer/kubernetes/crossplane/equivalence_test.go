// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"reflect"
	"testing"

	contractcrossplanex "github.com/eshu-hq/eshu/go/internal/contract/crossplane/targets"
)

var (
	_ = ExtractCrossplaneSatisfiedByEdgeRows
	_ = CrossplaneSatisfiedByMaterializationDomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CompositionTargetKey", want: reflect.TypeOf((*CompositionTargetKey)(nil)).Elem()},
		{name: "CompositionTargetStore", want: reflect.TypeOf((*CompositionTargetStore)(nil)).Elem()},
		{name: "GraphQueryRunner", want: reflect.TypeOf((*GraphQueryRunner)(nil)).Elem()},
		{name: "CrossplaneSatisfiedByEdgeWriter", want: reflect.TypeOf((*CrossplaneSatisfiedByEdgeWriter)(nil)).Elem()},
		{name: "CrossplaneRedriveTargetLedgerWriter", want: reflect.TypeOf((*CrossplaneRedriveTargetLedgerWriter)(nil)).Elem()},
		{name: "CrossplaneSatisfiedByMaterializationHandler", want: reflect.TypeOf((*CrossplaneSatisfiedByMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*CompositionTargetKey)(nil)).Elem(), reflect.TypeOf((*contractcrossplanex.CompositionTargetKey)(nil)).Elem(); got != want {
		t.Errorf("CompositionTargetKey = %v, want identical to contract CompositionTargetKey = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CompositionTargetStore)(nil)).Elem(), reflect.TypeOf((*contractcrossplanex.CompositionTargetStore)(nil)).Elem(); got != want {
		t.Errorf("CompositionTargetStore = %v, want identical to contract CompositionTargetStore = %v", got, want)
	}
}
