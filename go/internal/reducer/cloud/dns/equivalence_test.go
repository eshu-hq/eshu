// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"reflect"
	"testing"
)

var _ = MaterializationDomainDefinition

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "DNSRecordStore", want: reflect.TypeOf((*DNSRecordStore)(nil)).Elem()},
		{name: "SiblingScopeLister", want: reflect.TypeOf((*SiblingScopeLister)(nil)).Elem()},
		{name: "DNSRecordGraphWriter", want: reflect.TypeOf((*DNSRecordGraphWriter)(nil)).Elem()},
		{name: "Handler", want: reflect.TypeOf((*Handler)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		DNSRecordNodesNotReadyFailureClass,
		AWSHandleBinding,
		GCPHandleBinding,
		AzureHandleBinding,
		CloudflareHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
