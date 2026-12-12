// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

// TestSnapshotPathDeclaredEnvironmentReachesEntityMetadata is the issue #12642
// regression on the production path: snapshot -> parser -> content_entity fact
// -> the projector's entity metadata. Before it, the IaC and GitOps parsers
// emitted no environment at all, so content_entities.metadata->>'environment'
// was empty for every K8sResource, KustomizeOverlay, and TerraformResource and
// count_infra_resources reported them all as "unknown".
//
// The repository is cloned under .../environments/prod/ on purpose: where the
// operator keeps a checkout must not decide the environment of what is in it.
func TestSnapshotPathDeclaredEnvironmentReachesEntityMetadata(t *testing.T) {
	root := filepath.Join(t.TempDir(), "environments", "prod", "gitops")

	const deployment = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n"
	const kustomization = "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../../base\n"
	const terraform = "resource \"aws_s3_bucket\" \"logs\" {\n  bucket = \"logs\"\n}\n"

	type entityKey struct{ entityType, path string }
	want := map[entityKey]string{
		{"K8sResource", "argocd/api/overlays/platform-qa/deployment.yaml"}:         "platform-qa",
		{"K8sResource", "argocd/api/overlays/platform-prod/deployment.yaml"}:       "platform-prod",
		{"K8sResource", "argocd/api/overlays/retail-dev/deployment.yaml"}:          "retail-dev",
		{"KustomizeOverlay", "argocd/api/overlays/retail-qa/kustomization.yaml"}:   "retail-qa",
		{"KustomizeOverlay", "argocd/api/overlays/retail-prod/kustomization.yaml"}: "retail-prod",
		{"TerraformResource", "environments/retail-qa/main.tf"}:                    "retail-qa",
		{"K8sResource", "argocd/api/base/deployment.yaml"}:                         "",
		{"TerraformResource", "modules/storage/main.tf"}:                           "",
	}
	bodies := map[string]string{"K8sResource": deployment, "KustomizeOverlay": kustomization, "TerraformResource": terraform}
	for key := range want {
		writeCollectorTestFile(t, filepath.Join(root, filepath.FromSlash(key.path)), bodies[key.entityType])
	}

	snapshot, err := (NativeRepositorySnapshotter{}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v, want nil", err)
	}
	generation := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-12642", time.Now(), snapshot, false, "")

	seen := map[entityKey]bool{}
	for _, fact := range drainFactChannel(generation.Facts) {
		if fact.FactKind != "content_entity" {
			continue
		}
		entityType, _ := fact.Payload["entity_type"].(string)
		path, _ := fact.Payload["relative_path"].(string)
		key := entityKey{entityType, path}
		wantEnvironment, tracked := want[key]
		if !tracked {
			continue
		}
		seen[key] = true

		got, present := canonical.EntityMetadataFromPayload(fact.Payload)["environment"]
		if wantEnvironment == "" {
			if present {
				t.Errorf("%s %s environment = %#v, want the key absent", entityType, path, got)
			}
			continue
		}
		if got != wantEnvironment {
			t.Errorf("%s %s environment = %#v, want %q", entityType, path, got, wantEnvironment)
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("no content_entity fact for %s %s; the assertion above never ran for it", key.entityType, key.path)
		}
	}
}
