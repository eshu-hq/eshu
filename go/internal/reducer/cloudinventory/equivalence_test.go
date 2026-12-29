// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import (
	"reflect"
	"testing"

	contractcloudinventoryx "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
)

var _ = CloudInventoryAdmissionDomainDefinition

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "CloudIdentityPolicyEvidence", want: reflect.TypeOf((*CloudIdentityPolicyEvidence)(nil)).Elem()},
		{name: "ManagementOrigin", want: reflect.TypeOf((*ManagementOrigin)(nil)).Elem()},
		{name: "AdmittedCloudResource", want: reflect.TypeOf((*AdmittedCloudResource)(nil)).Elem()},
		{name: "CloudInventoryAdmissionSummary", want: reflect.TypeOf((*CloudInventoryAdmissionSummary)(nil)).Elem()},
		{name: "CloudInventoryAdmissionWrite", want: reflect.TypeOf((*CloudInventoryAdmissionWrite)(nil)).Elem()},
		{name: "CloudInventoryAdmissionWriteResult", want: reflect.TypeOf((*CloudInventoryAdmissionWriteResult)(nil)).Elem()},
		{name: "CloudInventoryAdmissionWriter", want: reflect.TypeOf((*CloudInventoryAdmissionWriter)(nil)).Elem()},
		{name: "CloudInventoryAdmissionHandler", want: reflect.TypeOf((*CloudInventoryAdmissionHandler)(nil)).Elem()},
		{name: "PostgresCloudInventoryAdmissionWriter", want: reflect.TypeOf((*PostgresCloudInventoryAdmissionWriter)(nil)).Elem()},
		{name: "CloudResourceChangeEvidence", want: reflect.TypeOf((*CloudResourceChangeEvidence)(nil)).Elem()},
		{name: "SourceLayer", want: reflect.TypeOf((*SourceLayer)(nil)).Elem()},
		{name: "CloudInventoryRecord", want: reflect.TypeOf((*CloudInventoryRecord)(nil)).Elem()},
		{name: "CloudInventoryEvidenceLoader", want: reflect.TypeOf((*CloudInventoryEvidenceLoader)(nil)).Elem()},
		{name: "CloudIdentityPolicyEvidenceRecord", want: reflect.TypeOf((*CloudIdentityPolicyEvidenceRecord)(nil)).Elem()},
		{name: "CloudIdentityPolicyEvidenceLoader", want: reflect.TypeOf((*CloudIdentityPolicyEvidenceLoader)(nil)).Elem()},
		{name: "CloudResourceChangeEvidenceRecord", want: reflect.TypeOf((*CloudResourceChangeEvidenceRecord)(nil)).Elem()},
		{name: "CloudResourceChangeEvidenceLoader", want: reflect.TypeOf((*CloudResourceChangeEvidenceLoader)(nil)).Elem()},
		{name: "CloudTagEvidenceRecord", want: reflect.TypeOf((*CloudTagEvidenceRecord)(nil)).Elem()},
		{name: "CloudTagEvidenceLoader", want: reflect.TypeOf((*CloudTagEvidenceLoader)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ManagementOriginDeclared,
		ManagementOriginApplied,
		ManagementOriginObserved,
		SourceLayerDeclared,
		SourceLayerApplied,
		SourceLayerObserved,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*SourceLayer)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.SourceLayer)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("SourceLayer = %v, want identical to contract SourceLayer = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudInventoryRecord)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudInventoryRecord)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudInventoryRecord = %v, want identical to contract CloudInventoryRecord = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudInventoryEvidenceLoader)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudInventoryEvidenceLoader)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudInventoryEvidenceLoader = %v, want identical to contract CloudInventoryEvidenceLoader = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudIdentityPolicyEvidenceRecord)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudIdentityPolicyEvidenceRecord)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudIdentityPolicyEvidenceRecord = %v, want identical to contract CloudIdentityPolicyEvidenceRecord = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudIdentityPolicyEvidenceLoader)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudIdentityPolicyEvidenceLoader)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudIdentityPolicyEvidenceLoader = %v, want identical to contract CloudIdentityPolicyEvidenceLoader = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudResourceChangeEvidenceRecord)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudResourceChangeEvidenceRecord)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudResourceChangeEvidenceRecord = %v, want identical to contract CloudResourceChangeEvidenceRecord = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudResourceChangeEvidenceLoader)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudResourceChangeEvidenceLoader)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudResourceChangeEvidenceLoader = %v, want identical to contract CloudResourceChangeEvidenceLoader = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudTagEvidenceRecord)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudTagEvidenceRecord)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudTagEvidenceRecord = %v, want identical to contract CloudTagEvidenceRecord = %v", got, want)
	}
	if got, want := reflect.TypeOf((*CloudTagEvidenceLoader)(nil)).Elem(), reflect.TypeOf((*contractcloudinventoryx.CloudTagEvidenceLoader)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("CloudTagEvidenceLoader = %v, want identical to contract CloudTagEvidenceLoader = %v", got, want)
	}
}

func sameValue(got, want any) bool {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	if gv.Kind() == reflect.Func || wv.Kind() == reflect.Func {
		return gv.Kind() == wv.Kind() && gv.Pointer() == wv.Pointer()
	}
	return reflect.DeepEqual(got, want)
}

func TestContractAliasValueEquivalence(t *testing.T) {
	if got, want := any(SourceLayerDeclared), any(contractcloudinventoryx.SourceLayerDeclared); !sameValue(got, want) {
		t.Errorf("SourceLayerDeclared = %v, want identical to contract SourceLayerDeclared = %v", got, want)
	}
	if got, want := any(SourceLayerObserved), any(contractcloudinventoryx.SourceLayerObserved); !sameValue(got, want) {
		t.Errorf("SourceLayerObserved = %v, want identical to contract SourceLayerObserved = %v", got, want)
	}
}
