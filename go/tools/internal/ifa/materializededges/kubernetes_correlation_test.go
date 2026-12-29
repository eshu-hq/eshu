// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

func kubernetesCorrelationOduForTest(t *testing.T) ifa.Odu {
	t.Helper()
	odu, ok := ifa.CatalogByName()[ifa.KubernetesCorrelationFamilyOduName]
	if !ok {
		t.Fatalf("Odù %q is not in ifa.Catalog()", ifa.KubernetesCorrelationFamilyOduName)
	}
	return odu
}

// TestKubernetesCorrelationResolutionModesAreExactlyTheWritersTwo pins the
// closed set of resolution_mode values accepted by the materialized-edge guard.
func TestKubernetesCorrelationResolutionModesAreExactlyTheWritersTwo(t *testing.T) {
	t.Parallel()

	want := map[string]struct{}{
		"digest":               {},
		"owned_pod_cri_digest": {},
	}
	if len(kubernetesCorrelationResolutionModes) != len(want) {
		t.Fatalf("modes = %v, want %v", kubernetesCorrelationResolutionModes, want)
	}
	for mode := range want {
		if _, ok := kubernetesCorrelationResolutionModes[mode]; !ok {
			t.Fatalf("mode %q missing from closed set %v", mode, kubernetesCorrelationResolutionModes)
		}
	}
}

// TestKubernetesCorrelationGuardPinsEachEdgesResolutionMode proves that
// accepting owned_pod_cri_digest in the closed mode set keeps per-edge fixture
// property assertions fail-closed: relabeling a digest edge to
// owned_pod_cri_digest must fail.
func TestKubernetesCorrelationGuardPinsEachEdgesResolutionMode(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(kubernetesCorrelationExpectedEdgesPath(repoRootDir(t)))
	if err != nil {
		t.Fatalf("read expected edges: %v", err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode expected edges: %v", err)
	}
	edges := fixture["edges"].([]any)
	edges[0].(map[string]any)["properties"].(map[string]any)["resolution_mode"] = "owned_pod_cri_digest"
	mutated, err := json.Marshal(fixture)
	if err != nil {
		t.Fatalf("encode mutated fixture: %v", err)
	}
	path := filepath.Join(t.TempDir(), "mutated-expected-edges.json")
	if err := os.WriteFile(path, mutated, 0o600); err != nil {
		t.Fatalf("write mutated fixture: %v", err)
	}

	ok, detail := resolveKubernetesCorrelationMaterializedEdges(kubernetesCorrelationOduForTest(t), path)
	if ok {
		t.Fatalf("guard accepted a fixture that relabeled a digest edge to owned_pod_cri_digest: %s", detail)
	}
}

// TestKubernetesCorrelationGuardAcceptsOwnedPodCRIDigestMode proves an Odù
// producing an owned_pod_cri_digest edge passes the closed resolution_mode
// guard when the fixture pins owned_pod_cri_digest and fails closed when pinned
// to digest.
func TestKubernetesCorrelationGuardAcceptsOwnedPodCRIDigestMode(t *testing.T) {
	t.Parallel()

	const (
		cluster      = "prod-us-east-1"
		namespace    = "checkout"
		registry     = "registry.example.com"
		repository   = "team/checkout"
		digest       = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		imageRef     = registry + "/" + repository + ":v1.2.3"
		resolvedRef  = registry + "/" + repository + "@" + digest
		descriptorID = "oci-descriptor://" + registry + "/" + repository + "@" + digest
		deployID     = "k8s://" + cluster + "/apps/v1/deployments/" + namespace + "/checkout"
		podID        = "k8s://" + cluster + "/core/v1/pods/" + namespace + "/checkout-pod-1"
	)

	odu := ifa.Odu{
		Name: "odu:test-k8s-owned-pod-cri-digest",
		Facts: []facts.Envelope{
			{
				FactID:   "deploy-1",
				FactKind: cloud.KubernetesPodTemplateFactKind,
				Payload: map[string]any{
					"cluster_id":             cluster,
					"object_id":              deployID,
					"group_version_resource": "apps/v1/deployments",
					"namespace":              namespace,
					"name":                   "checkout",
					"uid":                    "uid-deploy",
					"service_account":        "default",
					"image_refs":             []string{imageRef},
					"containers":             []any{map[string]any{"name": "app", "image": imageRef, "init": false}},
				},
			},
			{
				FactID:   "pod-1",
				FactKind: cloud.KubernetesPodTemplateFactKind,
				Payload: map[string]any{
					"cluster_id":             cluster,
					"object_id":              podID,
					"group_version_resource": "core/v1/pods",
					"namespace":              namespace,
					"name":                   "checkout-pod-1",
					"uid":                    "uid-pod",
					"service_account":        "default",
					"image_refs":             []string{imageRef},
					"containers": []any{map[string]any{
						"name":                  "app",
						"image":                 imageRef,
						"resolved_image_digest": resolvedRef,
						"init":                  false,
					}},
				},
			},
			{
				FactID:   "rel-owner",
				FactKind: cloud.KubernetesRelationshipFactKind,
				Payload: map[string]any{
					"cluster_id":                  cluster,
					"relationship_type":           "owner_reference",
					"from_object_id":              podID,
					"to_object_id":                deployID,
					"from_group_version_resource": "core/v1/pods",
					"to_group_version_resource":   "apps/v1/deployments",
				},
			},
			{
				FactID:   "oci-1",
				FactKind: chain.OCIImageManifestFactKind,
				Payload: map[string]any{
					"registry":      registry,
					"repository":    repository,
					"repository_id": "oci-registry://" + registry + "/" + repository,
					"digest":        digest,
					"descriptor_id": descriptorID,
				},
			},
		},
	}

	writeFixture := func(t *testing.T, deployMode string) string {
		t.Helper()
		fixture := map[string]any{
			"odu": odu.Name,
			"edges": []map[string]any{
				{
					"relationship_type": "RUNS_IMAGE",
					"source_entity_id":  deployID,
					"target_entity_id":  descriptorID,
					"properties": map[string]string{
						"resolution_mode": deployMode,
						"image_ref":       imageRef,
						"source_digest":   digest,
					},
				},
				{
					"relationship_type": "RUNS_IMAGE",
					"source_entity_id":  podID,
					"target_entity_id":  descriptorID,
					"properties": map[string]string{
						"resolution_mode": "digest",
						"image_ref":       imageRef,
						"source_digest":   digest,
					},
				},
			},
		}
		raw, err := json.Marshal(fixture)
		if err != nil {
			t.Fatalf("marshal fixture: %v", err)
		}
		path := filepath.Join(t.TempDir(), deployMode+".json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		return path
	}

	if ok, detail := resolveKubernetesCorrelationMaterializedEdges(odu, writeFixture(t, "owned_pod_cri_digest")); !ok {
		t.Fatalf("guard rejected valid owned_pod_cri_digest fixture: %s", detail)
	}
	if ok, detail := resolveKubernetesCorrelationMaterializedEdges(odu, writeFixture(t, "digest")); ok {
		t.Fatalf("guard accepted mismatched fixture expecting digest instead of owned_pod_cri_digest: %s", detail)
	}
}
