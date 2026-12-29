// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsfreshnessstore

import (
	"reflect"
	"testing"
)

var (
	_ = NewAWSFreshnessStore
	_ = AWSFreshnessSchemaSQL
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "AWSFreshnessStore", want: reflect.TypeOf((*AWSFreshnessStore)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}
