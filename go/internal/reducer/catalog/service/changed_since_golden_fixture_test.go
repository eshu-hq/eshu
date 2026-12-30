// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service_test

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
)

import "testing"

const (
	goldenServiceChangedSinceServiceID        = "component:default/deployable-config"
	goldenServiceChangedSinceBaselineOwner    = "group:default/platform"
	goldenServiceChangedSinceCurrentOwner     = "group:default/runtime-platform"
	goldenServiceChangedSinceBaselineOwnerKey = "ownership:component:default/deployable-config:group:default/platform"
	goldenServiceChangedSinceCurrentOwnerKey  = "ownership:component:default/deployable-config:group:default/runtime-platform"
)

func TestGoldenServiceChangedSinceOwnerChangeCreatesDistinctIdempotentGeneration(t *testing.T) {
	t.Parallel()

	baselineWrite := goldenServiceChangedSinceWrite(goldenServiceChangedSinceBaselineOwner)
	currentWrite := goldenServiceChangedSinceWrite(goldenServiceChangedSinceCurrentOwner)
	baseline := service.ServiceMaterializationGenerationID(baselineWrite)
	current := service.ServiceMaterializationGenerationID(currentWrite)
	if baseline == current {
		t.Fatal("baseline and current generation IDs are equal despite an owner change")
	}
	if repeated := service.ServiceMaterializationGenerationID(goldenServiceChangedSinceWrite(goldenServiceChangedSinceCurrentOwner)); repeated != current {
		t.Errorf("identical current write generation = %q, want idempotent %q", repeated, current)
	}

	if got := service.ServiceOwnershipEvidenceKey(goldenServiceChangedSinceServiceID, goldenServiceChangedSinceBaselineOwner); got != goldenServiceChangedSinceBaselineOwnerKey {
		t.Errorf("baseline ownership stable key = %q, want %q", got, goldenServiceChangedSinceBaselineOwnerKey)
	}
	if got := service.ServiceOwnershipEvidenceKey(goldenServiceChangedSinceServiceID, goldenServiceChangedSinceCurrentOwner); got != goldenServiceChangedSinceCurrentOwnerKey {
		t.Errorf("current ownership stable key = %q, want %q", got, goldenServiceChangedSinceCurrentOwnerKey)
	}
	if baselineHash, currentHash := service.ServiceEvidencePayloadHash(baselineWrite.Ownership[0].Payload),
		service.ServiceEvidencePayloadHash(currentWrite.Ownership[0].Payload); baselineHash == currentHash {
		t.Errorf("baseline and current payload hashes are equal: %q", baselineHash)
	}
}

func goldenServiceChangedSinceWrite(ownerRef string) service.ServiceMaterializationWrite {
	return service.ServiceMaterializationWrite{
		ScopeID:     "scope-test",
		IntentID:    "golden-service-changed-since",
		ServiceID:   goldenServiceChangedSinceServiceID,
		TriggerKind: "golden_corpus",
		Ownership: []service.ServiceOwnershipEvidence{{
			OwnerRef: ownerRef,
			Payload: map[string]any{
				"owner_ref":  ownerRef,
				"provider":   "backstage",
				"entity_ref": goldenServiceChangedSinceServiceID,
				"lifecycle":  "production",
				"tier":       "",
			},
		}},
	}
}
