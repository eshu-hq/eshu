// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3logsto

import (
	"reflect"
	"testing"
)

var (
	_ = ExtractS3LogsToEdgeRows
	_ = MaterializationDomainDefinition
	_ = UnifiedLogsToEvidenceSource
	_ = ExtractUnifiedLogsToEdgeRows
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "S3LogsToEdgeWriter", want: reflect.TypeOf((*S3LogsToEdgeWriter)(nil)).Elem()},
		{name: "S3LogsToMaterializationHandler", want: reflect.TypeOf((*S3LogsToMaterializationHandler)(nil)).Elem()},
		{name: "UnifiedLogsToWriter", want: reflect.TypeOf((*UnifiedLogsToWriter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		S3LogsToNodesNotReadyFailureClass,
		AWSHandleBinding,
		S3BucketPostureHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
