// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
)

func TestDispatchToolCollectorStatusAllowsScopedRoute(t *testing.T) {
	t.Parallel()
	const (
		privateInstanceID  = "collector-private-tenant"
		privateDisplayName = "private tenant collector"
		privateSource      = "source-system-private"
		privateConflictKey = "repo://private/repository"
	)
	now := time.Date(2026, 6, 10, 5, 35, 0, 0, time.UTC)
	statusHandler := &query.StatusHandler{
		StatusReader: fakeScopedStatusReader{snapshot: statuspkg.RawSnapshot{
			AsOf: now,
			Coordinator: &statuspkg.CoordinatorSnapshot{
				CollectorInstances: []collector.InstanceSummary{{
					InstanceID:     privateInstanceID,
					CollectorKind:  "aws",
					Mode:           "continuous",
					DisplayName:    privateDisplayName,
					Enabled:        true,
					ClaimsEnabled:  true,
					LastObservedAt: now,
					UpdatedAt:      now,
				}},
			},
			CollectorFactEvidence: []collector.FactEvidence{{
				InstanceID:       privateInstanceID,
				CollectorKind:    "aws",
				EvidenceSource:   "collector_fact",
				SourceSystems:    []string{privateSource},
				ObservationCount: 7,
				LastObservedAt:   now,
				UpdatedAt:        now,
			}},
			QueueBlockages: []queue.Blockage{{
				Stage: "collector", Domain: "hosted_collection",
				ConflictKey: privateConflictKey, Blocked: 1,
			}},
		}},
		Profile: query.ProfileProduction,
	}
	mux := http.NewServeMux()
	statusHandler.Mount(mux)

	env, value := runScopedTool(t, scopedHandler(mux), "list_collectors", map[string]any{})
	assertScopedRedacted(t, "collector", scopedPayloadJSON(t, env, value),
		"instance_id", "display_name", "source_systems", "detail", "conflict_key",
		"tenant-a", "workspace-a", privateInstanceID, privateDisplayName, privateSource, privateConflictKey)
}

func TestDispatchToolIngesterStatusAllowsScopedRoutes(t *testing.T) {
	t.Parallel()
	const (
		privateInstanceID  = "collector-private-tenant"
		privateDisplayName = "private tenant collector"
		privateConflictKey = "repo://private/repository"
	)
	now := time.Date(2026, 6, 10, 5, 5, 0, 0, time.UTC)
	var selected statuspkg.SnapshotSelection
	statusHandler := &query.StatusHandler{
		StatusReader: fakeScopedStatusReader{
			selection: &selected,
			snapshot: statuspkg.RawSnapshot{
				AsOf: now,
				Coordinator: &statuspkg.CoordinatorSnapshot{
					CollectorInstances: []collector.InstanceSummary{{
						InstanceID:     privateInstanceID,
						CollectorKind:  "git",
						Mode:           "continuous",
						DisplayName:    privateDisplayName,
						Enabled:        true,
						LastObservedAt: now,
						UpdatedAt:      now,
					}},
					ActiveClaims: 1,
				},
				QueueBlockages: []queue.Blockage{{
					Stage: "reducer", Domain: "repository_projection",
					ConflictKey: privateConflictKey, Blocked: 1,
				}},
			},
		},
		Profile: query.ProfileProduction,
	}
	mux := http.NewServeMux()
	statusHandler.Mount(mux)
	handler := scopedHandler(mux)

	env, value := runScopedTool(t, handler, "list_ingesters", map[string]any{})
	assertScopedRedacted(t, "ingester", scopedPayloadJSON(t, env, value),
		"conflict_key", "tenant-a", "workspace-a",
		privateInstanceID, privateDisplayName, privateConflictKey)
	// list_ingesters renders no Terraform-state section, so it skips those
	// reads (#7009). Reset the recorder so the detail call proves its own read.
	if !selected.SkipTerraformStateEvidence {
		t.Fatal("list_ingesters read Terraform evidence it never renders")
	}
	selected = statuspkg.SnapshotSelection{}

	env, value = runScopedTool(t, handler, "get_ingester_status", map[string]any{"ingester": "repository"})
	assertScopedRedacted(t, "ingester", scopedPayloadJSON(t, env, value),
		"conflict_key", "tenant-a", "workspace-a",
		privateInstanceID, privateDisplayName, privateConflictKey)
	if !selected.SkipTerraformStateEvidence {
		t.Fatal("get_ingester_status did not select detail read")
	}
}

func TestDispatchToolComponentExtensionsAllowsScopedRoutes(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const componentID = "dev.eshu.collector.aws"
	installComponentForScopedTest(t, home, componentID, "AWS cloud scanner")
	manifestPath := filepath.Join(home, "packages", componentID, "0.1.0", "manifest.yaml")
	if err := os.Remove(manifestPath); err != nil {
		t.Fatalf("os.Remove(%q) error = %v, want nil", manifestPath, err)
	}

	componentHandler := &query.ComponentExtensionsHandler{
		ComponentHome: home,
		Profile:       query.ProfileProduction,
	}
	mux := http.NewServeMux()
	componentHandler.Mount(mux)
	handler := scopedHandler(mux)

	env, _ := runScopedTool(t, handler, "list_component_extensions", map[string]any{"limit": float64(1)})
	assertComponentExtensionResult(t, env, "component_extensions.inventory", home, manifestPath)

	env, _ = runScopedTool(t, handler, "get_component_extension_diagnostics", map[string]any{"component_id": componentID})
	assertComponentExtensionResult(t, env, "component_extensions.diagnostics", home, manifestPath)
}

func assertComponentExtensionResult(
	t *testing.T,
	env *querycontract.ResponseEnvelope,
	capability string,
	forbiddenValues ...string,
) {
	t.Helper()
	if env == nil {
		t.Fatal("envelope is nil, want component extension envelope")
	}
	if env.Truth == nil || env.Truth.Capability != capability {
		t.Fatalf("truth = %#v, want capability %q", env.Truth, capability)
	}
	raw := scopedPayloadJSON(t, env, nil)
	for _, want := range []string{
		`"trust_decision"`, `"policy_gate"`, `"last_conformance_proof"`,
		`"scheduler_state"`, `"read_model_availability"`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("component extension dispatch missing %s: %s", want, raw)
		}
	}
	assertScopedRedacted(t, "component extension", raw,
		append([]string{"manifest.yaml", "manifest_path", "config_path"}, forbiddenValues...)...)
}

func installComponentForScopedTest(t *testing.T, home, componentID, name string) {
	t.Helper()
	registry := component.NewRegistry(home)
	manifestPath := writeScopedComponentManifest(t, componentID, name)
	manifest, err := component.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest() error = %v", err)
	}
	policy := component.Policy{
		Mode:              component.TrustModeAllowlist,
		AllowedIDs:        []string{componentID},
		AllowedPublishers: []string{"eshu-hq"},
		CoreVersion:       "v0.0.5",
	}
	if _, err := registry.Install(manifestPath, policy.Verify(manifest)); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
}

func writeScopedComponentManifest(t *testing.T, componentID, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	body := strings.ReplaceAll(`apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: COMPONENT_ID
  name: COMPONENT_NAME
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.1"
  componentType: collector
  collectorKinds:
    - aws
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: process
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/aws@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  emittedFacts:
    - kind: FACT_KIND
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - observed
  consumerContracts:
    reducer:
      phases:
        - source_evidence_only:no_graph_truth
`, "COMPONENT_ID", componentID)
	body = strings.ReplaceAll(body, "COMPONENT_NAME", name)
	body = strings.ReplaceAll(body, "FACT_KIND", componentID+".observation")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q) error = %v", path, err)
	}
	return path
}
