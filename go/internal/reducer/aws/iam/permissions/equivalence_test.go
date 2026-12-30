// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"reflect"
	"testing"
)

var (
	_ = ExtractIAMBroadGrantRows
	_ = ExtractIAMCanAssumeEdgeRows
	_ = AssumeMaterializationDomainDefinition
	_ = SplitIAMCanAssumeEnvelopes
	_ = ExtractIAMCanPerformEdges
	_ = CatalogByAction
	_ = PerformMaterializationDomainDefinition
	_ = SplitIAMCanPerformEnvelopes
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "IAMBroadGrantWriter", want: reflect.TypeOf((*IAMBroadGrantWriter)(nil)).Elem()},
		{name: "IAMCanAssumeEdgeWriter", want: reflect.TypeOf((*IAMCanAssumeEdgeWriter)(nil)).Elem()},
		{name: "IAMCanAssumeMaterializationHandler", want: reflect.TypeOf((*IAMCanAssumeMaterializationHandler)(nil)).Elem()},
		{name: "IAMCanPerformResult", want: reflect.TypeOf((*IAMCanPerformResult)(nil)).Elem()},
		{name: "Action", want: reflect.TypeOf((*Action)(nil)).Elem()},
		{name: "IAMCanPerformEdgeWriter", want: reflect.TypeOf((*IAMCanPerformEdgeWriter)(nil)).Elem()},
		{name: "IAMCanPerformMaterializationHandler", want: reflect.TypeOf((*IAMCanPerformMaterializationHandler)(nil)).Elem()},
		{name: "CrossScopeTarget", want: reflect.TypeOf((*CrossScopeTarget)(nil)).Elem()},
		{name: "CrossScopeTargetRequest", want: reflect.TypeOf((*CrossScopeTargetRequest)(nil)).Elem()},
		{name: "CrossScopeTargetScope", want: reflect.TypeOf((*CrossScopeTargetScope)(nil)).Elem()},
		{name: "CrossScopeTargetSnapshot[github.com/eshu-hq/eshu/go/internal/facts.Envelope]", want: reflect.TypeOf((*CrossScopeTargetSnapshot)(nil)).Elem()},
		{name: "CrossScopeTargetLoader[github.com/eshu-hq/eshu/go/internal/facts.Envelope]", want: reflect.TypeOf((*CrossScopeTargetLoader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		IAMBroadGrantEvidenceSource,
		IAMCanAssumeNodesNotReadyFailureClass,
		IAMCanPerformNodesNotReadyFailureClass,
		IAMCanPerformTargetNotReadyFailureClass,
		AWSHandleBinding,
		SecretsIAMHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
