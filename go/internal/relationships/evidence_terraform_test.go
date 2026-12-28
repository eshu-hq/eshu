// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestDiscoverTerraformLocalModuleSourceEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-fsbo",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "environments/qa/prod_payment_keys.tf",
				"content": `module "api_key_default" {
  source = "../../local-modules/payment-api"
}
`,
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	if len(evidence) != 1 {
		t.Fatalf("len(evidence) = %d, want 1", len(evidence))
	}
	if got, want := evidence[0].EvidenceKind, EvidenceKindTerraformModuleSource; got != want {
		t.Fatalf("EvidenceKind = %q, want %q", got, want)
	}
	if got, want := evidence[0].RelationshipType, RelUsesModule; got != want {
		t.Fatalf("RelationshipType = %q, want %q", got, want)
	}
	if got, want := evidence[0].TargetRepoID, "repo-payment-api"; got != want {
		t.Fatalf("TargetRepoID = %q, want %q", got, want)
	}
	if got, want := evidence[0].Details["source_ref"], "../../local-modules/payment-api"; got != want {
		t.Fatalf("source_ref = %#v, want %#v", got, want)
	}
}

func TestDiscoverTerraformRegistryMonorepoModuleSourceEvidence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		artifactType string
		relativePath string
		content      string
	}{
		{
			name:         "terraform module source maps to aws monorepo",
			artifactType: "terraform_hcl",
			relativePath: "shared/pending-provisioning.tf",
			content: `module "queue" {
  source = "packages.example.test/terraform/lambda-function/aws"
}
`,
		},
		{
			name:         "terragrunt terraform source maps to aws monorepo",
			artifactType: "terragrunt",
			relativePath: "env/dev/terragrunt.hcl",
			content: `terraform {
  source = "packages.example.test/terraform/ecs-application/aws"
}
`,
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-terraform-modules-aws", Aliases: []string{"terraform-modules-aws"}},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				{
					ScopeID: "repo-stack",
					Payload: map[string]any{
						"artifact_type": tt.artifactType,
						"relative_path": tt.relativePath,
						"content":       tt.content,
					},
				},
			}

			evidence := DiscoverEvidence(envelopes, catalog)
			if len(evidence) != 1 {
				t.Fatalf("len(evidence) = %d, want 1", len(evidence))
			}
			if got, want := evidence[0].EvidenceKind, EvidenceKindTerraformModuleSource; got != want {
				t.Fatalf("EvidenceKind = %q, want %q", got, want)
			}
			if got, want := evidence[0].RelationshipType, RelUsesModule; got != want {
				t.Fatalf("RelationshipType = %q, want %q", got, want)
			}
			if got, want := evidence[0].TargetRepoID, "repo-terraform-modules-aws"; got != want {
				t.Fatalf("TargetRepoID = %q, want %q", got, want)
			}
		})
	}
}

func TestDiscoverTerraformAndTerragruntHelperBuiltPathEvidence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		artifactType string
		relativePath string
		parsedData   map[string]any
		catalog      []CatalogEntry
		wantKind     EvidenceKind
		wantTarget   string
	}{
		{
			name:         "helper-built terraform source maps to module repository",
			artifactType: "terraform_hcl",
			relativePath: "shared/pending-provisioning.tf",
			parsedData: map[string]any{
				"terraform_modules": []any{
					map[string]any{
						"name":   "queue",
						"source": `join("/", [get_repo_root(), "local-modules/payments-api"])`,
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-payments-api", Aliases: []string{"payments-api"}},
			},
			wantKind:   EvidenceKindTerraformModuleSource,
			wantTarget: "repo-payments-api",
		},
		{
			name:         "helper-built terragrunt dependency config path maps to target repository",
			artifactType: "terragrunt",
			relativePath: "env/dev/terragrunt.hcl",
			parsedData: map[string]any{
				"terragrunt_dependencies": []any{
					map[string]any{
						"name":        "payments",
						"config_path": `join("/", [get_repo_root(), "payments-service"])`,
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
			},
			wantKind:   EvidenceKindTerragruntDependencyConfigPath,
			wantTarget: "repo-payments",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			evidence := DiscoverEvidence([]facts.Envelope{
				{
					ScopeID: "repo-stack",
					Payload: map[string]any{
						"artifact_type":    tt.artifactType,
						"relative_path":    tt.relativePath,
						"parsed_file_data": tt.parsedData,
					},
				},
			}, tt.catalog)
			if len(evidence) != 1 {
				t.Fatalf("len(evidence) = %d, want 1", len(evidence))
			}
			if got, want := evidence[0].EvidenceKind, tt.wantKind; got != want {
				t.Fatalf("EvidenceKind = %q, want %q", got, want)
			}
			if got, want := evidence[0].TargetRepoID, tt.wantTarget; got != want {
				t.Fatalf("TargetRepoID = %q, want %q", got, want)
			}
			if got, ok := evidence[0].Details["first_party_ref_kind"].(string); !ok || got == "" {
				t.Fatalf("first_party_ref_kind = %#v, want non-empty string", evidence[0].Details["first_party_ref_kind"])
			}
			if got, ok := evidence[0].Details["first_party_ref_normalized"].(string); !ok || got == "" {
				t.Fatalf("first_party_ref_normalized = %#v, want non-empty string", evidence[0].Details["first_party_ref_normalized"])
			}
		})
	}
}

func TestDiscoverTerraformLocalRelativePathPrecision(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-s3", Aliases: []string{"org/s3", "s3"}},
		{RepoID: "repo-default", Aliases: []string{"default"}},
		{RepoID: "repo-modules", Aliases: []string{"modules"}},
		{RepoID: "repo-terraform-modules-aws", Aliases: []string{"terraform-modules-aws"}},
		{RepoID: "repo-payment-api", Aliases: []string{"org/payment-api", "payment-api"}},
		{RepoID: "repo-shared-a", Aliases: []string{"org-a/shared-net", "shared-net"}},
		{RepoID: "repo-shared-b", Aliases: []string{"org-b/shared-net", "shared-net"}},
	}

	tests := []struct {
		name           string
		source         string
		wantTargets    []string
		wantNoEvidence bool
	}{
		{
			name:           "negative: parent relative path with short s3 and generic default segments matches nothing",
			source:         "../../s3/bucket/default",
			wantNoEvidence: true,
		},
		{
			name:           "negative: parent relative path ending in aws is not a private terraform registry",
			source:         "../../s3/bucket/aws",
			wantNoEvidence: true,
		},
		{
			name:           "negative: same-repo dot-slash path with short s3 segment matches nothing",
			source:         "./s3/bucket/default",
			wantNoEvidence: true,
		},
		{
			name:           "negative: same-repo dot-slash path even with full repo name matches nothing",
			source:         "./payment-api",
			wantNoEvidence: true,
		},
		{
			name:           "negative: same-repo nested dot-slash path matches nothing",
			source:         "./modules/payment-api",
			wantNoEvidence: true,
		},
		{
			name:           "negative: absolute local path matches nothing",
			source:         "/modules/payment-api",
			wantNoEvidence: true,
		},
		{
			name:           "negative: parent relative path with generic modules segment matches nothing",
			source:         "../../modules/unmatched-local-thing",
			wantNoEvidence: true,
		},
		{
			name:           "negative: unresolved interpolation module source matches nothing",
			source:         "${feature.terraform_aws_iam_module.value}//wrappers/iam-role",
			wantNoEvidence: true,
		},
		{
			name:           "ambiguous: parent relative path matching two repos with same bare alias emits nothing",
			source:         "../../shared-net/vpc",
			wantNoEvidence: true,
		},
		{
			name:        "positive: genuine remote git url to repo literally named s3 still matches",
			source:      "git@github.com:org/s3.git//bucket?ref=v1.0.0",
			wantTargets: []string{"repo-s3"},
		},
		{
			name:        "positive: org-qualified parent relative path disambiguates short repo name",
			source:      "../../org/s3/bucket",
			wantTargets: []string{"repo-s3"},
		},
		{
			name:        "positive: org-qualified parent relative path disambiguates shared-net",
			source:      "../../org-a/shared-net/vpc",
			wantTargets: []string{"repo-shared-a"},
		},
		{
			name:        "positive: unique non-generic parent relative path still matches",
			source:      "../../local-modules/payment-api",
			wantTargets: []string{"repo-payment-api"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Exercise both raw HCL content discovery and structured parsed_file_data discovery.
			rawEnvelope := facts.Envelope{
				ScopeID: "repo-caller",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "envs/prod/main.tf",
					"content":       "module \"mod\" {\n  source = \"" + tt.source + "\"\n}\n",
				},
			}
			structuredEnvelope := facts.Envelope{
				ScopeID: "repo-caller",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "envs/prod/main.tf",
					"parsed_file_data": map[string]any{
						"terraform_modules": []any{
							map[string]any{
								"name":   "mod",
								"source": tt.source,
							},
						},
					},
				},
			}

			for _, mode := range []struct {
				label string
				env   facts.Envelope
			}{
				{label: "raw", env: rawEnvelope},
				{label: "structured", env: structuredEnvelope},
			} {
				var evidence []EvidenceFact
				for _, fact := range DiscoverEvidence([]facts.Envelope{mode.env}, catalog) {
					if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
						evidence = append(evidence, fact)
					}
				}
				if tt.wantNoEvidence {
					if len(evidence) != 0 {
						t.Fatalf("%s: source=%q got %d module evidence facts %+v, want 0", mode.label, tt.source, len(evidence), evidence)
					}
					continue
				}
				if len(evidence) != len(tt.wantTargets) {
					t.Fatalf("%s: source=%q got %d module evidence facts %+v, want %d (%v)", mode.label, tt.source, len(evidence), evidence, len(tt.wantTargets), tt.wantTargets)
				}
				for i, wantTarget := range tt.wantTargets {
					if evidence[i].TargetRepoID != wantTarget {
						t.Fatalf("%s: source=%q target[%d] = %q, want %q", mode.label, tt.source, i, evidence[i].TargetRepoID, wantTarget)
					}
					if evidence[i].EvidenceKind != EvidenceKindTerraformModuleSource || evidence[i].RelationshipType != RelUsesModule {
						t.Fatalf("%s: source=%q got (%q, %q), want (%q, %q)", mode.label, tt.source, evidence[i].EvidenceKind, evidence[i].RelationshipType, EvidenceKindTerraformModuleSource, RelUsesModule)
					}
				}
			}
		})
	}
}

func TestDiscoverTerraformGitModuleSiblingSubdirsResolveConsistently(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-tf-modules", Aliases: []string{"org/tf-modules", "tf-modules"}},
		{RepoID: "repo-tf-modules-other", Aliases: []string{"other-org/tf-modules", "tf-modules"}},
		// Decoy repos named after subdirectories, orgs, or git refs must NEVER match.
		{RepoID: "repo-account-config", Aliases: []string{"account_config"}},
		{RepoID: "repo-vpc", Aliases: []string{"vpc"}},
		{RepoID: "repo-base-kms", Aliases: []string{"base_kms"}},
		{RepoID: "repo-org", Aliases: []string{"org"}},
		{RepoID: "repo-main", Aliases: []string{"main"}},
	}

	sources := []struct {
		name    string
		source  string
		wantRef string
	}{
		{name: "scp account_config with ref", source: "git@github.com:org/tf-modules.git//account_config?ref=v1.2.3", wantRef: "v1.2.3"},
		{name: "scp vpc without ref", source: "git@github.com:org/tf-modules.git//vpc", wantRef: ""},
		{name: "scp base_kms with main ref", source: "git@github.com:org/tf-modules.git//base_kms?ref=main", wantRef: "main"},
		{name: "git::https account_config", source: "git::https://github.com/org/tf-modules.git//account_config?ref=v2.0.0", wantRef: "v2.0.0"},
		{name: "https vpc", source: "https://github.com/org/tf-modules.git//vpc?ref=v2.0.0", wantRef: "v2.0.0"},
		{name: "ssh base_kms", source: "ssh://git@github.com/org/tf-modules.git//base_kms?ref=v2.0.0", wantRef: "v2.0.0"},
		{name: "github shorthand account_config", source: "github.com/org/tf-modules//account_config?ref=v3.0.0", wantRef: "v3.0.0"},
		{name: "github shorthand vpc", source: "github.com/org/tf-modules//vpc", wantRef: ""},
	}

	for _, tc := range sources {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rawEnv := facts.Envelope{
				ScopeID: "repo-consumer",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"content":       "module \"m\" {\n  source = \"" + tc.source + "\"\n}\n",
				},
			}
			structuredEnv := facts.Envelope{
				ScopeID: "repo-consumer",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"parsed_file_data": map[string]any{
						"terraform_modules": []any{
							map[string]any{
								"name":   "m",
								"source": tc.source,
							},
						},
					},
				},
			}

			for _, mode := range []struct {
				label string
				env   facts.Envelope
			}{
				{label: "raw", env: rawEnv},
				{label: "structured", env: structuredEnv},
			} {
				var evidence []EvidenceFact
				for _, fact := range DiscoverEvidence([]facts.Envelope{mode.env}, catalog) {
					if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
						evidence = append(evidence, fact)
					}
				}
				if len(evidence) != 1 {
					t.Fatalf("%s: source=%q got %d module facts %+v, want exactly 1 (repo-tf-modules only)", mode.label, tc.source, len(evidence), evidence)
				}
				if evidence[0].TargetRepoID != "repo-tf-modules" {
					t.Fatalf("%s: source=%q TargetRepoID = %q, want repo-tf-modules", mode.label, tc.source, evidence[0].TargetRepoID)
				}
				if got := evidence[0].Details["source_ref"]; got != tc.source {
					t.Fatalf("%s: source=%q Details[source_ref] = %#v, want %q", mode.label, tc.source, got, tc.source)
				}
				if gotRef := evidenceFactFirstPartyRefVersion(evidence[0]); gotRef != tc.wantRef {
					t.Fatalf("%s: source=%q first_party_ref_version = %q, want %q", mode.label, tc.source, gotRef, tc.wantRef)
				}
			}
		})
	}

	// Ambiguous git repo: third org with bare repo name matching two distinct catalog entries must emit nothing.
	t.Run("ambiguous third org does not match either repo", func(t *testing.T) {
		t.Parallel()
		var evidence []EvidenceFact
		for _, fact := range DiscoverEvidence([]facts.Envelope{{
			ScopeID: "repo-consumer",
			Payload: map[string]any{
				"artifact_type": "terraform_hcl",
				"relative_path": "main.tf",
				"content":       "module \"m\" {\n  source = \"git@github.com:unknown-org/tf-modules.git//vpc?ref=v1.0.0\"\n}\n",
			},
		}}, catalog) {
			if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
				evidence = append(evidence, fact)
			}
		}
		if len(evidence) != 0 {
			t.Fatalf("ambiguous third-org git module emitted %+v, want 0", evidence)
		}
	})
}
