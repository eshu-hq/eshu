// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/component/extension"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeTerraformStateActivationGitReadiness struct {
	ready map[string]bool
	err   error
}

func (f fakeTerraformStateActivationGitReadiness) GitGenerationCommitted(_ context.Context, repoID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.ready[repoID], nil
}

type fakeTerraformStateActivationBackendReader struct {
	candidates []terraformstate.DiscoveryCandidate
	err        error
}

func (f fakeTerraformStateActivationBackendReader) TerraformStateCandidates(
	context.Context,
	terraformstate.DiscoveryQuery,
) ([]terraformstate.DiscoveryCandidate, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.candidates, nil
}

func terraformStateComponentActivationInstance(
	t *testing.T,
	now time.Time,
	componentConfig json.RawMessage,
) workflow.CollectorInstance {
	t.Helper()
	host := &component.ActivationHostClaimMetadata{
		SourceSystem: string(scope.CollectorTerraformState),
		Scope: component.ActivationHostClaimScope{
			ID:   "component:terraform-state-primary",
			Kind: "component",
		},
	}
	cfg := activation.Config{
		SchemaVersion:    activation.ConfigSchema,
		ComponentID:      "dev.eshu.collector.terraform-state",
		ComponentVersion: "0.1.0",
		Publisher:        "eshu-hq",
		ManifestDigest:   "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ConfigHandle:     "handle-tfstate-1",
		Host:             host,
		Runtime: activation.RuntimeConfig{
			SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
			Adapter:     component.RuntimeAdapterProcess,
		},
		ComponentConfig: componentConfig,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	return workflow.CollectorInstance{
		InstanceID:     "terraform-state-primary",
		CollectorKind:  scope.CollectorTerraformState,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(raw),
		CreatedAt:      now,
		UpdatedAt:      now,
		LastObservedAt: now,
	}
}

// TestScheduleComponentExtensionWorkDerivesTerraformStateScopes proves AC1:
// a terraform_state component activation derives per-state
// state_snapshot:<backend>:<ScopeLocatorHash> work items from both Git
// backend facts and operator seeds via planner/tfstate, and does not enqueue
// a host-scope item when discovery is active.
func TestScheduleComponentExtensionWorkDerivesTerraformStateScopes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 14, 0, 0, 0, time.UTC)
	componentConfig := json.RawMessage(`{
		"target_scopes": [{
			"target_scope_id": "prod-aws",
			"provider": "aws",
			"deployment_mode": "account_local",
			"credential_mode": "local_workload_identity",
			"allowed_regions": ["us-east-1"],
			"allowed_backends": ["s3"]
		}],
		"discovery": {
			"graph": true,
			"backend_filters": [{
				"target_scope_id": "prod-aws",
				"backend_kind": "s3",
				"bucket": "tfstate-graph-bucket",
				"region": "us-east-1"
			}],
			"seeds": [{
				"kind": "s3",
				"target_scope_id": "prod-aws",
				"bucket": "tfstate-seed-bucket",
				"key": "envs/prod/terraform.tfstate",
				"region": "us-east-1"
			}]
		}
	}`)
	instance := terraformStateComponentActivationInstance(t, now, componentConfig)
	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}

	gitLocator := "s3://tfstate-graph-bucket/app/terraform.tfstate"
	seedLocator := "s3://tfstate-seed-bucket/envs/prod/terraform.tfstate"
	wantGitScope, err := scope.NewTerraformStateSnapshotScope("repo-app", "s3", gitLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(git) error = %v", err)
	}
	wantSeedScope, err := scope.NewTerraformStateSnapshotScope("", "s3", seedLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(seed) error = %v", err)
	}

	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: mustParseExtensionEgressPolicy(t, `{"mode":"broad"}`),
		},
		Store:                     store,
		ComponentExtensionPlanner: extension.WorkPlanner{},
		TerraformStatePlanner: tfstate.WorkPlanner{
			GitReadiness: fakeTerraformStateActivationGitReadiness{ready: map[string]bool{"repo-app": true}},
			BackendFacts: fakeTerraformStateActivationBackendReader{
				candidates: []terraformstate.DiscoveryCandidate{{
					Source: terraformstate.DiscoveryCandidateSourceGraph,
					RepoID: "repo-app",
					State:  terraformstate.StateKey{BackendKind: terraformstate.BackendS3, Locator: gitLocator},
					Region: "us-east-1",
				}},
			},
		},
		Clock: func() time.Time { return now },
	}

	if err := service.scheduleComponentExtensionWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleComponentExtensionWork() error = %v, want nil", err)
	}

	if got, want := len(store.enqueuedItems), 2; got != want {
		t.Fatalf("enqueued items = %d, want %d (%+v)", got, want, store.enqueuedItems)
	}
	gotScopes := map[string]workflow.WorkItem{}
	for _, item := range store.enqueuedItems {
		gotScopes[item.ScopeID] = item
		if item.CollectorKind != scope.CollectorTerraformState {
			t.Fatalf("item CollectorKind = %q, want %q", item.CollectorKind, scope.CollectorTerraformState)
		}
		if item.ScopeID == "component:terraform-state-primary" {
			t.Fatalf("unexpected host-scope item %q when discovery derives per-state scopes", item.ScopeID)
		}
	}
	if _, ok := gotScopes[wantGitScope.ScopeID]; !ok {
		t.Fatalf("missing git-derived scope %q in %v", wantGitScope.ScopeID, gotScopes)
	}
	if got := gotScopes[wantGitScope.ScopeID].AcceptanceUnitID; got != "repo-app" {
		t.Fatalf("git-derived item AcceptanceUnitID = %q, want %q", got, "repo-app")
	}
	if _, ok := gotScopes[wantSeedScope.ScopeID]; !ok {
		t.Fatalf("missing seed-derived scope %q in %v", wantSeedScope.ScopeID, gotScopes)
	}
}

// TestScheduleComponentExtensionWorkTerraformStateWaitsOnGitGeneration proves
// a terraform_state activation waiting on an uncommitted git repository
// logs waiting_on_git_generation and does not fail the reconcile pass.
func TestScheduleComponentExtensionWorkTerraformStateWaitsOnGitGeneration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 14, 0, 0, 0, time.UTC)
	componentConfig := json.RawMessage(`{
		"discovery": {
			"graph": true,
			"local_repos": ["repo-uncommitted"]
		}
	}`)
	instance := terraformStateComponentActivationInstance(t, now, componentConfig)
	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}
	var logs bytes.Buffer

	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: mustParseExtensionEgressPolicy(t, `{"mode":"broad"}`),
		},
		Store:                     store,
		Logger:                    slog.New(slog.NewJSONHandler(&logs, nil)),
		ComponentExtensionPlanner: extension.WorkPlanner{},
		TerraformStatePlanner: tfstate.WorkPlanner{
			GitReadiness: fakeTerraformStateActivationGitReadiness{ready: map[string]bool{"repo-uncommitted": false}},
		},
		Clock: func() time.Time { return now },
	}

	if err := service.scheduleComponentExtensionWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleComponentExtensionWork() error = %v, want nil while waiting on git generation", err)
	}
	if len(store.enqueuedItems) != 0 {
		t.Fatalf("enqueued items = %d, want 0 while waiting on git generation", len(store.enqueuedItems))
	}
	if !strings.Contains(logs.String(), "waiting_on_git_generation") {
		t.Fatalf("logs = %s, want waiting_on_git_generation status", logs.String())
	}
}

// TestScheduleComponentExtensionWorkTerraformStateHonorsEgressDeny proves a
// denied extension egress policy blocks derived terraform_state planning.
func TestScheduleComponentExtensionWorkTerraformStateHonorsEgressDeny(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 6, 14, 0, 0, 0, time.UTC)
	componentConfig := json.RawMessage(`{
		"target_scopes": [{
			"target_scope_id": "prod-aws",
			"provider": "aws",
			"deployment_mode": "account_local",
			"credential_mode": "local_workload_identity",
			"allowed_regions": ["us-east-1"],
			"allowed_backends": ["s3"]
		}],
		"discovery": {
			"seeds": [{
				"kind": "s3",
				"target_scope_id": "prod-aws",
				"bucket": "tfstate-seed-bucket",
				"key": "envs/prod/terraform.tfstate",
				"region": "us-east-1"
			}]
		}
	}`)
	instance := terraformStateComponentActivationInstance(t, now, componentConfig)
	store := &fakeStore{instances: []workflow.CollectorInstance{instance}}
	service := Service{
		Config: Config{
			DeploymentMode:        deploymentModeActive,
			ClaimsEnabled:         true,
			ReconcileInterval:     time.Hour,
			ExtensionEgressPolicy: mustParseExtensionEgressPolicy(t, `{"mode":"restricted"}`),
		},
		Store:                     store,
		ComponentExtensionPlanner: extension.WorkPlanner{},
		TerraformStatePlanner:     tfstate.WorkPlanner{},
		Clock:                     func() time.Time { return now },
	}

	if err := service.scheduleComponentExtensionWork(context.Background(), now, []workflow.CollectorInstance{instance}); err != nil {
		t.Fatalf("scheduleComponentExtensionWork() error = %v, want nil", err)
	}
	if len(store.enqueuedItems) != 0 {
		t.Fatalf("enqueued items = %d, want 0 under egress deny", len(store.enqueuedItems))
	}
}

// TestActivationCarriesComponentConfigForTerraformState proves registry
// readback preserves discovery/seeds/filters on activation.Config.ComponentConfig
// for terraform_state activations and refuses malformed discovery blocks at startup.
func TestActivationCarriesComponentConfigForTerraformState(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.yaml")
	manifestYAML := `apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.eshu.collector.terraform-state
  name: Terraform state collector
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.2.0"
  componentType: collector
  collectorKinds:
    - terraform_state
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: oci
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/eshu-collector-terraform-state@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  emittedFacts:
    - kind: terraform_state_snapshot
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - observed
  consumerContracts:
    reducer:
      phases:
        - source_evidence_only:no_graph_truth
  telemetry:
    metricsPrefix: eshu_dp_tfstate_
`
	if err := os.WriteFile(manifestPath, []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	home := filepath.Join(dir, "components")
	registry := component.NewRegistry(home)
	for _, factKind := range []string{"terraform_state_snapshot", "terraform_state_resource"} {
		if err := registry.RecordGrant(component.ProducerGrant{
			ProducerID:     "dev.eshu.collector.terraform-state",
			Version:        "0.1.0",
			Kind:           factKind,
			SchemaVersions: []string{"1.0.0"},
			Scope:          "terraform_state",
			ExpiresAt:      time.Now().UTC().Add(time.Hour),
		}); err != nil {
			t.Fatalf("RecordGrant(%s) error = %v", factKind, err)
		}
	}
	grants, err := registry.ProducerGrants()
	if err != nil {
		t.Fatalf("ProducerGrants() error = %v", err)
	}
	manifest, err := component.LoadManifestWithGrants(manifestPath, grants)
	if err != nil {
		t.Fatalf("LoadManifestWithGrants() error = %v", err)
	}
	policy := component.Policy{
		Mode:              component.TrustModeAllowlist,
		AllowedIDs:        []string{"dev.eshu.collector.terraform-state"},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "v0.1.0",
	}
	verification := policy.VerifyWithGrants(context.Background(), manifest, grants)
	if !verification.Allowed {
		t.Fatalf("policy denied manifest: %#v", verification)
	}
	if _, err := registry.Install(manifestPath, verification); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "activation.yaml")
	rawActivation := `host:
  sourceSystem: terraform_state
  scope:
    id: component:terraform-state-primary
    kind: component
config:
  target_scopes:
    - target_scope_id: prod-aws
      provider: aws
      deployment_mode: account_local
      credential_mode: local_workload_identity
      allowed_regions: [us-east-1]
      allowed_backends: [s3]
  discovery:
    graph: true
    backend_filters:
      - target_scope_id: prod-aws
        backend_kind: s3
        bucket: tfstate-prod
        region: us-east-1
`
	if err := os.WriteFile(configPath, []byte(rawActivation), 0o600); err != nil {
		t.Fatalf("write activation config: %v", err)
	}
	if _, err := registry.Enable("dev.eshu.collector.terraform-state", component.Activation{
		InstanceID:    "terraform-state-primary",
		Mode:          string(workflow.CollectorModeScheduled),
		ClaimsEnabled: true,
		ConfigPath:    configPath,
	}); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}

	desired, _, _, err := componentCollectorInstancesFromEnv(componentCoordinatorEnv(home, map[string]string{
		"ESHU_COMPONENT_ALLOW_IDS": "dev.eshu.collector.terraform-state",
	}), nil, "")
	if err != nil {
		t.Fatalf("componentCollectorInstancesFromEnv() error = %v", err)
	}
	if len(desired) != 1 {
		t.Fatalf("desired instances = %d, want 1", len(desired))
	}
	parsed, ok, err := activation.ParseConfig(desired[0].Configuration)
	if err != nil || !ok {
		t.Fatalf("activation.ParseConfig() = (%v, %v), want valid activation config", ok, err)
	}
	if len(parsed.ComponentConfig) == 0 {
		t.Fatal("activation ComponentConfig is empty, want discovery/target_scopes preserved for terraform_state")
	}
	if !strings.Contains(string(parsed.ComponentConfig), `"tfstate-prod"`) {
		t.Fatalf("ComponentConfig = %s, want tfstate-prod filter preserved", string(parsed.ComponentConfig))
	}

	bad := terraformStateComponentActivationInstance(t, time.Now().UTC(), json.RawMessage(`{"discovery":{}}`))
	if err := checkActivationDocumentDerivation(scope.CollectorTerraformState, bad.Configuration); err == nil {
		t.Fatal("checkActivationDocumentDerivation() error = nil, want validation failure for empty discovery")
	}

	fileFixture := terraformStateComponentActivationInstance(t, time.Now().UTC(), json.RawMessage(`{"source":{"input":"testdata/complete.json"}}`))
	if err := checkActivationDocumentDerivation(scope.CollectorTerraformState, fileFixture.Configuration); err != nil {
		t.Fatalf("checkActivationDocumentDerivation(file fixture) error = %v, want nil", err)
	}
}
