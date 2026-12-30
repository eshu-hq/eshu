// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer //nolint:filelength // Pre-existing test file exceeding the 500-line cap; issue #5419 Phase 3 only bumped an existing domain-count assertion (new coverage lives in codeowners_ownership_materialization_test.go), and issue #5442 only removed content (two tests moved to defaults_config_state_drift_writer_gate_test.go, netting -28 lines here, down to 703). Splitting the remaining wiring-catalog coverage by domain is a separate, unfiled, larger refactor out of scope for both.

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/asset"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	reducerregistry "github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

func TestNewDefaultRuntimeUsesDefaultDomainHandlers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 12, 0, 0, 0, time.UTC)
	codeCallLoader := &stubFactLoader{
		envelopes: []facts.Envelope{
			{
				FactKind: "repository",
				Payload: map[string]any{
					"repo_id":       "repo-code",
					"source_run_id": "run-code",
				},
			},
			{
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-code",
					"relative_path": "caller.py",
					"parsed_file_data": map[string]any{
						"path": "caller.py",
						"functions": []any{
							map[string]any{
								"name":        "handle",
								"line_number": 3,
								"uid":         "entity:handle",
							},
						},
						"function_calls_scip": []any{
							map[string]any{
								"caller_file": "caller.py",
								"caller_line": 3,
								"callee_file": "callee.py",
								"callee_line": 1,
							},
						},
					},
				},
			},
			{
				FactKind: "file",
				Payload: map[string]any{
					"repo_id":       "repo-code",
					"relative_path": "callee.py",
					"parsed_file_data": map[string]any{
						"path": "callee.py",
						"functions": []any{
							map[string]any{
								"name":        "callee",
								"line_number": 1,
								"uid":         "entity:callee",
							},
						},
					},
				},
			},
		},
	}
	codeCallWriter := &recordingCodeCallIntentWriter{}

	runtime, err := engine.NewDefaultRuntime(reducerregistry.DefaultHandlers{
		WorkloadIdentityWriter: &recordingWorkloadIdentityWriter{
			result: workload.WorkloadIdentityWriteResult{
				CanonicalWrites: 1,
			},
		},
		CloudAssetResolutionWriter: &stubCloudAssetResolutionWriter{
			result: asset.CloudAssetResolutionWriteResult{
				CanonicalWrites: 1,
			},
		},
		PlatformMaterializationWriter: &recordingPlatformMaterializationWriter{
			result: family.PlatformMaterializationWriteResult{
				CanonicalWrites: 1,
			},
		},
		FactLoader:           codeCallLoader,
		CodeCallIntentWriter: codeCallWriter,
	})
	if err != nil {
		t.Fatalf("NewDefaultRuntime() error = %v, want nil", err)
	}

	workloadResult, err := runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          DomainWorkloadIdentity,
		Cause:           "shared identity follow-up required",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("runtime.Execute(workload) error = %v, want nil", err)
	}
	if got, want := workloadResult.Status, ResultStatusSucceeded; got != want {
		t.Fatalf("runtime.Execute(workload).Status = %q, want %q", got, want)
	}

	cloudAssetResult, err := runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-7",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          DomainCloudAssetResolution,
		Cause:           "shared cloud asset follow-up required",
		EntityKeys:      []string{"aws:s3:bucket:logs-prod"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("runtime.Execute(cloud_asset) error = %v, want nil", err)
	}
	if got, want := cloudAssetResult.Status, ResultStatusSucceeded; got != want {
		t.Fatalf("runtime.Execute(cloud_asset).Status = %q, want %q", got, want)
	}

	deploymentResult, err := runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-pm-1",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          DomainDeploymentMapping,
		Cause:           "platform binding discovered",
		EntityKeys:      []string{"platform:kubernetes:aws:prod-cluster"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("runtime.Execute(deployment_mapping) error = %v, want nil", err)
	}
	if got, want := deploymentResult.Status, ResultStatusSucceeded; got != want {
		t.Fatalf("runtime.Execute(deployment_mapping).Status = %q, want %q", got, want)
	}

	codeCallResult, err := runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-code-call-1",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          DomainCodeCallMaterialization,
		Cause:           "parser follow-up required",
		EntityKeys:      []string{"repo-code"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("runtime.Execute(code_call) error = %v, want nil", err)
	}
	if got, want := codeCallResult.Status, ResultStatusSucceeded; got != want {
		t.Fatalf("runtime.Execute(code_call).Status = %q, want %q", got, want)
	}
	if got, want := codeCallResult.CanonicalWrites, 2; got != want {
		t.Fatalf("runtime.Execute(code_call).CanonicalWrites = %d, want %d", got, want)
	}
	if len(codeCallWriter.rows) != 2 {
		t.Fatalf("code call writer rows = %d, want 2", len(codeCallWriter.rows))
	}

	_, err = runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-2",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          DomainGovernance,
		Cause:           "shared governance follow-up required",
		EntityKeys:      []string{"policy:default"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          IntentStatusClaimed,
	})
	if err == nil {
		t.Fatal("runtime.Execute(governance) error = nil, want non-nil")
	}
	if got, want := err.Error(), `domain "governance" is not registered`; got != want {
		t.Fatalf("runtime.Execute(governance) error = %q, want %q", got, want)
	}
}

func TestDefaultDomainDefinitionsMatchImplementedRuntimeCatalog(t *testing.T) {
	t.Parallel()

	got := reducerregistry.DefaultDomainDefinitions()
	if len(got) != 16 {
		t.Fatalf("len(DefaultDomainDefinitions()) = %d, want 16", len(got))
	}
	if got[0].Domain != DomainWorkloadIdentity {
		t.Fatalf("DefaultDomainDefinitions()[0].Domain = %q, want %q", got[0].Domain, DomainWorkloadIdentity)
	}
	if got[0].TruthContract.CanonicalKind != "workload_identity" {
		t.Fatalf("DefaultDomainDefinitions()[0].TruthContract.CanonicalKind = %q, want %q", got[0].TruthContract.CanonicalKind, "workload_identity")
	}
	if !got[0].TruthContract.Supports(truth.LayerSourceDeclaration) {
		t.Fatal("DefaultDomainDefinitions()[0].TruthContract.Supports(source_declaration) = false, want true")
	}
	if got[1].Domain != DomainCloudAssetResolution {
		t.Fatalf("DefaultDomainDefinitions()[1].Domain = %q, want %q", got[1].Domain, DomainCloudAssetResolution)
	}
	if got[1].TruthContract.CanonicalKind != "cloud_asset" {
		t.Fatalf("DefaultDomainDefinitions()[1].TruthContract.CanonicalKind = %q, want %q", got[1].TruthContract.CanonicalKind, "cloud_asset")
	}
	if !got[1].TruthContract.Supports(truth.LayerAppliedDeclaration) {
		t.Fatal("DefaultDomainDefinitions()[1].TruthContract.Supports(applied_declaration) = false, want true")
	}
	if !got[1].TruthContract.Supports(truth.LayerObservedResource) {
		t.Fatal("DefaultDomainDefinitions()[1].TruthContract.Supports(observed_resource) = false, want true")
	}
	if got[3].Domain != DomainCodeCallMaterialization {
		t.Fatalf("DefaultDomainDefinitions()[3].Domain = %q, want %q", got[3].Domain, DomainCodeCallMaterialization)
	}
	if got[3].TruthContract.CanonicalKind != "code_call_materialization" {
		t.Fatalf("DefaultDomainDefinitions()[3].TruthContract.CanonicalKind = %q, want %q", got[3].TruthContract.CanonicalKind, "code_call_materialization")
	}
	if !got[3].TruthContract.Supports(truth.LayerSourceDeclaration) {
		t.Fatal("DefaultDomainDefinitions()[3].TruthContract.Supports(source_declaration) = false, want true")
	}
	if got[4].Domain != DomainPlatformInfraMaterialization {
		t.Fatalf("DefaultDomainDefinitions()[4].Domain = %q, want %q", got[4].Domain, DomainPlatformInfraMaterialization)
	}
	if got[4].TruthContract.CanonicalKind != "platform_infra_materialization" {
		t.Fatalf("DefaultDomainDefinitions()[4].TruthContract.CanonicalKind = %q, want %q", got[4].TruthContract.CanonicalKind, "platform_infra_materialization")
	}
	if got[5].Domain != DomainWorkloadMaterialization {
		t.Fatalf("DefaultDomainDefinitions()[5].Domain = %q, want %q", got[5].Domain, DomainWorkloadMaterialization)
	}
	if got[6].Domain != DomainSemanticEntityMaterialization {
		t.Fatalf("DefaultDomainDefinitions()[6].Domain = %q, want %q", got[6].Domain, DomainSemanticEntityMaterialization)
	}
	if got[6].TruthContract.CanonicalKind != "semantic_entity_materialization" {
		t.Fatalf("DefaultDomainDefinitions()[6].TruthContract.CanonicalKind = %q, want %q", got[6].TruthContract.CanonicalKind, "semantic_entity_materialization")
	}
}

func TestParseDomainAcceptsDeployableUnitCorrelation(t *testing.T) {
	t.Parallel()

	got, err := ParseDomain(" deployable_unit_correlation ")
	if err != nil {
		t.Fatalf("ParseDomain() error = %v, want nil", err)
	}
	if got != DomainDeployableUnitCorrelation {
		t.Fatalf("ParseDomain() = %q, want %q", got, DomainDeployableUnitCorrelation)
	}
}

func TestDefaultHandlersWiresCrossRepoResolver(t *testing.T) {
	t.Parallel()

	intentWriter := &recordingRepoDependencyIntentWriter{}
	evidenceLoader := &fakeEvidenceFactLoader{
		facts: []relationships.EvidenceFact{
			{
				EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
				RelationshipType: relationships.RelProvisionsDependencyFor,
				SourceRepoID:     "infra-repo",
				TargetRepoID:     "app-repo",
				Confidence:       0.99,
				Rationale:        "Terraform app_repo reference",
			},
		},
	}

	runtime, err := engine.NewDefaultRuntime(reducerregistry.DefaultHandlers{
		WorkloadIdentityWriter: &recordingWorkloadIdentityWriter{
			result: workload.WorkloadIdentityWriteResult{CanonicalWrites: 1},
		},
		CloudAssetResolutionWriter: &stubCloudAssetResolutionWriter{
			result: asset.CloudAssetResolutionWriteResult{CanonicalWrites: 1},
		},
		PlatformMaterializationWriter: &recordingPlatformMaterializationWriter{
			result: family.PlatformMaterializationWriteResult{CanonicalWrites: 1},
		},
		EvidenceFactLoader:         evidenceLoader,
		RepoDependencyIntentWriter: intentWriter,
	})
	if err != nil {
		t.Fatalf("NewDefaultRuntime() error = %v, want nil", err)
	}

	result, err := runtime.Execute(context.Background(), reducercontract.Intent{
		IntentID:        "intent-cross-repo",
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          DomainDeploymentMapping,
		Cause:           "platform binding discovered",
		EntityKeys:      []string{"platform:kubernetes:aws:prod-cluster"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      time.Date(2026, time.April, 13, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 13, 12, 0, 0, 0, time.UTC),
		Status:          IntentStatusClaimed,
	})
	if err != nil {
		t.Fatalf("runtime.Execute() error = %v, want nil", err)
	}
	if got, want := result.Status, ResultStatusSucceeded; got != want {
		t.Fatalf("result.Status = %q, want %q", got, want)
	}

	// Platform write (1) + cross-repo resolution (1) = 2.
	if got, want := result.CanonicalWrites, 2; got != want {
		t.Fatalf("result.CanonicalWrites = %d, want %d", got, want)
	}

	if len(intentWriter.rows) == 0 {
		t.Fatal("expected repo-dependency intent writes from cross-repo resolution")
	}
}

func TestNewDefaultRegistryWiresCrossRepoReadinessDependencies(t *testing.T) {
	t.Parallel()

	readinessLookup := func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return false, false
	}
	readinessPrefetch := func(_ context.Context, _ []readiness.PhaseKey, _ readiness.Phase) (readiness.ReadinessLookup, error) {
		return readinessLookup, nil
	}

	registry, err := reducerregistry.NewDefaultRegistry(reducerregistry.DefaultHandlers{
		PlatformMaterializationWriter: &recordingPlatformMaterializationWriter{},
		EvidenceFactLoader:            &fakeEvidenceFactLoader{},
		RepoDependencyIntentWriter:    &recordingRepoDependencyIntentWriter{},
		ReadinessLookup:               readinessLookup,
		ReadinessPrefetch:             readinessPrefetch,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	def, ok := registry.Definition(DomainDeploymentMapping)
	if !ok {
		t.Fatal("deployment mapping definition missing")
	}
	handler, ok := def.Handler.(family.PlatformMaterializationHandler)
	if !ok {
		t.Fatalf("deployment mapping handler type = %T, want platformfam.PlatformMaterializationHandler", def.Handler)
	}
	if handler.CrossRepoResolver == nil {
		t.Fatal("CrossRepoResolver = nil, want non-nil")
	}
	// CrossRepoResolver is the interface seam the platform family declares
	// (#6061); the reducer root is what wires the concrete handler into it, so
	// this assertion has to name the concrete type to reach its fields.
	resolver, ok := handler.CrossRepoResolver.(*repo.CrossRepoRelationshipHandler)
	if !ok {
		t.Fatalf("CrossRepoResolver type = %T, want *crossrepo.CrossRepoRelationshipHandler", handler.CrossRepoResolver)
	}
	if resolver.ReadinessLookup == nil {
		t.Fatal("ReadinessLookup = nil, want non-nil")
	}
	if resolver.ReadinessPrefetch == nil {
		t.Fatal("ReadinessPrefetch = nil, want non-nil")
	}
}

// TestImplementedDefaultDomainDefinitionsLeavesCrossRepoResolverNilWithoutAdapters
// pins the typed-nil hazard the interface seam introduces: assigning a nil
// *crossrepo.CrossRepoRelationshipHandler into the interface field would produce a
// non-nil interface value, and the handler's "resolver != nil" guard would then
// dereference it on every deployment_mapping intent.
func TestImplementedDefaultDomainDefinitionsLeavesCrossRepoResolverNilWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain != DomainDeploymentMapping {
			continue
		}
		handler, ok := def.Handler.(family.PlatformMaterializationHandler)
		if !ok {
			t.Fatalf("deployment mapping handler type = %T, want platformfam.PlatformMaterializationHandler", def.Handler)
		}
		if handler.CrossRepoResolver != nil {
			t.Fatalf("CrossRepoResolver = %#v, want nil", handler.CrossRepoResolver)
		}
		return
	}
	t.Fatal("deployment mapping definition missing")
}

func TestImplementedDefaultDomainDefinitionsOmitsConfigStateDriftWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == DomainConfigStateDrift {
			t.Fatalf("config_state_drift registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsOmitsAWSCloudRuntimeDriftWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == DomainAWSCloudRuntimeDrift {
			t.Fatalf("aws_cloud_runtime_drift registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesAWSCloudRuntimeDriftWhenAdaptersPresent(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		DriftHandlers: reducerregistry.DriftHandlers{
			AWSCloudRuntimeDriftEvidenceLoader:     &stubAWSCloudRuntimeDriftEvidenceLoader{},
			AWSCloudRuntimeDriftWriter:             &stubAWSCloudRuntimeDriftFindingWriter{},
			AWSCloudRuntimeDriftFencingTokenIssuer: &stubAWSCloudRuntimeDriftFencingTokenIssuer{tokens: []int64{1}},
		},
	})
	found := false
	for _, def := range definitions {
		if def.Domain == DomainAWSCloudRuntimeDrift {
			found = true
			if _, ok := def.Handler.(cloud.AWSCloudRuntimeDriftHandler); !ok {
				t.Fatalf("aws_cloud_runtime_drift handler type = %T, want awscloud.AWSCloudRuntimeDriftHandler", def.Handler)
			}
		}
	}
	if !found {
		t.Fatal("aws_cloud_runtime_drift not registered after wiring loader+writer+fencing token issuer")
	}
}

func TestImplementedDefaultDomainDefinitionsOmitsMultiCloudRuntimeDriftWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == DomainMultiCloudRuntimeDrift {
			t.Fatalf("multi_cloud_runtime_drift registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesMultiCloudRuntimeDriftWhenAdaptersPresent(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		DriftHandlers: reducerregistry.DriftHandlers{
			MultiCloudRuntimeDriftEvidenceLoader: &stubMultiCloudRuntimeDriftEvidenceLoader{},
			MultiCloudRuntimeDriftWriter:         &stubMultiCloudRuntimeDriftFindingWriter{},
		},
	})
	found := false
	for _, def := range definitions {
		if def.Domain == DomainMultiCloudRuntimeDrift {
			found = true
			if _, ok := def.Handler.(drift.MultiCloudRuntimeDriftHandler); !ok {
				t.Fatalf("multi_cloud_runtime_drift handler type = %T, want MultiCloudRuntimeDriftHandler", def.Handler)
			}
		}
	}
	if !found {
		t.Fatal("multi_cloud_runtime_drift not registered after wiring loader+writer")
	}
}

func TestImplementedDefaultDomainDefinitionsOmitsCloudInventoryAdmissionWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == DomainCloudInventoryAdmission {
			t.Fatalf("cloud_inventory_admission registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesCloudInventoryAdmissionWhenAdaptersPresent(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		CloudInventoryHandlers: reducerregistry.CloudInventoryHandlers{
			CloudInventoryEvidenceLoader:  &stubCloudInventoryEvidenceLoader{},
			CloudInventoryAdmissionWriter: &stubCloudInventoryAdmissionWriter{},
		},
	})
	found := false
	for _, def := range definitions {
		if def.Domain == DomainCloudInventoryAdmission {
			found = true
			if _, ok := def.Handler.(inventory.CloudInventoryAdmissionHandler); !ok {
				t.Fatalf("cloud_inventory_admission handler type = %T, want cloudinventory.CloudInventoryAdmissionHandler", def.Handler)
			}
		}
	}
	if !found {
		t.Fatal("cloud_inventory_admission not registered after wiring loader+writer")
	}
}

func TestImplementedDefaultDomainDefinitionsOmitsContainerImageIdentityWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == DomainContainerImageIdentity {
			t.Fatalf("container_image_identity registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesContainerImageIdentityWhenAdaptersPresent(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		FactLoader:                   loader,
		ContainerImageIdentityWriter: &recordingContainerImageIdentityWriter{},
	})
	found := false
	for _, def := range definitions {
		if def.Domain == DomainContainerImageIdentity {
			found = true
			handler, ok := def.Handler.(identity.ContainerImageIdentityHandler)
			if !ok {
				t.Fatalf("container_image_identity handler type = %T, want containerimage.ContainerImageIdentityHandler", def.Handler)
			}
			if handler.FactLoader != loader {
				t.Fatal("container_image_identity handler FactLoader was not wired")
			}
		}
	}
	if !found {
		t.Fatal("container_image_identity not registered after wiring loader+writer")
	}
}

func TestImplementedDefaultDomainDefinitionsOmitsAWSRelationshipMaterializationWithoutEdgeWriter(t *testing.T) {
	t.Parallel()

	// FactLoader present but no edge writer: the relationship edge domain must
	// stay unregistered so intents are not silently dropped.
	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		FactLoader: &stubFactLoader{},
	})
	for _, def := range definitions {
		if def.Domain == DomainAWSRelationshipMaterialization {
			t.Fatalf("aws_relationship_materialization registered without edge writer; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesAWSRelationshipMaterializationWhenWired(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	writer := &recordingCloudResourceEdgeWriter{}
	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		FactLoader:              loader,
		CloudResourceEdgeWriter: writer,
		ReadinessLookup:         readyLookup(true, true),
	})
	found := false
	for _, def := range definitions {
		if def.Domain == DomainAWSRelationshipMaterialization {
			found = true
			handler, ok := def.Handler.(reducercloud.AWSRelationshipMaterializationHandler)
			if !ok {
				t.Fatalf("aws_relationship_materialization handler type = %T, want AWSRelationshipMaterializationHandler", def.Handler)
			}
			if handler.FactLoader != loader {
				t.Fatal("aws_relationship_materialization handler FactLoader was not wired")
			}
			if handler.EdgeWriter != writer {
				t.Fatal("aws_relationship_materialization handler EdgeWriter was not wired")
			}
			if handler.ReadinessLookup == nil {
				t.Fatal("aws_relationship_materialization handler ReadinessLookup was not wired")
			}
		}
	}
	if !found {
		t.Fatal("aws_relationship_materialization not registered after wiring loader+edge writer")
	}
}

func TestNewDefaultRegistryRegistersDeployableUnitCorrelationAdditively(t *testing.T) {
	t.Parallel()

	handler := reducerregistry.HandlerFunc(func(context.Context, reducercontract.Intent) (reducercontract.Result, error) {
		return reducercontract.Result{Status: ResultStatusSucceeded}, nil
	})

	definitions := implementedDefaultDomainDefinitions(reducerregistry.DefaultHandlers{
		DeployableUnitCorrelationHandler: handler,
	})
	if got := len(definitions); got != len(reducerregistry.DefaultDomainDefinitions())+1 {
		t.Fatalf("len(implementedDefaultDomainDefinitions()) = %d, want %d", got, len(reducerregistry.DefaultDomainDefinitions())+1)
	}

	registry, err := reducerregistry.NewDefaultRegistry(reducerregistry.DefaultHandlers{
		WorkloadIdentityWriter:           &recordingWorkloadIdentityWriter{},
		DeployableUnitCorrelationHandler: handler,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v, want nil", err)
	}

	def, ok := registry.Definition(DomainDeployableUnitCorrelation)
	if !ok {
		t.Fatal("deployable_unit_correlation definition missing from default registry")
	}
	if def.Domain != DomainDeployableUnitCorrelation {
		t.Fatalf("Definition(DomainDeployableUnitCorrelation).Domain = %q, want %q", def.Domain, DomainDeployableUnitCorrelation)
	}
	if def.Summary == "" {
		t.Fatal("Definition(DomainDeployableUnitCorrelation).Summary = empty, want non-empty")
	}
	if def.Handler == nil {
		t.Fatal("Definition(DomainDeployableUnitCorrelation).Handler = nil, want non-nil")
	}
	if def.TruthContract.CanonicalKind != "deployable_unit_correlation" {
		t.Fatalf("Definition(DomainDeployableUnitCorrelation).TruthContract.CanonicalKind = %q, want %q", def.TruthContract.CanonicalKind, "deployable_unit_correlation")
	}
}

func TestNewDefaultRegistryWiresWorkloadProjectionInputLoader(t *testing.T) {
	t.Parallel()

	inputLoader := &stubWorkloadProjectionInputLoader{}
	platformLookup := &stubInfrastructurePlatformLookup{}

	registry, err := reducerregistry.NewDefaultRegistry(reducerregistry.DefaultHandlers{
		FactLoader:                    &stubFactLoader{},
		WorkloadMaterializer:          workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
		WorkloadProjectionInputLoader: inputLoader,
		InfrastructurePlatformLookup:  platformLookup,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	def, ok := registry.Definition(DomainWorkloadMaterialization)
	if !ok {
		t.Fatal("workload materialization definition missing")
	}
	handler, ok := def.Handler.(correlation.WorkloadMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want WorkloadMaterializationHandler", def.Handler)
	}
	if handler.InputLoader != inputLoader {
		t.Fatalf("InputLoader = %T, want %T", handler.InputLoader, inputLoader)
	}
	if handler.InfrastructurePlatformLookup != platformLookup {
		t.Fatalf(
			"InfrastructurePlatformLookup = %T, want %T",
			handler.InfrastructurePlatformLookup,
			platformLookup,
		)
	}
}

// TestNewDefaultRegistryWiresHandlesRoutePresenceWriterIndependently proves the
// workload materialization handler is fed the handles_route (repo_id, path)
// presence writer (#2809), NOT the secrets/IAM uid presence writer (#1380). The
// two are distinct DefaultHandlers fields so cloud/Kubernetes materializers stay
// nil unless secrets/IAM is enabled, and handles_route presence is published
// whenever its own gate is on.
func TestNewDefaultRegistryWiresHandlesRoutePresenceWriterIndependently(t *testing.T) {
	t.Parallel()

	secretsIAMWriter := &recordingPresenceWriter{}
	handlesRouteWriter := &recordingPresenceWriter{}

	registry, err := reducerregistry.NewDefaultRegistry(reducerregistry.DefaultHandlers{
		FactLoader:                    &stubFactLoader{},
		WorkloadMaterializer:          workload.NewWorkloadMaterializer(&recordingCypherExecutor{}),
		WorkloadProjectionInputLoader: &stubWorkloadProjectionInputLoader{},
		SupplyChainSecurityHandlers: reducerregistry.SupplyChainSecurityHandlers{
			EndpointPresenceWriter:            secretsIAMWriter,
			APIEndpointRepoPathPresenceWriter: handlesRouteWriter,
		},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}

	def, ok := registry.Definition(DomainWorkloadMaterialization)
	if !ok {
		t.Fatal("workload materialization definition missing")
	}
	handler, ok := def.Handler.(correlation.WorkloadMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want WorkloadMaterializationHandler", def.Handler)
	}
	if handler.EndpointPresenceWriter != readiness.EndpointPresenceWriter(handlesRouteWriter) {
		t.Fatalf("workload handler presence writer = %p, want the handles_route writer %p (not the secrets/IAM writer %p)",
			handler.EndpointPresenceWriter, handlesRouteWriter, secretsIAMWriter)
	}
}
