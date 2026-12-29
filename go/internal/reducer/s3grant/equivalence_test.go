// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3grant

import (
	"reflect"
	"testing"
)

var (
	_ = MaterializationDomainDefinition
	_ = ExtractS3ExternalPrincipalGrantRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "S3ExternalPrincipalGrantWriter", want: reflect.TypeOf((*S3ExternalPrincipalGrantWriter)(nil)).Elem()},
		{name: "S3ExternalPrincipalGrantMaterializationHandler", want: reflect.TypeOf((*S3ExternalPrincipalGrantMaterializationHandler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		S3ExternalPrincipalGrantNodesNotReadyFailureClass,
		AWSHandleBinding,
		S3ExternalPrincipalGrantHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
