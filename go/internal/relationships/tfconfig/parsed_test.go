// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfig

import (
	"reflect"
	"testing"
)

func TestFromParsedFileDataAbsentBucket(t *testing.T) {
	t.Parallel()

	if _, ok := FromParsedFileData(map[string]any{"terraform_modules": []any{}}); ok {
		t.Fatal("FromParsedFileData() ok = true, want false without terraform_resources")
	}
	if _, ok := FromParsedFileData(nil); ok {
		t.Fatal("FromParsedFileData(nil) ok = true, want false")
	}
}

func TestFromParsedFileDataDecodesParserRows(t *testing.T) {
	t.Parallel()

	parsed := map[string]any{
		"terraform_resources": []any{
			map[string]any{
				"resource_type":       "kubernetes_deployment",
				"resource_name":       "web",
				"provider_local_name": "kubernetes",
				"attributes": map[string]any{
					"metadata.name": "web-frontend",
					"replicas":      float64(3),
				},
				"unknown_attributes": []any{"metadata.namespace"},
			},
			map[string]any{"resource_type": "", "resource_name": "skipped"},
			"not-a-row",
		},
		"terraform_blocks": []any{
			map[string]any{
				"required_provider_sources":  "aws=hashicorp/aws,kubernetes=hashicorp/kubernetes",
				"required_provider_versions": map[string]any{"kubernetes": "~> 2.0"},
			},
		},
		"terraform_lock_providers": []any{
			map[string]any{"source": "registry.terraform.io/hashicorp/aws", "version": "6.75.0"},
		},
	}
	file, ok := FromParsedFileData(parsed)
	if !ok {
		t.Fatal("FromParsedFileData() ok = false, want true")
	}
	want := File{
		Resources: []Resource{{
			Type:              "kubernetes_deployment",
			Name:              "web",
			ProviderLocalName: "kubernetes",
			Literals:          map[string]string{"metadata.name": "web-frontend"},
		}},
		RequiredProviders: map[string]ProviderRequirement{
			"aws":        {Source: "hashicorp/aws"},
			"kubernetes": {Source: "hashicorp/kubernetes", Version: "~> 2.0"},
		},
		LockVersions: map[string]string{"registry.terraform.io/hashicorp/aws": "6.75.0"},
	}
	if !reflect.DeepEqual(file, want) {
		t.Fatalf("FromParsedFileData() = %#v, want %#v", file, want)
	}
}

func TestFromParsedFileDataMatchesRawParse(t *testing.T) {
	t.Parallel()

	raw := mustParse(t, "main.tf", `terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}
resource "aws_sqs_queue" "jobs" {
  name = "jobs-queue"
}
`)
	structured, ok := FromParsedFileData(map[string]any{
		"terraform_resources": []any{map[string]any{
			"resource_type": "aws_sqs_queue",
			"resource_name": "jobs",
			"attributes":    map[string]any{"name": "jobs-queue"},
		}},
		"terraform_blocks": []any{map[string]any{
			"required_provider_sources":  "aws=hashicorp/aws",
			"required_provider_versions": map[string]string{"aws": "~> 5.0"},
		}},
	})
	if !ok {
		t.Fatal("FromParsedFileData() ok = false")
	}
	if !reflect.DeepEqual(raw, structured) {
		t.Fatalf("raw = %#v\nstructured = %#v\nwant identical File values", raw, structured)
	}
}
