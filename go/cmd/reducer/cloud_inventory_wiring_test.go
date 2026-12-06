// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graphowner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestCloudInventoryAdmissionWiringEnablesTerraformOriginAndStateLookup(t *testing.T) {
	t.Parallel()

	evidenceLoader, _, _, _, _, _ := cloudInventoryAdmissionWiring(nil, nil, nil)
	if !evidenceLoader.IncludeTerraformStateEvidence {
		t.Fatal("IncludeTerraformStateEvidence = false, want true")
	}
	if evidenceLoader.ConfigResolver == nil {
		t.Fatal("ConfigResolver = nil, want non-nil resolver")
	}
	if evidenceLoader.OverlaidConfig == nil {
		t.Fatal("OverlaidConfig = nil, want non-nil overlaid config loader")
	}

	handlers, stateLookup := buildReducerCloudInventoryHandlers(nil, nil, nil)
	if handlers.CloudInventoryEvidenceLoader == nil || stateLookup == nil {
		t.Fatal("expected non-nil CloudInventoryEvidenceLoader and StateARNLookup")
	}

	writers := newCanonicalGraphWriters(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.appliedAsEdge == nil {
		t.Fatal("newCanonicalGraphWriters().appliedAsEdge = nil, want non-nil")
	}

	reg, err := reducer.NewDefaultRegistry(reducer.DefaultHandlers{
		FactLoader:                   postgres.NewFactStore(nil),
		AppliedAsEdgeWriter:          writers.appliedAsEdge,
		TerraformStateCloudARNLookup: stateLookup,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry: %v", err)
	}
	if _, ok := reg.Definition(reducer.DomainTerraformStateCloudMaterialization); !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainTerraformStateCloudMaterialization)
	}
}
