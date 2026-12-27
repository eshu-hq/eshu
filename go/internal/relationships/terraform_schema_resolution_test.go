// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu-sdk/terraformschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfconfig"
)

func pinnedAWSConfig(constraint, resourceType, name string) string {
	header := ""
	if constraint != "" {
		header = `terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "` + constraint + `" }
  }
}

`
	}
	return header + `resource "` + resourceType + `" "app" {
  name = "` + name + `"
}
`
}

func TestTerraformSchemaResolvesAWSMultiMajorCoexistence(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	tests := []struct {
		name         string
		constraint   string
		resourceType string
		wantMode     string
		wantVersions string
	}{
		{name: "v5-only type on pinned v5", constraint: "~> 5.0", resourceType: "aws_opsworks_application", wantMode: "exact", wantVersions: "5.100.0"},
		{name: "v5-only type on pinned v6", constraint: "~> 6.0", resourceType: "aws_opsworks_application", wantMode: "not_found"},
		{name: "v5-only type unpinned", resourceType: "aws_opsworks_application", wantMode: "union_fallback", wantVersions: "5.100.0"},
		{name: "v6-only type on pinned v6", constraint: "~> 6.0", resourceType: "aws_appsync_api", wantMode: "exact", wantVersions: "6.75.0"},
		{name: "v6-only type on pinned v5", constraint: "~> 5.0", resourceType: "aws_appsync_api", wantMode: "not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			envelope := rawTerraformEnvelope("app.tf", pinnedAWSConfig(tc.constraint, tc.resourceType, "billing-app"))
			catalog := []CatalogEntry{{RepoID: "repo-billing", Aliases: []string{"billing-app"}}}
			evidence, stats := DiscoverEvidenceWithStats([]facts.Envelope{envelope}, catalog)

			if tc.wantMode == "not_found" {
				if len(evidence) != 0 || stats.TerraformSchema.NotFound != 1 {
					t.Fatalf("evidence = %#v, NotFound = %d, want none and 1: sibling majors are never borrowed", evidence, stats.TerraformSchema.NotFound)
				}
				return
			}
			if len(evidence) != 1 {
				t.Fatalf("len(evidence) = %d, want 1: %#v", len(evidence), evidence)
			}
			details := evidence[0].Details
			if got := details["schema_resolution_mode"]; got != tc.wantMode {
				t.Fatalf("schema_resolution_mode = %#v, want %q", got, tc.wantMode)
			}
			if got := details["schema_bundle_versions"]; got != tc.wantVersions {
				t.Fatalf("schema_bundle_versions = %#v, want %q", got, tc.wantVersions)
			}
			if got := details["schema_provider_source"]; got != "hashicorp/aws" {
				t.Fatalf("schema_provider_source = %#v, want hashicorp/aws", got)
			}
			if got := details["identity_key"]; got != "name" {
				t.Fatalf("identity_key = %#v, want name", got)
			}
		})
	}
}

func TestTerraformSchemaNeverUsesSensitiveOrWriteOnlyIdentity(t *testing.T) {
	dir := t.TempDir()
	schema := `{
  "format_version": "1.0",
  "provider_schemas": {
    "registry.terraform.io/acme/acme": {
      "resource_schemas": {
        "acme_secret": {"block": {"attributes": {
          "name":         {"type": "string", "write_only": true},
          "secret_name":  {"type": "string", "sensitive": true},
          "display_name": {"type": "string"}
        }}},
        "acme_token": {"block": {"attributes": {
          "name":       {"type": "string", "sensitive": true},
          "token_name": {"type": "string", "write_only": true}
        }}}
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "acme.json"), []byte(schema), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	useTerraformSchemaDirForTest(t, dir)

	content := `resource "acme_secret" "vault" {
  name         = "leak-write-only"
  secret_name  = "leak-sensitive"
  display_name = "secret-ui"
}

resource "acme_token" "main" {
  name       = "leak-token"
  token_name = "leak-token-name"
}`
	catalog := []CatalogEntry{
		{RepoID: "repo-wo", Aliases: []string{"leak-write-only"}},
		{RepoID: "repo-sensitive", Aliases: []string{"leak-sensitive"}},
		{RepoID: "repo-token", Aliases: []string{"leak-token"}},
		{RepoID: "repo-token-name", Aliases: []string{"leak-token-name"}},
		{RepoID: "repo-ui", Aliases: []string{"secret-ui"}},
	}
	evidence := DiscoverEvidence([]facts.Envelope{rawTerraformEnvelope("secrets.tf", content)}, catalog)
	if got := discoveredCandidates(evidence); len(got) != 1 || got[0] != "repo-ui=secret-ui" {
		t.Fatalf("candidates = %v, want only the non-redacted display_name repo-ui=secret-ui", got)
	}
	if got := evidence[0].Details["identity_key"]; got != "display_name" {
		t.Fatalf("identity_key = %#v, want display_name", got)
	}
}

func TestTerraformSchemaRelationshipGuardsRedactedIdentityKeys(t *testing.T) {
	t.Parallel()

	res := tfconfig.Resource{Type: "acme_widget", Name: "widget-svc", Literals: map[string]string{"name": "leaked", "label": "kept"}}
	for _, tc := range []struct {
		name     string
		resolved terraformschema.ResolvedSchema
		want     string
	}{
		{name: "sensitive path", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"name"}, SensitivePaths: []string{"name"}}, want: "widget-svc"},
		{name: "write-only path", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"name"}, WriteOnlyPaths: []string{"name"}}, want: "widget-svc"},
		{name: "sensitive attribute flag", resolved: terraformschema.ResolvedSchema{
			IdentityKeys: []string{"name"},
			Attributes:   map[string]terraformschema.AttributeSchema{"name": {Sensitive: true}},
		}, want: "widget-svc"},
		{name: "clean identity", resolved: terraformschema.ResolvedSchema{IdentityKeys: []string{"label"}}, want: "kept"},
	} {
		rel, ok := terraformSchemaRelationship(res, tc.resolved)
		if !ok || rel.CandidateName != tc.want {
			t.Fatalf("%s: candidate = %q (ok=%v), want %q", tc.name, rel.CandidateName, ok, tc.want)
		}
	}
}

func TestTerraformSchemaStructuredAndRawFactsAgree(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	raw := rawTerraformEnvelope("queues.tf", `terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}

resource "aws_sqs_queue" "jobs" {
  name = "jobs-queue"
}

resource "kubernetes_deployment" "web-frontend" {
  metadata {
    name = "${var.env}-web"
  }
}`)
	structured := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "queues.tf",
		"parsed_file_data": map[string]any{
			"terraform_resources": []any{
				map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "jobs-queue"}},
				map[string]any{"resource_type": "kubernetes_deployment", "resource_name": "web-frontend", "unknown_attributes": []any{"metadata.name"}},
			},
			"terraform_blocks": []any{map[string]any{
				"required_provider_sources":  "aws=hashicorp/aws",
				"required_provider_versions": map[string]any{"aws": "~> 5.0"},
			}},
		},
	}}
	catalog := []CatalogEntry{
		{RepoID: "repo-jobs", Aliases: []string{"jobs-queue"}},
		{RepoID: "repo-web", Aliases: []string{"web-frontend"}},
	}
	rawEvidence := DiscoverEvidence([]facts.Envelope{raw}, catalog)
	structuredEvidence := DiscoverEvidence([]facts.Envelope{structured}, catalog)
	if len(rawEvidence) != 2 {
		t.Fatalf("len(raw evidence) = %d, want 2: %#v", len(rawEvidence), rawEvidence)
	}
	if !reflect.DeepEqual(rawEvidence, structuredEvidence) {
		t.Fatalf("raw = %#v\nstructured = %#v\nwant identical evidence from both inputs", rawEvidence, structuredEvidence)
	}
}

func TestTerraformSchemaSkipsRawParseWhenParsedResourcesPresent(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	envelope := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "main.tf",
		"content": `resource "aws_sqs_queue" "jobs" {
  name = "raw-only-queue"
}`,
		"parsed_file_data": map[string]any{"terraform_resources": []any{
			map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "parsed-queue"}},
		}},
	}}
	catalog := []CatalogEntry{
		{RepoID: "repo-raw", Aliases: []string{"raw-only-queue"}},
		{RepoID: "repo-parsed", Aliases: []string{"parsed-queue"}},
	}
	if got := discoveredCandidates(DiscoverEvidence([]facts.Envelope{envelope}, catalog)); len(got) != 1 || got[0] != "repo-parsed=parsed-queue" {
		t.Fatalf("candidates = %v, want only repo-parsed=parsed-queue from terraform_resources", got)
	}
}

func TestTerraformSchemaCountsRawParseErrors(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	_, stats := DiscoverEvidenceWithStats([]facts.Envelope{rawTerraformEnvelope("broken.tf", `resource "aws_sqs_queue" "x" {`)}, nil)
	if got := stats.TerraformSchema.ParseErrors; got != 1 {
		t.Fatalf("TerraformSchema.ParseErrors = %d, want 1", got)
	}
}

func TestTerraformSchemaStructuredLockPinDiffersFromRawUnion(t *testing.T) {
	useTerraformSchemaDirForTest(t, "")

	raw := rawTerraformEnvelope("queues.tf", `terraform {
  required_providers {
    aws = { source = "hashicorp/aws" }
  }
}

resource "aws_sqs_queue" "jobs" {
  name = "jobs-queue"
}`)
	structured := facts.Envelope{ScopeID: "repo-infra", Payload: map[string]any{
		"relative_path": "queues.tf",
		"parsed_file_data": map[string]any{
			"terraform_resources": []any{
				map[string]any{"resource_type": "aws_sqs_queue", "resource_name": "jobs", "attributes": map[string]any{"name": "jobs-queue"}},
			},
			"terraform_blocks": []any{map[string]any{
				"required_provider_sources": "aws=hashicorp/aws",
			}},
			"terraform_lock_providers": []any{
				map[string]any{"source": "registry.terraform.io/hashicorp/aws", "version": "5.100.0"},
			},
		},
	}}
	catalog := []CatalogEntry{{RepoID: "repo-jobs", Aliases: []string{"jobs-queue"}}}

	rawEv := DiscoverEvidence([]facts.Envelope{raw}, catalog)
	structEv := DiscoverEvidence([]facts.Envelope{structured}, catalog)
	if len(rawEv) != 1 || len(structEv) != 1 {
		t.Fatalf("len(raw)=%d len(structured)=%d, want 1 each", len(rawEv), len(structEv))
	}
	if got := toDetailsString(rawEv[0].Details["schema_resolution_mode"]); got != "union_fallback" {
		t.Fatalf("raw schema_resolution_mode = %q, want union_fallback", got)
	}
	if got := toDetailsString(structEv[0].Details["schema_resolution_mode"]); got != "exact" {
		t.Fatalf("structured schema_resolution_mode = %q, want exact", got)
	}
	if got := toDetailsString(structEv[0].Details["schema_bundle_versions"]); len(got) < 2 || got[:2] != "5." {
		t.Fatalf("structured schema_bundle_versions = %q, want 5.x bundle", got)
	}
}
