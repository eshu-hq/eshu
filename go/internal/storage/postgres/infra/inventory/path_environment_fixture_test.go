// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

type pathEnvironmentFixtureFile struct {
	path, bucket, label, body string
}

const (
	pathEnvDeployment    = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: api\n"
	pathEnvKustomization = "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../../base\n"
	pathEnvTerraform     = "resource \"aws_s3_bucket\" \"logs\" {\n  bucket = \"logs\"\n}\n"
)

var pathEnvironmentFixtureFiles = []pathEnvironmentFixtureFile{
	{"argocd/api/overlays/platform-qa/deployment.yaml", "k8s_resources", "K8sResource", pathEnvDeployment},
	{"argocd/api/overlays/platform-qa/kustomization.yaml", "kustomize_overlays", "KustomizeOverlay", pathEnvKustomization},
	{"argocd/api/overlays/platform-prod/deployment.yaml", "k8s_resources", "K8sResource", pathEnvDeployment},
	{"argocd/api/overlays/retail-dev/deployment.yaml", "k8s_resources", "K8sResource", pathEnvDeployment},
	{"argocd/api/overlays/retail-qa/deployment.yaml", "k8s_resources", "K8sResource", pathEnvDeployment},
	{"argocd/api/overlays/retail-prod/kustomization.yaml", "kustomize_overlays", "KustomizeOverlay", pathEnvKustomization},
	{"argocd/api/base/deployment.yaml", "k8s_resources", "K8sResource", pathEnvDeployment},
	{"argocd/api/base/kustomization.yaml", "kustomize_overlays", "KustomizeOverlay", pathEnvKustomization},
	{"environments/retail-qa/main.tf", "terraform_resources", "TerraformResource", pathEnvTerraform},
	{"modules/storage/main.tf", "terraform_resources", "TerraformResource", pathEnvTerraform},
}

func loadRecordedPathEnvironmentMetadata(t *testing.T) map[string]string {
	t.Helper()
	recordedBytes, err := os.ReadFile(filepath.Join("testdata", "path_environment.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded fixture: %v", err)
	}
	var recorded struct {
		SourceSHA256 map[string]string `json:"source_sha256"`
		Recorded     struct {
			Scope struct {
				Facts []struct {
					Payload struct {
						RelativePath   string         `json:"relative_path"`
						ParsedFileData map[string]any `json:"parsed_file_data"`
					} `json:"payload"`
				} `json:"facts"`
			} `json:"scope"`
		} `json:"recorded"`
	}
	if err := json.Unmarshal(recordedBytes, &recorded); err != nil {
		t.Fatalf("unmarshal recorded fixture: %v", err)
	}
	parsedByPath := make(map[string]map[string]any, len(recorded.Recorded.Scope.Facts))
	for _, fact := range recorded.Recorded.Scope.Facts {
		parsedByPath[fact.Payload.RelativePath] = fact.Payload.ParsedFileData
	}

	metadataByPath := make(map[string]string, len(pathEnvironmentFixtureFiles))
	for _, file := range pathEnvironmentFixtureFiles {
		sum := sha256.Sum256([]byte(file.body))
		if got, want := hex.EncodeToString(sum[:]), recorded.SourceSHA256[file.path]; got != want {
			t.Fatalf("%s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -tree", file.path, got, want)
		}
		payload, ok := parsedByPath[file.path]
		if !ok {
			t.Fatalf("recorded fixture missing parsed_file_data for %s", file.path)
		}
		rawRows, _ := payload[file.bucket].([]any)
		if len(rawRows) != 1 {
			t.Fatalf("%s %s rows = %d, want 1", file.path, file.bucket, len(rawRows))
		}
		row, ok := rawRows[0].(map[string]any)
		if !ok {
			t.Fatalf("%s %s[0] = %T, want map[string]any", file.path, file.bucket, rawRows[0])
		}
		metadata, err := json.Marshal(canonical.EntityMetadataFromPayload(row))
		if err != nil {
			t.Fatalf("marshal %s metadata: %v", file.path, err)
		}
		metadataByPath[file.path] = string(metadata)
	}
	return metadataByPath
}

func TestRecordedPathEnvironmentFixtureMatchesSourceDigests(t *testing.T) {
	t.Parallel()
	metadataByPath := loadRecordedPathEnvironmentMetadata(t)
	if len(metadataByPath) != len(pathEnvironmentFixtureFiles) {
		t.Fatalf("loaded %d fixtures, want %d", len(metadataByPath), len(pathEnvironmentFixtureFiles))
	}
}
