// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package divergence

import (
	"reflect"
	"testing"
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "MemberRow", want: reflect.TypeOf((*MemberRow)(nil)).Elem()},
		{name: "CandidatePair", want: reflect.TypeOf((*CandidatePair)(nil)).Elem()},
		{name: "CandidateStats", want: reflect.TypeOf((*CandidateStats)(nil)).Elem()},
		{name: "CandidatePage", want: reflect.TypeOf((*CandidatePage)(nil)).Elem()},
		{name: "CandidateLoader", want: reflect.TypeOf((*CandidateLoader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		MaxCandidatesPerEntity,
		MaxBandBucketSize,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
