// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestStructuredOnlyCutoverIgnoresRawContentAndReadsParserBuckets(t *testing.T) {
	t.Setenv("ESHU_RELATIONSHIPS_DISABLE_PARSER_ENRICH", "1")

	catalog := []CatalogEntry{
		{RepoID: "repo-payments", Aliases: []string{"payments-service", "example-org/payments-service"}},
		{RepoID: "repo-modules", Aliases: []string{"shared-modules"}},
	}

	t.Run("content-only terraform emits nothing", func(t *testing.T) {
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "payments-service"`,
			},
		}}, catalog)
		if len(evidence) != 0 {
			t.Fatalf("content-only terraform evidence = %#v, want none", evidence)
		}
	})

	t.Run("structured terraform_repo_references emit app_repo evidence", func(t *testing.T) {
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"parsed_file_data": map[string]any{
					"terraform_repo_references": []any{
						map[string]any{"ref_kind": "app_repo", "value": "payments-service", "name": "payments-service"},
					},
				},
			},
		}}, catalog)
		if len(evidence) != 1 || evidence[0].TargetRepoID != "repo-payments" || evidence[0].EvidenceKind != EvidenceKindTerraformAppRepo {
			t.Fatalf("structured terraform evidence = %#v, want one TERRAFORM_APP_REPO to repo-payments", evidence)
		}
	})

	t.Run("content-only compose emits nothing", func(t *testing.T) {
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"artifact_type": "docker_compose",
				"relative_path": "compose.yaml",
				"content":       "services:\n  web:\n    image: payments-service\n",
			},
		}}, catalog)
		if len(evidence) != 0 {
			t.Fatalf("content-only compose evidence = %#v, want none", evidence)
		}
	})

	t.Run("structured docker_compose_services emit image evidence", func(t *testing.T) {
		evidence := DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"artifact_type": "docker_compose",
				"relative_path": "compose.yaml",
				"parsed_file_data": map[string]any{
					"docker_compose_services": []any{
						map[string]any{"name": "web", "image": "payments-service"},
					},
				},
			},
		}}, catalog)
		if len(evidence) != 1 || evidence[0].EvidenceKind != EvidenceKindDockerComposeImage {
			t.Fatalf("structured compose evidence = %#v, want one DOCKER_COMPOSE_IMAGE", evidence)
		}
	})
}
