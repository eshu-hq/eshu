// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"reflect"
	"testing"
)

var (
	_ = ResolveBridges
	_ = FactKinds
	_ = Build
	_ = DomainDefinition
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CrossScopeLookup", want: reflect.TypeOf((*CrossScopeLookup)(nil)).Elem()},
		{name: "WorkloadInstanceVia", want: reflect.TypeOf((*WorkloadInstanceVia)(nil)).Elem()},
		{name: "WorkloadInstanceCandidate", want: reflect.TypeOf((*WorkloadInstanceCandidate)(nil)).Elem()},
		{name: "Bridges", want: reflect.TypeOf((*Bridges)(nil)).Elem()},
		{name: "CloudLookup", want: reflect.TypeOf((*CloudLookup)(nil)).Elem()},
		{name: "RepositoryLister", want: reflect.TypeOf((*RepositoryLister)(nil)).Elem()},
		{name: "WorkloadInstanceLookup", want: reflect.TypeOf((*WorkloadInstanceLookup)(nil)).Elem()},
		{name: "CrossScopeSources", want: reflect.TypeOf((*CrossScopeSources)(nil)).Elem()},
		{name: "Snapshot", want: reflect.TypeOf((*Snapshot)(nil)).Elem()},
		{name: "Writer", want: reflect.TypeOf((*Writer)(nil)).Elem()},
		{name: "Handler", want: reflect.TypeOf((*Handler)(nil)).Elem()},
		{name: "BridgeDependencies", want: reflect.TypeOf((*BridgeDependencies)(nil)).Elem()},
		{name: "BridgeWriter", want: reflect.TypeOf((*BridgeWriter)(nil)).Elem()},
		{name: "BridgeInputs", want: reflect.TypeOf((*BridgeInputs)(nil)).Elem()},
		{name: "CrossplaneResourceIdentity", want: reflect.TypeOf((*CrossplaneResourceIdentity)(nil)).Elem()},
		{name: "ClusterNamespace", want: reflect.TypeOf((*ClusterNamespace)(nil)).Elem()},
		{name: "WorkloadIdentity", want: reflect.TypeOf((*WorkloadIdentity)(nil)).Elem()},
		{name: "ArgoApplicationIdentity", want: reflect.TypeOf((*ArgoApplicationIdentity)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		WorkloadInstanceViaRepoID,
		WorkloadInstanceViaDeploymentSource,
		WorkloadInstanceViaEnvironmentName,
		NodesNotReadyFailureClass,
		EvidenceSource,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
