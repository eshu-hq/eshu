// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factwrite

import (
	"reflect"
	"testing"

	contractfactwritex "github.com/eshu-hq/eshu/go/internal/contract/fact/write"
)

var (
	_ = BatchInsertFacts
	_ = ExecChunk
	_ = ChunkArgs
	_ = BatchInsertVersionedFacts
	_ = DedupeRowsByFactID[string]
	_ = CheckOwned
	_ = CanProbeOwners
	_ = Now
	_ = CollectorKind
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Row", want: reflect.TypeOf((*Row)(nil)).Elem()},
		{name: "Execer", want: reflect.TypeOf((*Execer)(nil)).Elem()},
		{name: "VersionedRow", want: reflect.TypeOf((*VersionedRow)(nil)).Elem()},
		{name: "OwnerConflictSample", want: reflect.TypeOf((*OwnerConflictSample)(nil)).Elem()},
		{name: "OwnerConflictError", want: reflect.TypeOf((*OwnerConflictError)(nil)).Elem()},
		{name: "OwnerProbeQueryer", want: reflect.TypeOf((*OwnerProbeQueryer)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		BatchInsertPrefix,
		BatchInsertSource,
		BatchInsertConflict,
		BatchInsertQuery,
		BatchSize,
		BatchInsertVersionedQuery,
		OwnerConflictFailureClass,
		WriterSingle,
		WriterBatch,
		WriterVersioned,
		SingleInsertQuery,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*Execer)(nil)).Elem(), reflect.TypeOf((*contractfactwritex.Execer)(nil)).Elem(); got != want {
		t.Errorf("Execer = %v, want identical to contract Execer = %v", got, want)
	}
	if got, want := reflect.TypeOf((*VersionedRow)(nil)).Elem(), reflect.TypeOf((*contractfactwritex.VersionedRow)(nil)).Elem(); got != want {
		t.Errorf("VersionedRow = %v, want identical to contract VersionedRow = %v", got, want)
	}
}
