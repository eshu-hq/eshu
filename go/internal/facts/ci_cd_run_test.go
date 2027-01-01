// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

func TestCICDRunFactKindsAndSchemaVersions(t *testing.T) {
	t.Parallel()

	kinds := CICDRunFactKinds()
	want := []string{
		CICDPipelineDefinitionFactKind,
		CICDWorkflowImageEvidenceFactKind,
		CICDRunFactKind,
		CICDJobFactKind,
		CICDStepFactKind,
		CICDArtifactFactKind,
		CICDTriggerEdgeFactKind,
		CICDEnvironmentObservationFactKind,
		CICDDeploymentEventFactKind,
		CICDWarningFactKind,
	}
	if len(kinds) != len(want) {
		t.Fatalf("CICDRunFactKinds() len = %d, want %d", len(kinds), len(want))
	}
	for i, kind := range want {
		if got := kinds[i]; got != kind {
			t.Fatalf("CICDRunFactKinds()[%d] = %q, want %q", i, got, kind)
		}
		version, ok := CICDRunSchemaVersion(kind)
		if !ok {
			t.Fatalf("CICDRunSchemaVersion(%q) ok = false, want true", kind)
		}
		if version != CICDSchemaVersion {
			t.Fatalf("CICDRunSchemaVersion(%q) = %q, want %q", kind, version, CICDSchemaVersion)
		}
	}

	kinds[0] = "mutated"
	if got := CICDRunFactKinds()[0]; got != CICDPipelineDefinitionFactKind {
		t.Fatalf("CICDRunFactKinds() returned mutable backing slice, got %q", got)
	}
}

func TestCICDRunFamilyDeclarationSatelliteProducerContract(t *testing.T) {
	t.Parallel()

	decl := CICDRunFamilyDeclaration
	if decl.ID != "ci_cd_run" {
		t.Fatalf("CICDRunFamilyDeclaration.ID = %q, want %q", decl.ID, "ci_cd_run")
	}
	if decl.OwnerRepository != "eshu-hq/eshu" {
		t.Fatalf("CICDRunFamilyDeclaration.OwnerRepository = %q, want %q", decl.OwnerRepository, "eshu-hq/eshu")
	}

	wantProducers := map[string]contract.Producer{
		"collector-cicd-run": {
			ID:                "collector-cicd-run",
			Repository:        "eshu-hq/eshu-collector-cicd-run",
			Path:              ".",
			PlannedRepository: "",
			AuthorityMode:     contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				CICDArtifactFactKind,
				CICDDeploymentEventFactKind,
				CICDEnvironmentObservationFactKind,
				CICDJobFactKind,
				CICDPipelineDefinitionFactKind,
				CICDRunFactKind,
				CICDStepFactKind,
				CICDTriggerEdgeFactKind,
				CICDWarningFactKind,
			},
		},
		"git-core": {
			ID:                "git-core",
			Repository:        "eshu-hq/eshu",
			Path:              "go/internal/collector/repo",
			PlannedRepository: "",
			AuthorityMode:     contract.AuthorityCoreOwned,
			Kinds:             []string{CICDWorkflowImageEvidenceFactKind},
		},
	}

	if len(decl.Producers) != len(wantProducers) {
		t.Fatalf("len(CICDRunFamilyDeclaration.Producers) = %d, want %d", len(decl.Producers), len(wantProducers))
	}

	coveredByProducer := make(map[string]string, len(CICDRunFactKinds()))
	for _, got := range decl.Producers {
		want, ok := wantProducers[got.ID]
		if !ok {
			t.Fatalf("unexpected producer %q in CICDRunFamilyDeclaration", got.ID)
		}
		if got.Repository != want.Repository {
			t.Fatalf("producer %q Repository = %q, want %q", got.ID, got.Repository, want.Repository)
		}
		if got.Path != want.Path {
			t.Fatalf("producer %q Path = %q, want %q", got.ID, got.Path, want.Path)
		}
		if got.PlannedRepository != want.PlannedRepository {
			t.Fatalf("producer %q PlannedRepository = %q, want %q", got.ID, got.PlannedRepository, want.PlannedRepository)
		}
		if got.AuthorityMode != want.AuthorityMode {
			t.Fatalf("producer %q AuthorityMode = %q, want %q", got.ID, got.AuthorityMode, want.AuthorityMode)
		}
		if !slices.Equal(got.Kinds, want.Kinds) {
			t.Fatalf("producer %q Kinds = %v, want %v", got.ID, got.Kinds, want.Kinds)
		}
		for _, kind := range got.Kinds {
			if prev, dup := coveredByProducer[kind]; dup {
				t.Fatalf("kind %q claimed by both %q and %q", kind, prev, got.ID)
			}
			coveredByProducer[kind] = got.ID
		}
	}

	declaredKinds := make(map[string]struct{}, len(decl.Kinds))
	for _, k := range decl.Kinds {
		declaredKinds[k.Kind] = struct{}{}
	}
	for _, kind := range CICDRunFactKinds() {
		if _, ok := declaredKinds[kind]; !ok {
			t.Fatalf("CICDRunFamilyDeclaration.Kinds missing %q", kind)
		}
		if _, ok := coveredByProducer[kind]; !ok {
			t.Fatalf("CICDRunFamilyDeclaration.Producers missing coverage for %q", kind)
		}
	}
	if len(declaredKinds) != len(CICDRunFactKinds()) {
		t.Fatalf("len(CICDRunFamilyDeclaration.Kinds) = %d, want %d", len(declaredKinds), len(CICDRunFactKinds()))
	}
}

// TestCICDRunUnconsumedKindsCiteRetiredDisclosureLedger pins the #13258
// evidence rewrite: ci.job and ci.pipeline_definition stay unconsumed, and
// their no-reducer evidence cites the no-consumer search instead of the
// retired internal/mcp kind-disclosure ledger.
func TestCICDRunUnconsumedKindsCiteRetiredDisclosureLedger(t *testing.T) {
	t.Parallel()

	const wantEvidence = "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"
	seen := map[string]bool{}
	for _, kind := range CICDRunFamilyDeclaration.Kinds {
		if kind.Kind != CICDJobFactKind && kind.Kind != CICDPipelineDefinitionFactKind {
			continue
		}
		seen[kind.Kind] = true
		if kind.Disposition != "unconsumed" {
			t.Errorf("%s Disposition = %q, want unconsumed", kind.Kind, kind.Disposition)
		}
		if kind.NoReducerEvidence != wantEvidence {
			t.Errorf("%s NoReducerEvidence = %q, want %q", kind.Kind, kind.NoReducerEvidence, wantEvidence)
		}
	}
	for _, want := range []string{CICDJobFactKind, CICDPipelineDefinitionFactKind} {
		if !seen[want] {
			t.Errorf("CICDRunFamilyDeclaration missing %q", want)
		}
	}
}

func TestPendingSDKBumpReasonsCitePinnedFactschemaV040(t *testing.T) {
	t.Parallel()

	for _, decl := range []contract.Family{CICDRunFamilyDeclaration, ServiceCatalogFamilyDeclaration} {
		for _, kind := range decl.Kinds {
			if kind.PayloadSchemaDisposition != contract.PayloadSchemaPendingSDKBump {
				continue
			}
			if !strings.Contains(kind.PayloadSchemaReason, "factschema@v0.4.0") {
				t.Errorf("%s PayloadSchemaReason = %q, want citation of factschema@v0.4.0", kind.Kind, kind.PayloadSchemaReason)
			}
		}
	}
}
