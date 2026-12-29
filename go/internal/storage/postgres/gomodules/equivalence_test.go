// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"reflect"
	"testing"
)

var (
	_ = HolderStatement
	_ = NewStaleEvidenceLifecycleFencer
	_ = StaleEvidenceCatchUpBucket
	_ = NewStore
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "HolderReopener", want: reflect.TypeOf((*HolderReopener)(nil)).Elem()},
		{name: "GoEvidenceLockObserver", want: reflect.TypeOf((*GoEvidenceLockObserver)(nil)).Elem()},
		{name: "GoModuleRepositoryLookup", want: reflect.TypeOf((*GoModuleRepositoryLookup)(nil)).Elem()},
		{name: "GoModuleRotationPageReader", want: reflect.TypeOf((*GoModuleRotationPageReader)(nil)).Elem()},
		{name: "StaleGoEvidenceWriter", want: reflect.TypeOf((*StaleGoEvidenceWriter)(nil)).Elem()},
		{name: "StaleEvidenceFenceObserver", want: reflect.TypeOf((*StaleEvidenceFenceObserver)(nil)).Elem()},
		{name: "StaleEvidenceLifecycleResult", want: reflect.TypeOf((*StaleEvidenceLifecycleResult)(nil)).Elem()},
		{name: "StaleEvidenceLifecycleFencer", want: reflect.TypeOf((*StaleEvidenceLifecycleFencer)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
		{name: "GoModuleRepositoryRead", want: reflect.TypeOf((*GoModuleRepositoryRead)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ErrGoModuleRepositoryNotFound,
		ErrGoModuleRepositoryNoActiveGeneration,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
