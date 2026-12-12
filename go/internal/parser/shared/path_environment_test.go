// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"path/filepath"
	"testing"
)

func pathEnvironmentPayload() map[string]any {
	return map[string]any{
		"k8s_resources": []map[string]any{{"name": "api"}, {"name": "worker"}},
		"variables":     []map[string]any{{"name": "region"}},
	}
}

func TestApplyPathEnvironmentStampsNamedBuckets(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator), "work", "repos", "gitops")
	payload := pathEnvironmentPayload()

	ApplyPathEnvironment(payload, root, filepath.Join(root, "argocd", "api", "overlays", "platform-qa", "deployment.yaml"), "k8s_resources", "helm_charts")

	for _, row := range payload["k8s_resources"].([]map[string]any) {
		if got := row["environment"]; got != "platform-qa" {
			t.Fatalf("k8s_resources row %v environment = %#v, want platform-qa", row["name"], got)
		}
	}
	if _, present := payload["variables"].([]map[string]any)[0]["environment"]; present {
		t.Fatal("ApplyPathEnvironment stamped a bucket it was not asked to stamp")
	}
	if _, present := payload["helm_charts"]; present {
		t.Fatal("ApplyPathEnvironment created a bucket that the payload did not carry")
	}
}

func TestApplyPathEnvironmentLeavesUndeclaredPathsAlone(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator), "work", "repos", "gitops")
	payload := pathEnvironmentPayload()

	ApplyPathEnvironment(payload, root, filepath.Join(root, "base", "deployment.yaml"), "k8s_resources")

	for _, row := range payload["k8s_resources"].([]map[string]any) {
		if _, present := row["environment"]; present {
			t.Fatalf("row %v carries environment %#v, want the key absent", row["name"], row["environment"])
		}
	}
}

// A checkout directory is where the operator put the clone, not something the
// repository author declared, so environment-looking directories above the
// repository root must never reach the entities inside it.
func TestApplyPathEnvironmentIgnoresDirectoriesAboveTheRepositoryRoot(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator), "data", "environments", "prod", "overlays", "blue", "gitops")

	undeclared := pathEnvironmentPayload()
	ApplyPathEnvironment(undeclared, root, filepath.Join(root, "base", "deployment.yaml"), "k8s_resources")
	if got, present := undeclared["k8s_resources"].([]map[string]any)[0]["environment"]; present {
		t.Fatalf("environment = %#v, want the key absent for a path with no in-repository declaration", got)
	}

	declared := pathEnvironmentPayload()
	ApplyPathEnvironment(declared, root, filepath.Join(root, "overlays", "retail-prod", "deployment.yaml"), "k8s_resources")
	if got := declared["k8s_resources"].([]map[string]any)[0]["environment"]; got != "retail-prod" {
		t.Fatalf("environment = %#v, want retail-prod from the in-repository overlay", got)
	}
}

func TestApplyPathEnvironmentIgnoresPathsOutsideTheRepositoryRoot(t *testing.T) {
	t.Parallel()

	root := filepath.Join(string(filepath.Separator), "work", "repos", "gitops")
	payload := pathEnvironmentPayload()

	ApplyPathEnvironment(payload, root, filepath.Join(string(filepath.Separator), "work", "repos", "other", "overlays", "prod", "deployment.yaml"), "k8s_resources")

	if got, present := payload["k8s_resources"].([]map[string]any)[0]["environment"]; present {
		t.Fatalf("environment = %#v, want the key absent for a path outside the repository root", got)
	}
}

// Callers that parse one file without a repository (fixtures, focused tests)
// pass no root; the path they hand over is then the only layout there is.
func TestApplyPathEnvironmentReadsTheGivenPathWithoutARepositoryRoot(t *testing.T) {
	t.Parallel()

	payload := pathEnvironmentPayload()

	ApplyPathEnvironment(payload, "", filepath.Join("environments", "retail-qa", "main.tf"), "k8s_resources")

	if got := payload["k8s_resources"].([]map[string]any)[0]["environment"]; got != "retail-qa" {
		t.Fatalf("environment = %#v, want retail-qa", got)
	}
}

func TestApplyPathEnvironmentPreservesExplicitRowEnvironment(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"k8s_resources": []map[string]any{
			{"name": "explicit", "environment": "custom-env"},
			{"name": "blank", "environment": "   "},
			{"name": "unset"},
		},
	}

	ApplyPathEnvironment(payload, "", filepath.Join("overlays", "platform-qa", "deploy.yaml"), "k8s_resources")

	rows := payload["k8s_resources"].([]map[string]any)
	if got := rows[0]["environment"]; got != "custom-env" {
		t.Fatalf("explicit row environment = %#v, want custom-env", got)
	}
	if got := rows[1]["environment"]; got != "platform-qa" {
		t.Fatalf("blank row environment = %#v, want platform-qa", got)
	}
	if got := rows[2]["environment"]; got != "platform-qa" {
		t.Fatalf("unset row environment = %#v, want platform-qa", got)
	}
}
