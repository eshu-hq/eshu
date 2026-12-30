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
		{RepoID: "repo-bucket", Aliases: []string{"bucket"}},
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
		structuredOnly bool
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
			name:           "negative: same-repo dot-slash path containing github.com matches nothing",
			source:         "./vendor/github.com/org/s3",
			wantNoEvidence: true,
		},
		{
			name:           "negative: absolute local path containing github.com matches nothing",
			source:         "/cache/github.com/org/s3",
			wantNoEvidence: true,
		},
		{
			name:           "negative: structured helper-derived double dot-slash same-repo path matches nothing",
			source:         "././payment-api",
			wantNoEvidence: true,
		},
		{
			name:           "negative: structured helper-derived slash-dot-slash same-repo path matches nothing",
			source:         "/./payment-api",
			wantNoEvidence: true,
		},
		{
			name:           "negative: structured helper-derived join expression with interpolation matches nothing",
			source:         `join("/", [local.root, "${payment-api}"])`,
			wantNoEvidence: true,
			structuredOnly: true,
		},
		{
			name:        "positive: private registry host containing github.com maps to provider monorepo",
			source:      "registry.github.com/myorg/lambda-function/aws",
			wantTargets: []string{"repo-terraform-modules-aws"},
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
			name:           "negative: bare dollar private-registry placeholder matches nothing",
			source:         "$registry.io/org/s3/aws",
			wantNoEvidence: true,
		},
		{
			name:           "negative: bare dollar relative path placeholder matches nothing",
			source:         "../$env_module/payment-api",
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

			modes := []struct {
				label string
				env   facts.Envelope
			}{
				{label: "structured", env: structuredEnvelope},
			}
			if !tt.structuredOnly {
				modes = append([]struct {
					label string
					env   facts.Envelope
				}{{label: "raw", env: rawEnvelope}}, modes...)
			}
			for _, mode := range modes {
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

	t.Run("self-excluded repo does not bypass ambiguity guard for bare alias", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name    string
			source  string
			catalog []CatalogEntry
		}{
			{
				name:    "self reference with matching org does not emit edge to sibling repo",
				source:  "git@github.com:org/tf-modules.git//vpc",
				catalog: catalog,
			},
			{
				name:    "unknown org from self repo does not emit edge to sibling repo",
				source:  "git@github.com:unknown-org/tf-modules.git//vpc",
				catalog: catalog,
			},
			{
				name:   "bare-only aliases shared with self repo stay ambiguous",
				source: "git@github.com:org/tf-modules.git//vpc",
				catalog: []CatalogEntry{
					{RepoID: "repo-tf-modules", Aliases: []string{"tf-modules"}},
					{RepoID: "repo-tf-modules-other", Aliases: []string{"tf-modules"}},
				},
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var evidence []EvidenceFact
				for _, fact := range DiscoverEvidence([]facts.Envelope{{
					ScopeID: "repo-tf-modules",
					Payload: map[string]any{
						"artifact_type": "terraform_hcl",
						"relative_path": "main.tf",
						"content":       "module \"m\" {\n  source = \"" + tc.source + "\"\n}\n",
					},
				}}, tc.catalog) {
					if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
						evidence = append(evidence, fact)
					}
				}
				if len(evidence) != 0 {
					t.Fatalf("source=%q emitted %+v, want 0", tc.source, evidence)
				}
			})
		}
	})

	t.Run("single-owner cross-org git url is rejected when entry has conflicting org alias", func(t *testing.T) {
		t.Parallel()

		singleOwnerCatalog := []CatalogEntry{
			{RepoID: "repo-acme-vpc", Aliases: []string{"acme/vpc", "vpc"}},
			{RepoID: "repo-eks", Aliases: []string{"terraform-module-eks"}},
		}

		t.Run("cross-org url rejected", func(t *testing.T) {
			t.Parallel()
			var evidence []EvidenceFact
			for _, fact := range DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-consumer",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"content":       "module \"m\" {\n  source = \"git::https://github.com/other-org/vpc.git//subnets\"\n}\n",
				},
			}}, singleOwnerCatalog) {
				if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
					evidence = append(evidence, fact)
				}
			}
			if len(evidence) != 0 {
				t.Fatalf("cross-org git module emitted %+v, want 0", evidence)
			}
		})

		t.Run("matching org url still resolves", func(t *testing.T) {
			t.Parallel()
			var evidence []EvidenceFact
			for _, fact := range DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-consumer",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"content":       "module \"m\" {\n  source = \"git::https://github.com/acme/vpc.git//subnets\"\n}\n",
				},
			}}, singleOwnerCatalog) {
				if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
					evidence = append(evidence, fact)
				}
			}
			if len(evidence) != 1 || evidence[0].TargetRepoID != "repo-acme-vpc" {
				t.Fatalf("matching-org git module emitted %+v, want 1 fact targeting repo-acme-vpc", evidence)
			}
		})

		t.Run("synthetic bare-alias-only entry still resolves", func(t *testing.T) {
			t.Parallel()
			var evidence []EvidenceFact
			for _, fact := range DiscoverEvidence([]facts.Envelope{{
				ScopeID: "repo-consumer",
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"content":       "module \"m\" {\n  source = \"git::https://github.com/myorg/terraform-module-eks.git//cluster\"\n}\n",
				},
			}}, singleOwnerCatalog) {
				if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
					evidence = append(evidence, fact)
				}
			}
			if len(evidence) != 1 || evidence[0].TargetRepoID != "repo-eks" {
				t.Fatalf("bare-alias-only git module emitted %+v, want 1 fact targeting repo-eks", evidence)
			}
		})
	})
}

// TestDiscoverTerraformDuplicateQualifiedAliasesFailClosed pins the
// duplicate-alias guard: two distinct catalog entries sharing the identical
// winning qualified git alias or private-registry alias must emit no
// USES_MODULE edge, even when self-exclusion hides one duplicate.
func TestDiscoverTerraformDuplicateQualifiedAliasesFailClosed(t *testing.T) {
	t.Parallel()

	dupGit := []CatalogEntry{
		{RepoID: "repo-shared-a", Aliases: []string{"org/shared-mod", "shared-mod"}},
		{RepoID: "repo-shared-b", Aliases: []string{"org/shared-mod", "shared-mod"}},
	}
	dupRegistry := []CatalogEntry{
		{RepoID: "repo-modules-a", Aliases: []string{"terraform-modules-aws"}},
		{RepoID: "repo-modules-b", Aliases: []string{"terraform-modules-aws"}},
	}
	cases := []struct {
		name       string
		sourceRepo string
		source     string
		catalog    []CatalogEntry
		wantTarget string
	}{
		{name: "duplicate qualified git alias emits nothing", sourceRepo: "repo-caller", source: "git@github.com:org/shared-mod.git//vpc?ref=v1.0.0", catalog: dupGit},
		{name: "duplicate qualified git alias self-exclusion emits nothing", sourceRepo: "repo-shared-a", source: "git@github.com:org/shared-mod.git//vpc?ref=v1.0.0", catalog: dupGit},
		{name: "duplicate private registry alias emits nothing", sourceRepo: "repo-caller", source: "packages.example.test/terraform/lambda-function/aws", catalog: dupRegistry},
		{name: "duplicate private registry alias self-exclusion emits nothing", sourceRepo: "repo-modules-a", source: "packages.example.test/terraform/lambda-function/aws", catalog: dupRegistry},
		{name: "unique qualified git alias still resolves", sourceRepo: "repo-caller", source: "git@github.com:org/shared-mod.git//vpc?ref=v1.0.0", catalog: dupGit[:1], wantTarget: "repo-shared-a"},
		{name: "unique private registry alias still resolves", sourceRepo: "repo-caller", source: "packages.example.test/terraform/lambda-function/aws", catalog: dupRegistry[:1], wantTarget: "repo-modules-a"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var evidence []EvidenceFact
			for _, fact := range DiscoverEvidence([]facts.Envelope{{
				ScopeID: tc.sourceRepo,
				Payload: map[string]any{
					"artifact_type": "terraform_hcl",
					"relative_path": "main.tf",
					"content":       "module \"m\" {\n  source = \"" + tc.source + "\"\n}\n",
				},
			}}, tc.catalog) {
				if fact.EvidenceKind == EvidenceKindTerraformModuleSource || fact.RelationshipType == RelUsesModule {
					evidence = append(evidence, fact)
				}
			}
			if tc.wantTarget == "" {
				if len(evidence) != 0 {
					t.Fatalf("source=%q emitted %+v, want 0", tc.source, evidence)
				}
				return
			}
			if len(evidence) != 1 || evidence[0].TargetRepoID != tc.wantTarget {
				t.Fatalf("source=%q emitted %+v, want 1 fact targeting %q", tc.source, evidence, tc.wantTarget)
			}
		})
	}
}

func TestNormalizeGitTerraformModuleMatchTarget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "https with user:pass credentials",
			in:   "https://user:pass@github.com/org/repo.git",
			want: "github.com/org/repo",
		},
		{
			name: "git::https with user:pass credentials and port",
			in:   "git::https://user:pass@github.com:8443/org/repo.git",
			want: "github.com/org/repo",
		},
		{
			name: "ssh scheme with user and port",
			in:   "ssh://git@github.com:22/org/repo.git",
			want: "github.com/org/repo",
		},
		{
			name: "scp syntax with numeric org preserves numeric segment",
			in:   "git@github.com:12345/repo.git",
			want: "github.com/12345/repo",
		},
		{
			name: "scp syntax standard org",
			in:   "git@github.com:org/repo.git",
			want: "github.com/org/repo",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeGitTerraformModuleMatchTarget(tt.in); got != tt.want {
				t.Fatalf("normalizeGitTerraformModuleMatchTarget(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestDiscoverTerraformParentRelativeBareTokenDirNeverMatchesCrossRepo is the
// Wave 1A (#13585) regression for the false USES_MODULE -> s3 edges: a
// parent-relative module source whose only catalog hit is a bare
// directory-token in a non-final path segment must never resolve cross-repo,
// even when that token names exactly one catalog repository. Both live shapes
// (`../../s3/bucket/default` and `../../modules/<ver>/s3/bucket/default`) are
// covered with a uniquely-named `s3` repo as the only catalog entry, plus a
// >=4-char unique name (`s3bucket`) that clears the scoped length floor.
func TestDiscoverTerraformParentRelativeBareTokenDirNeverMatchesCrossRepo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		artifactType string
		relativePath string
		catalog      []CatalogEntry
		source       string
		wantTargets  []string
	}{
		{
			name:    "unique s3 repo, direct parent-relative shape",
			catalog: []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"s3"}}},
			source:  "../../s3/bucket/default",
		},
		{
			name:    "unique s3 repo, versioned modules shape",
			catalog: []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"s3"}}},
			source:  "../../modules/v1.2.3/s3/bucket/default",
		},
		{
			name:    "unique long name, direct parent-relative shape",
			catalog: []CatalogEntry{{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}}},
			source:  "../../s3bucket/bucket/default",
		},
		{
			name:    "unique long name, versioned modules shape",
			catalog: []CatalogEntry{{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}}},
			source:  "../../modules/v1.2.3/s3bucket/bucket/default",
		},
		{
			name:    "bare token as leading directory inside repo with module subpath",
			catalog: []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}}},
			source:  "../../payment-api/modules/vpc",
		},
		{
			name:         "negative: sibling escape with bare token in middle segment",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			catalog:      []CatalogEntry{{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}}},
			source:       "../modules/v1.2.3/s3bucket/bucket/default",
		},
		{
			name:         "negative: multi-level escape above sibling parent",
			relativePath: "main.tf",
			catalog:      []CatalogEntry{{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}}},
			source:       "../../s3bucket/bucket/default",
		},
		{
			name:         "positive: terragrunt root sibling-repo escape still matches",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			catalog:      []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}},
			source:       "../payments-service/modules/app",
			wantTargets:  []string{"repo-payments"},
		},
		{
			name:         "positive: nested terragrunt exact sibling-repo escape still matches",
			artifactType: "terragrunt",
			relativePath: "envs/prod/terragrunt.hcl",
			catalog:      []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}},
			source:       "../../../payments-service/modules/app",
			wantTargets:  []string{"repo-payments"},
		},
		{
			name:        "positive: bare token as final segment still matches",
			catalog:     []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}}},
			source:      "../../local-modules/payment-api",
			wantTargets: []string{"repo-payment-api"},
		},
		{
			name:        "positive: org-qualified parent-relative path still matches",
			catalog:     []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
			source:      "../../acme/s3/bucket",
			wantTargets: []string{"repo-s3"},
		},
		{
			name:        "positive: genuine remote git source to repo named s3 still matches",
			catalog:     []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
			source:      "git@github.com:acme/s3.git//bucket?ref=v1.0.0",
			wantTargets: []string{"repo-s3"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			artifactType := tt.artifactType
			if artifactType == "" {
				artifactType = "terraform_hcl"
			}
			relPath := tt.relativePath
			if relPath == "" {
				relPath = "envs/prod/main.tf"
			}
			content := "module \"mod\" {\n  source = \"" + tt.source + "\"\n}\n"
			if artifactType == "terragrunt" {
				content = "terraform {\n  source = \"" + tt.source + "\"\n}\n"
			}
			envelopes := []facts.Envelope{{
				ScopeID: "repo-caller",
				Payload: map[string]any{
					"artifact_type": artifactType,
					"relative_path": relPath,
					"content":       content,
				},
			}}
			evidence := DiscoverEvidence(envelopes, tt.catalog)
			var got []string
			for _, ev := range evidence {
				if ev.RelationshipType == RelUsesModule {
					got = append(got, ev.TargetRepoID)
				}
			}
			if len(got) != len(tt.wantTargets) {
				t.Fatalf("source %q: USES_MODULE targets = %v, want %v (all evidence %+v)", tt.source, got, tt.wantTargets, evidence)
			}
			for i := range got {
				if got[i] != tt.wantTargets[i] {
					t.Fatalf("source %q: USES_MODULE targets = %v, want %v", tt.source, got, tt.wantTargets)
				}
			}
		})
	}
}

// TestParentRelativeFalseUsesModuleRetractsOnReResolution proves the dormant
// false USES_MODULE edges clear when the scope is re-resolved: re-running
// discovery over the same envelopes produces no evidence for the false shape,
// so Resolve emits no resolved relationship into the next generation (the
// active-generation swap is what retracts the stale edge), while a genuine
// remote git module source in the same file still resolves.
func TestParentRelativeFalseUsesModuleRetractsOnReResolution(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}},
		{RepoID: "repo-net", Aliases: []string{"acme/net-modules", "net-modules"}},
	}
	envelopes := []facts.Envelope{{
		ScopeID: "repo-caller",
		Payload: map[string]any{
			"artifact_type": "terraform_hcl",
			"relative_path": "envs/prod/main.tf",
			"content": "module \"false\" {\n  source = \"../../modules/v1.2.3/s3bucket/bucket/default\"\n}\n" +
				"module \"real\" {\n  source = \"git@github.com:acme/net-modules.git//vpc?ref=v2.0.0\"\n}\n",
		},
	}}

	evidence := DiscoverEvidence(envelopes, catalog)
	_, resolved := Resolve(evidence, nil, DefaultConfidenceThreshold)
	for _, rel := range resolved {
		if rel.RelationshipType == RelUsesModule && rel.TargetRepoID == "repo-s3bucket" {
			t.Fatalf("re-resolution still emits false USES_MODULE -> repo-s3bucket: %+v", rel)
		}
	}
	foundReal := false
	for _, rel := range resolved {
		if rel.RelationshipType == RelUsesModule && rel.TargetRepoID == "repo-net" {
			foundReal = true
		}
	}
	if !foundReal {
		t.Fatalf("resolved = %+v, want the genuine git USES_MODULE -> repo-net to survive re-resolution", resolved)
	}
}
