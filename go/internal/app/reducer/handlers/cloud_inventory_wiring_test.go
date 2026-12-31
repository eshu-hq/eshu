// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
)

func TestCloudEvidenceAndDriftWiringUsesLeafPackages(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	loader, writer, genCheck, tagLoader, idPolicyLoader, changeLoader := CloudInventoryAdmissionWiring(database, nil, nil)
	if loader.DB == nil || !loader.IncludeTerraformStateEvidence || loader.ConfigResolver == nil || loader.OverlaidConfig == nil {
		t.Fatalf("CloudInventoryAdmissionWiring() loader = %+v, want wired DB/TerraformState/ConfigResolver/OverlaidConfig", loader)
	}
	if writer == nil || genCheck == nil {
		t.Fatalf("CloudInventoryAdmissionWiring() writer=%v genCheck=%v, want non-nil", writer, genCheck)
	}
	if _, ok := tagLoader.(cloudevidence.PostgresCloudTagEvidenceLoader); !ok {
		t.Fatalf("tagLoader type = %T, want cloudevidence.PostgresCloudTagEvidenceLoader", tagLoader)
	}
	if _, ok := idPolicyLoader.(cloudevidence.PostgresCloudIdentityPolicyEvidenceLoader); !ok {
		t.Fatalf("idPolicyLoader type = %T, want cloudevidence.PostgresCloudIdentityPolicyEvidenceLoader", idPolicyLoader)
	}
	if _, ok := changeLoader.(cloudevidence.PostgresCloudResourceChangeEvidenceLoader); !ok {
		t.Fatalf("changeLoader type = %T, want cloudevidence.PostgresCloudResourceChangeEvidenceLoader", changeLoader)
	}

	if lookup := TerraformStateCrossStackLookupFor(database, nil, nil); lookup == nil {
		t.Fatal("TerraformStateCrossStackLookupFor() = nil, want non-nil")
	}
	if ecsLookup := ECSBindingTfstateLookupFor(database); ecsLookup == nil {
		t.Fatal("ECSBindingTfstateLookupFor() = nil, want non-nil")
	}
	mcLoader, mcWriter, _ := multiCloudRuntimeDriftWiring(database, nil, nil, nil)
	if _, ok := mcLoader.(clouddrift.PostgresMultiCloudRuntimeDriftEvidenceLoader); !ok {
		t.Fatalf("multiCloudRuntimeDriftWiring() loader type = %T, want clouddrift.PostgresMultiCloudRuntimeDriftEvidenceLoader", mcLoader)
	}
	if mcWriter == nil {
		t.Fatal("multiCloudRuntimeDriftWiring() writer = nil, want non-nil")
	}
	incLoader, incResolver, incWriter := incidentRepositoryCorrelationWiring(database, nil)
	if incLoader == nil || incResolver == nil || incWriter == nil {
		t.Fatalf("incidentRepositoryCorrelationWiring() = (%v, %v, %v), want all non-nil", incLoader, incResolver, incWriter)
	}
}
