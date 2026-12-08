// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graphowner"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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
	if writers.appliedAsEdge == nil || writers.appliedCrossStackEdge == nil {
		t.Fatal("newCanonicalGraphWriters().appliedAsEdge / appliedCrossStackEdge = nil, want non-nil")
	}
	if writers.dnsRecord == nil {
		t.Fatal("newCanonicalGraphWriters().dnsRecord = nil, want non-nil")
	}

	wiredInst := &telemetry.Instruments{}
	wiredLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	crossStackLookup, ok := terraformStateCrossStackLookupFor(nil, wiredInst, wiredLogger).(pgtfstate.CrossStackStore)
	if !ok {
		t.Fatal("terraformStateCrossStackLookupFor() did not return pgtfstate.CrossStackStore")
	}
	if crossStackLookup.DriftLoader.OverlaidConfig == nil {
		t.Fatal("terraformStateCrossStackLookupFor().DriftLoader.OverlaidConfig = nil, want wired delta overlay")
	}
	if crossStackLookup.Instruments != wiredInst || crossStackLookup.Logger != wiredLogger {
		t.Fatal("terraformStateCrossStackLookupFor() did not wire Instruments and Logger onto CrossStackStore")
	}

	reg, err := reducer.NewDefaultRegistry(reducer.DefaultHandlers{
		FactLoader:                         postgres.NewFactStore(nil),
		AppliedAsEdgeWriter:                writers.appliedAsEdge,
		TerraformStateCloudARNLookup:       stateLookup,
		TerraformStateNodeExistence:        tfstatecloud.GraphStateNodeExistenceLookup{Graph: stubCypherReader{}},
		TerraformStateCrossStackLookup:     pgtfstate.NewCrossStackStore(nil),
		TerraformStateCrossStackEdgeWriter: writers.appliedCrossStackEdge,
		DNSRecordStore:                     clouddns.NewStore(nil),
		DNSRecordGraphWriter:               writers.dnsRecord,
		IndirectExposureWriter:             writers.indirectExposure,
		IAMBroadGrantWriter:                writers.iamBroadGrant,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry: %v", err)
	}
	if writers.indirectExposure == nil {
		t.Fatal("writers.indirectExposure = nil, want non-nil IndirectExposureLockedWriter")
	}
	if writers.iamBroadGrant == nil {
		t.Fatal("writers.iamBroadGrant = nil, want non-nil WildcardScopeWriter")
	}
	def, ok := reg.Definition(reducer.DomainTerraformStateCloudMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainTerraformStateCloudMaterialization)
	}
	h, ok := def.Handler.(tfstatecloud.Handler)
	if !ok {
		t.Fatalf("handler type = %T, want tfstatecloud.Handler", def.Handler)
	}
	if h.CrossStackLookup == nil || h.CrossStackEdgeWriter == nil || h.TargetNodeExistence == nil {
		t.Fatal("expected Phase 2 CrossStackLookup, CrossStackEdgeWriter, and TargetNodeExistence wired")
	}
	if h.StateNodeExistence == nil {
		t.Fatal("tfstatecloud.Handler.StateNodeExistence = nil, want non-nil GraphStateNodeExistenceLookup")
	}
	if _, err := h.StateNodeExistence.ExistingTerraformStateResourceUIDs(context.Background(), []string{"tsr-1"}); err != nil {
		t.Fatalf("ExistingTerraformStateResourceUIDs() error = %v", err)
	}
	dnsDef, ok := reg.Definition(reducer.DomainDNSRecordMaterialization)
	if !ok {
		t.Fatalf("missing domain %s from NewDefaultRegistry", reducer.DomainDNSRecordMaterialization)
	}
	if _, ok := dnsDef.Handler.(dnscloud.Handler); !ok {
		t.Fatalf("handler type = %T, want dnscloud.Handler", dnsDef.Handler)
	}
}
