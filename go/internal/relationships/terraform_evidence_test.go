// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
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

	evidence := discoverEvidence(t, envelopes, catalog)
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

			evidence := discoverEvidence(t, envelopes, catalog)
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

			evidence := discoverEvidence(t, []facts.Envelope{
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
				for _, fact := range discoverEvidence(t, []facts.Envelope{mode.env}, catalog) {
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
				for _, fact := range discoverEvidence(t, []facts.Envelope{mode.env}, catalog) {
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
		for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
				for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
			for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
			for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
			for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
	dupRegistrySingular := []CatalogEntry{
		{RepoID: "repo-module-a", Aliases: []string{"terraform-module-aws"}},
		{RepoID: "repo-module-b", Aliases: []string{"terraform-module-aws"}},
		{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}},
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
		{name: "duplicate singular provider monorepo alias self-exclusion with short decoy emits nothing", sourceRepo: "repo-module-a", source: "packages.example.test/terraform/s3/aws", catalog: dupRegistrySingular},
		{name: "unique qualified git alias still resolves", sourceRepo: "repo-caller", source: "git@github.com:org/shared-mod.git//vpc?ref=v1.0.0", catalog: dupGit[:1], wantTarget: "repo-shared-a"},
		{name: "unique private registry alias still resolves", sourceRepo: "repo-caller", source: "packages.example.test/terraform/lambda-function/aws", catalog: dupRegistry[:1], wantTarget: "repo-modules-a"},
		{name: "unique singular provider monorepo alias resolves with short decoy present", sourceRepo: "repo-caller", source: "packages.example.test/terraform/s3/aws", catalog: []CatalogEntry{dupRegistrySingular[0], dupRegistrySingular[2]}, wantTarget: "repo-module-a"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var evidence []EvidenceFact
			for _, fact := range discoverEvidence(t, []facts.Envelope{{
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
			evidence := discoverEvidence(t, envelopes, tt.catalog)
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

	evidence := discoverEvidence(t, envelopes, catalog)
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

func TestDiscoverTerraformShortNameAndRelativePathPrecisionHardening(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		artifactType   string
		relativePath   string
		source         string
		catalog        []CatalogEntry
		wantTargets    []string
		structuredOnly bool
	}{
		{
			name:         "negative: parent-relative ../s3 matches nothing for short s3 repo",
			relativePath: "envs/prod/main.tf",
			source:       "../s3",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
		},
		{
			name:         "negative: parent-relative ../../s3 matches nothing for bare-only s3 repo",
			relativePath: "envs/prod/main.tf",
			source:       "../../s3",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"s3"}}},
		},
		{
			name:         "negative: parent-relative ../../modules/s3 matches nothing",
			relativePath: "envs/prod/main.tf",
			source:       "../../modules/s3",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
		},
		{
			name:         "negative: same-repo ./s3 matches nothing",
			relativePath: "envs/prod/main.tf",
			source:       "./s3",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
		},
		{
			name:         "negative: root terragrunt ../s3 matches nothing",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			source:       "../s3",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
		},
		{
			name:         "negative: parent-relative ../iam and ../../modules/iam match nothing",
			relativePath: "envs/prod/main.tf",
			source:       "../../modules/iam",
			catalog:      []CatalogEntry{{RepoID: "repo-iam", Aliases: []string{"acme/iam", "iam"}}},
		},
		{
			name:         "negative: generic >=4-char local dir token s3-bucket never links cross-repo",
			relativePath: "envs/prod/main.tf",
			source:       "../../modules/s3-bucket",
			catalog:      []CatalogEntry{{RepoID: "repo-s3-bucket", Aliases: []string{"acme/s3-bucket", "s3-bucket"}}},
		},
		{
			name:         "negative: generic >=4-char local dir token iam-role never links cross-repo",
			relativePath: "envs/prod/main.tf",
			source:       "../../modules/iam-role",
			catalog:      []CatalogEntry{{RepoID: "repo-iam-role", Aliases: []string{"acme/iam-role", "iam-role"}}},
		},
		{
			name:           "negative: helper-derived non-parent-relative path with intermediate repo dir matches nothing",
			artifactType:   "terragrunt",
			relativePath:   "envs/prod/terragrunt.hcl",
			source:         `join("/", [get_repo_root(), "modules/v1.2.3/s3bucket/bucket/default"])`,
			catalog:        []CatalogEntry{{RepoID: "repo-s3bucket", Aliases: []string{"s3bucket"}}},
			structuredOnly: true,
		},
		{
			name:           "negative: helper-derived modules/s3 matches nothing",
			artifactType:   "terragrunt",
			relativePath:   "envs/prod/terragrunt.hcl",
			source:         `join("/", [get_repo_root(), "modules/s3"])`,
			catalog:        []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
			structuredOnly: true,
		},
		{
			name:         "negative: sibling-repo escape never matches a nested final subdir as a separate repo",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			source:       "../other-repo/modules/payment-api",
			catalog:      []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}}},
		},
		{
			name:         "negative: sibling-repo escape under ../modules/payment-api never matches payment-api",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			source:       "../modules/payment-api",
			catalog:      []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}}},
		},
		{
			name:         "negative: multi-level escape above repo root never matches final segment",
			relativePath: "main.tf",
			source:       "../../foo/payment-api",
			catalog:      []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}}},
		},
		{
			name:         "negative: private registry source never matches bare short s3 repo alias",
			relativePath: "main.tf",
			source:       "app.terraform.io/platform/s3/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
		},
		{
			name:         "negative: private registry source never matches bare short iam repo alias",
			relativePath: "main.tf",
			source:       "registry.internal.example/infra/iam/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-iam", Aliases: []string{"acme/iam", "iam"}}},
		},
		{
			name:         "negative: private registry source with conflicting org never matches bare alias",
			relativePath: "main.tf",
			source:       "app.terraform.io/other-org/payment-api/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-payment-api", Aliases: []string{"acme/payment-api", "payment-api"}}},
		},
		{
			name:         "negative: remote git url never matches bare short s3 alias without org qualification",
			relativePath: "main.tf",
			source:       "git::https://github.com/other-org/s3.git//bucket?ref=v1.0.0",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"s3"}}},
		},
		{
			name:         "ambiguous: duplicate org-qualified alias on local path fails closed",
			relativePath: "envs/prod/main.tf",
			source:       "../../acme/s3/bucket",
			catalog: []CatalogEntry{
				{RepoID: "repo-s3-a", Aliases: []string{"acme/s3", "s3"}},
				{RepoID: "repo-s3-b", Aliases: []string{"acme/s3", "s3"}},
			},
		},
		{
			name:         "positive: sibling-repo escape links only sibling repo when final subdir also names another repo",
			artifactType: "terragrunt",
			relativePath: "terragrunt.hcl",
			source:       "../payments-service/modules/payment-api",
			catalog: []CatalogEntry{
				{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
				{RepoID: "repo-payment-api", Aliases: []string{"payment-api"}},
			},
			wantTargets: []string{"repo-payments"},
		},
		{
			name:         "positive: private registry provider monorepo still resolves when short s3 repo is also in catalog",
			relativePath: "main.tf",
			source:       "packages.example.test/terraform/s3/aws",
			catalog: []CatalogEntry{
				{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}},
				{RepoID: "repo-terraform-modules-aws", Aliases: []string{"terraform-modules-aws"}},
			},
			wantTargets: []string{"repo-terraform-modules-aws"},
		},
		{
			name:         "positive: private registry org-qualified source resolves to matching org/s3 repo",
			relativePath: "main.tf",
			source:       "app.terraform.io/acme/s3/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
			wantTargets:  []string{"repo-s3"},
		},
		{
			name:         "negative: public registry three-part source with non-generic middle segment emits no USES_MODULE",
			relativePath: "main.tf",
			source:       "terraform-aws-modules/payments-service/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}},
		},
		{
			name:         "positive: host-qualified registry source matching middle segment is not blocked by local-path final-segment rule",
			relativePath: "main.tf",
			source:       "app.terraform.io/myorg/payments-service/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}},
			wantTargets:  []string{"repo-payments"},
		},
		{
			name:         "positive: registry.terraform.io four-part source matching middle segment is not blocked by local-path final-segment rule",
			relativePath: "main.tf",
			source:       "registry.terraform.io/myorg/payments-service/aws",
			catalog:      []CatalogEntry{{RepoID: "repo-payments", Aliases: []string{"payments-service"}}},
			wantTargets:  []string{"repo-payments"},
		},
		{
			name:         "positive: org-qualified git url to acme/s3 with interpolated ref still emits USES_MODULE",
			artifactType: "terragrunt",
			relativePath: "envs/prod/terragrunt.hcl",
			source:       "git::git@github.com:acme/s3.git//bucket?ref=${feature.version.value}",
			catalog:      []CatalogEntry{{RepoID: "repo-s3", Aliases: []string{"acme/s3", "s3"}}},
			wantTargets:  []string{"repo-s3"},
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
			rawContent := "module \"mod\" {\n  source = \"" + tt.source + "\"\n}\n"
			if artifactType == "terragrunt" {
				rawContent = "terraform {\n  source = \"" + tt.source + "\"\n}\n"
			}
			modes := []struct {
				label string
				env   facts.Envelope
			}{
				{
					label: "structured",
					env: facts.Envelope{
						ScopeID: "repo-caller",
						Payload: map[string]any{
							"artifact_type": artifactType,
							"relative_path": relPath,
							"parsed_file_data": map[string]any{
								"terraform_modules": []any{
									map[string]any{
										"name":   "mod",
										"source": tt.source,
									},
								},
							},
						},
					},
				},
			}
			if !tt.structuredOnly {
				modes = append([]struct {
					label string
					env   facts.Envelope
				}{{
					label: "raw",
					env: facts.Envelope{
						ScopeID: "repo-caller",
						Payload: map[string]any{
							"artifact_type": artifactType,
							"relative_path": relPath,
							"content":       rawContent,
						},
					},
				}}, modes...)
			}
			for _, mode := range modes {
				evidence := discoverEvidence(t, []facts.Envelope{mode.env}, tt.catalog)
				var got []string
				for _, ev := range evidence {
					if ev.RelationshipType == RelUsesModule {
						got = append(got, ev.TargetRepoID)
					}
				}
				if len(got) != len(tt.wantTargets) {
					t.Fatalf("%s: source=%q USES_MODULE targets = %v, want %v (all evidence: %+v)", mode.label, tt.source, got, tt.wantTargets, evidence)
				}
				for i := range got {
					if got[i] != tt.wantTargets[i] {
						t.Fatalf("%s: source=%q USES_MODULE targets = %v, want %v", mode.label, tt.source, got, tt.wantTargets)
					}
				}
			}
		})
	}
}

func TestDiscoverStructuredTerraformAndTerragruntEvidence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		envelope       facts.Envelope
		catalog        []CatalogEntry
		wantKind       EvidenceKind
		wantCount      int
		wantNoEvidence bool
	}{
		{
			name: "terraform module source from remote repo reference",
			envelope: facts.Envelope{
				ScopeID: "repo-infra",
				Payload: map[string]any{
					"relative_path": "main.tf",
					"parsed_file_data": map[string]any{
						"terraform_modules": []any{
							map[string]any{
								"name":   "service",
								"source": "git::https://github.com/myorg/payments-service.git//modules/service?ref=v1.2.3",
							},
						},
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-payments", Aliases: []string{"myorg/payments-service", "payments-service"}},
			},
			wantKind:  EvidenceKindTerraformModuleSource,
			wantCount: 1,
		},
		{
			name: "terragrunt terraform source from local relative reference",
			envelope: facts.Envelope{
				ScopeID: "repo-gitops",
				Payload: map[string]any{
					"relative_path": "terragrunt.hcl",
					"parsed_file_data": map[string]any{
						"terraform_modules": []any{
							map[string]any{
								"name":   "app",
								"source": "../payments-service/modules/app",
							},
						},
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
			},
			wantKind:  EvidenceKindTerraformModuleSource,
			wantCount: 1,
		},
		{
			name: "terragrunt dependency config path from local relative reference",
			envelope: facts.Envelope{
				ScopeID: "repo-gitops",
				Payload: map[string]any{
					"relative_path": "terragrunt.hcl",
					"parsed_file_data": map[string]any{
						"terragrunt_dependencies": []any{
							map[string]any{
								"name":        "payments",
								"config_path": "../payments-service",
							},
						},
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-payments", Aliases: []string{"payments-service"}},
			},
			wantKind:  EvidenceKindTerragruntDependencyConfigPath,
			wantCount: 1,
		},
		{
			name: "ignores ambiguous registry-style module source",
			envelope: facts.Envelope{
				ScopeID: "repo-infra",
				Payload: map[string]any{
					"relative_path": "main.tf",
					"parsed_file_data": map[string]any{
						"terraform_modules": []any{
							map[string]any{
								"name":   "eks",
								"source": "terraform-aws-modules/eks/aws",
							},
						},
					},
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-cluster", Aliases: []string{"eks"}},
			},
			wantNoEvidence: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			evidence := discoverEvidence(t, []facts.Envelope{tt.envelope}, tt.catalog)
			if tt.wantNoEvidence {
				if len(evidence) != 0 {
					t.Fatalf("len(evidence) = %d, want 0", len(evidence))
				}
				return
			}

			if len(evidence) != tt.wantCount {
				t.Fatalf("len(evidence) = %d, want %d", len(evidence), tt.wantCount)
			}
			if evidence[0].EvidenceKind != tt.wantKind {
				t.Fatalf("EvidenceKind = %q, want %q", evidence[0].EvidenceKind, tt.wantKind)
			}
			if tt.wantKind == EvidenceKindTerragruntDependencyConfigPath {
				if evidence[0].RelationshipType != RelDiscoversConfigIn {
					t.Fatalf("RelationshipType = %q, want %q", evidence[0].RelationshipType, RelDiscoversConfigIn)
				}
			} else if evidence[0].RelationshipType != RelUsesModule {
				t.Fatalf("RelationshipType = %q, want %q", evidence[0].RelationshipType, RelUsesModule)
			}
			if evidence[0].TargetRepoID != "repo-payments" {
				t.Fatalf("TargetRepoID = %q, want repo-payments", evidence[0].TargetRepoID)
			}
		})
	}
}

func TestDiscoverStructuredTerragruntHelperConfigEvidence(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		ScopeID: "repo-live",
		Payload: map[string]any{
			"relative_path": "env/prod/terragrunt.hcl",
			"parsed_file_data": map[string]any{
				"terragrunt_configs": []any{
					map[string]any{
						"name":                         "terragrunt",
						"include_paths":                "../iac-eks-terragrunt-core/root.hcl",
						"read_config_paths":            "../iac-eks-terragrunt-core/env.hcl",
						"find_in_parent_folders_paths": "../iac-eks-terragrunt-core/global.yaml",
						"local_config_asset_paths":     "../terraform-modules-aws/config/runtime.yaml",
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-terragrunt-core", Aliases: []string{"iac-eks-terragrunt-core"}},
		{RepoID: "repo-terraform-modules-aws", Aliases: []string{"terraform-modules-aws"}},
	}

	evidence := discoverEvidence(t, []facts.Envelope{envelope}, catalog)
	if len(evidence) != 4 {
		t.Fatalf("len(evidence) = %d, want 4", len(evidence))
	}

	want := map[string]struct {
		targetRepoID string
	}{
		"include_path": {
			targetRepoID: "repo-terragrunt-core",
		},
		"read_config_path": {
			targetRepoID: "repo-terragrunt-core",
		},
		"find_in_parent_folders_path": {
			targetRepoID: "repo-terragrunt-core",
		},
		"local_config_asset_path": {
			targetRepoID: "repo-terraform-modules-aws",
		},
	}
	for _, item := range evidence {
		if item.RelationshipType != RelDiscoversConfigIn {
			t.Fatalf("RelationshipType = %q, want %q", item.RelationshipType, RelDiscoversConfigIn)
		}
		if item.EvidenceKind != EvidenceKindTerragruntConfigAssetPath {
			t.Fatalf("EvidenceKind = %q, want %q", item.EvidenceKind, EvidenceKindTerragruntConfigAssetPath)
		}
		helperKind, _ := item.Details["helper_kind"].(string)
		expected, ok := want[helperKind]
		if !ok {
			t.Fatalf("unexpected helper_kind %q in details %#v", helperKind, item.Details)
		}
		if item.TargetRepoID != expected.targetRepoID {
			t.Fatalf("TargetRepoID for %q = %q, want %q", helperKind, item.TargetRepoID, expected.targetRepoID)
		}
		if got, wantPath := item.Details["config_path"], item.Details["matched_value"]; got != wantPath {
			t.Fatalf("config_path %#v does not match matched_value %#v", got, wantPath)
		}
	}
}

func TestDiscoverStructuredTerragruntParentDirHelperConfigEvidence(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		ScopeID: "repo-live",
		Payload: map[string]any{
			"relative_path": "env/prod/terragrunt.hcl",
			"parsed_file_data": map[string]any{
				"terragrunt_configs": []any{
					map[string]any{
						"name":                     "terragrunt",
						"local_config_asset_paths": "../terraform-modules-aws/global.yaml,../terraform-modules-aws/templates/runtime.json",
					},
				},
			},
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-terraform-modules-aws", Aliases: []string{"terraform-modules-aws"}},
	}

	evidence := discoverEvidence(t, []facts.Envelope{envelope}, catalog)
	if len(evidence) != 2 {
		t.Fatalf("len(evidence) = %d, want 2", len(evidence))
	}

	wantPaths := map[string]struct{}{
		"../terraform-modules-aws/global.yaml":            {},
		"../terraform-modules-aws/templates/runtime.json": {},
	}
	for _, item := range evidence {
		if item.RelationshipType != RelDiscoversConfigIn {
			t.Fatalf("RelationshipType = %q, want %q", item.RelationshipType, RelDiscoversConfigIn)
		}
		if item.EvidenceKind != EvidenceKindTerragruntConfigAssetPath {
			t.Fatalf("EvidenceKind = %q, want %q", item.EvidenceKind, EvidenceKindTerragruntConfigAssetPath)
		}
		if item.TargetRepoID != "repo-terraform-modules-aws" {
			t.Fatalf("TargetRepoID = %q, want repo-terraform-modules-aws", item.TargetRepoID)
		}
		configPath, _ := item.Details["config_path"].(string)
		if _, ok := wantPaths[configPath]; !ok {
			t.Fatalf("unexpected config_path %#v in details %#v", configPath, item.Details)
		}
		if helperKind, _ := item.Details["helper_kind"].(string); helperKind != "local_config_asset_path" {
			t.Fatalf("helper_kind = %#v, want %#v", helperKind, "local_config_asset_path")
		}
		delete(wantPaths, configPath)
	}
	if len(wantPaths) != 0 {
		t.Fatalf("missing evidence for %#v", wantPaths)
	}
}

const stackAKey = "stack-a/terraform.tfstate"

var stackAStateKey = tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: stackAKey}

func remoteStateDataSources(dataType string, locator map[string]any) []any {
	return []any{map[string]any{
		"name": dataType + ".stack_a", "data_type": dataType, "data_name": "stack_a",
		"backend": "s3", "path": "data.tf", "line_number": float64(1),
		"remote_state_locator": locator,
	}}
}

func literalLocator(bucket, key string) map[string]any {
	return map[string]any{"bucket": bucket, "bucket_is_literal": true, "key": key, "key_is_literal": true}
}

func interpolatedLocator(key string) map[string]any {
	return map[string]any{
		"bucket": "${var.aws_profile}-terraform-state", "bucket_is_literal": false,
		"key": key, "key_is_literal": true,
	}
}

func stateKeyOwner(repoID, bucket string, exact bool) tfstatebackend.StateKeyOwner {
	return tfstatebackend.StateKeyOwner{
		Row:      tfstatebackend.TerraformBackendRow{RepoID: repoID, ScopeID: "scope-" + repoID, CommitID: "gen-" + repoID, BackendKind: "s3"},
		StateKey: stackAKey, Bucket: bucket, BucketExact: exact,
	}
}

func readerIndex(t *testing.T, locator map[string]any, owners ...tfstatebackend.StateKeyOwner) TerraformRemoteStateIndex {
	t.Helper()
	reads := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", locator))
	return TerraformRemoteStateIndex{
		Reads:  reads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: owners},
	}
}

func TestExtractTerraformRemoteStateReads(t *testing.T) {
	t.Parallel()

	reads := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(reads) != 1 {
		t.Fatalf("reads = %#v, want one", reads)
	}
	want := TerraformRemoteStateRead{
		ReaderRepoID: "repo-reader", FilePath: "data.tf", DataName: "stack_a",
		Request: tfstatebackend.StateKeyRequest{Key: stackAStateKey, ConsumerRepoID: "repo-reader"},
	}
	if reads[0] != want {
		t.Fatalf("read = %#v, want %#v", reads[0], want)
	}
	exact := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", literalLocator("tfstate-prod", stackAKey)))
	if len(exact) != 1 || !exact[0].Request.BucketExact || exact[0].Request.Bucket != "tfstate-prod" {
		t.Fatalf("literal-bucket read = %#v, want an exact tfstate-prod bucket", exact)
	}

	observed := ExtractTerraformRemoteStateReads("repo-reader", "git:rdr", "rdr-1", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(observed) != 1 || observed[0].ReaderScopeID != "git:rdr" || observed[0].ReaderGenerationID != "rdr-1" {
		t.Fatalf("observed reads = %#v, want one read carrying partition (git:rdr, rdr-1)", observed)
	}

	skipped := map[string][]any{
		"non remote-state data source": remoteStateDataSources("aws_s3_object", interpolatedLocator(stackAKey)),
		"interpolated reader key": remoteStateDataSources("terraform_remote_state", map[string]any{
			"bucket": "tfstate-prod", "bucket_is_literal": true, "key": "${var.stack}/terraform.tfstate", "key_is_literal": false,
		}),
		"non-s3 backend": {map[string]any{
			"data_type": "terraform_remote_state", "data_name": "x", "backend": "gcs",
			"remote_state_locator": literalLocator("b", stackAKey),
		}},
	}
	for name, rows := range skipped {
		if got := ExtractTerraformRemoteStateReads("repo-reader", "", "", "data.tf", rows); len(got) != 0 {
			t.Fatalf("%s: reads = %#v, want none", name, got)
		}
	}
	if got := ExtractTerraformRemoteStateReads("", "", "", "data.tf", remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey))); len(got) != 0 {
		t.Fatalf("blank reader repo: reads = %#v, want none", got)
	}
}

func TestResolveTerraformRemoteStateEvidenceModes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		owner    tfstatebackend.StateKeyOwner
		locator  map[string]any
		wantMode string
	}{
		{"literal bucket and key", stateKeyOwner("repo-owner", "tfstate-prod", true), literalLocator("tfstate-prod", stackAKey), "exact_locator"},
		{"interpolated reader bucket", stateKeyOwner("repo-owner", "tfstate-prod", true), interpolatedLocator(stackAKey), "unique_key_fallback"},
		{"unresolved owner bucket", stateKeyOwner("repo-owner", "", false), literalLocator("tfstate-prod", stackAKey), "unique_key_fallback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveTerraformRemoteStateEvidence(readerIndex(t, tc.locator, tc.owner), nil)
			if len(got.Evidence) != 1 {
				t.Fatalf("evidence = %#v, want one", got.Evidence)
			}
			fact := got.Evidence[0]
			if fact.EvidenceKind != EvidenceKindTerraformRemoteState || fact.RelationshipType != RelReadsConfigFrom {
				t.Fatalf("kind/type = %q/%q", fact.EvidenceKind, fact.RelationshipType)
			}
			if fact.SourceRepoID != "repo-reader" || fact.TargetRepoID != "repo-owner" {
				t.Fatalf("edge = %s -> %s, want repo-reader -> repo-owner", fact.SourceRepoID, fact.TargetRepoID)
			}
			if fact.Confidence != DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindTerraformRemoteState) {
				t.Fatalf("Confidence = %v, want the registry prior", fact.Confidence)
			}
			wantDetails := map[string]any{
				"path": "data.tf", "matched_value": stackAKey, "backend_kind": "s3", "state_key": stackAKey,
				"data_source_name": "stack_a", "resolution_mode": tc.wantMode, "extractor": "terraform",
			}
			for key, want := range wantDetails {
				if fact.Details[key] != want {
					t.Fatalf("Details[%q] = %#v, want %#v", key, fact.Details[key], want)
				}
			}
			if got.Forward.Linked != 1 || got.Reverse != (TerraformRemoteStateResolutionStats{}) {
				t.Fatalf("stats forward=%+v reverse=%+v, want forward Linked=1", got.Forward, got.Reverse)
			}
		})
	}
}

func TestResolveTerraformRemoteStateEvidenceFailsClosed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		locator   map[string]any
		owners    []tfstatebackend.StateKeyOwner
		wantStats TerraformRemoteStateResolutionStats
	}{
		{"no owner", interpolatedLocator(stackAKey), nil, TerraformRemoteStateResolutionStats{Unresolved: 1}},
		{
			"literal buckets disagree", literalLocator("tfstate-b", stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-owner", "tfstate-a", true)},
			TerraformRemoteStateResolutionStats{Unresolved: 1},
		},
		{
			"self-owned key", interpolatedLocator(stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-reader", "tfstate-prod", true)},
			TerraformRemoteStateResolutionStats{Unresolved: 1},
		},
		{
			"two non-self owners", interpolatedLocator(stackAKey),
			[]tfstatebackend.StateKeyOwner{stateKeyOwner("repo-owner", "", false), stateKeyOwner("repo-other", "tfstate-prod", true)},
			TerraformRemoteStateResolutionStats{Ambiguous: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ResolveTerraformRemoteStateEvidence(readerIndex(t, tc.locator, tc.owners...), nil)
			if len(got.Evidence) != 0 {
				t.Fatalf("evidence = %#v, want none", got.Evidence)
			}
			if got.Forward != tc.wantStats {
				t.Fatalf("forward stats = %+v, want %+v", got.Forward, tc.wantStats)
			}
		})
	}
}

func TestResolveTerraformRemoteStateEvidenceScope(t *testing.T) {
	t.Parallel()

	index := readerIndex(t, interpolatedLocator(stackAKey), stateKeyOwner("repo-owner", "tfstate-prod", true))

	forward := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-reader": {}})
	if len(forward.Evidence) != 1 || forward.Forward.Linked != 1 || forward.Reverse.Linked != 0 {
		t.Fatalf("reader-scoped = %+v, want one forward link", forward)
	}

	reverse := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-owner": {}})
	if len(reverse.Evidence) != 1 || reverse.Reverse.Linked != 1 || reverse.Forward.Linked != 0 {
		t.Fatalf("owner-scoped = %+v, want one reverse link", reverse)
	}
	if reverse.Evidence[0].SourceRepoID != "repo-reader" {
		t.Fatalf("reverse evidence source = %q, want the reader", reverse.Evidence[0].SourceRepoID)
	}

	if unrelated := ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-other": {}}); len(unrelated.Evidence) != 0 {
		t.Fatalf("unrelated-scoped evidence = %#v, want none", unrelated.Evidence)
	}
}

// TestDiscoverEvidenceEmitsNoStaticRemoteState pins the #12701 arbiter
// ruling: static discovery never emits remote-state evidence, because it sees
// a partial owner set and evaluates no variables. Only the canonical
// post-activation step does.
func TestDiscoverEvidenceEmitsNoStaticRemoteState(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{ScopeID: "repo-owner", FactKind: "file", Payload: map[string]any{
			"repo_id": "repo-owner", "relative_path": "backend.tf",
			"parsed_file_data": map[string]any{"terraform_backends": []any{map[string]any{
				"backend_kind": "s3", "bucket": "tfstate-prod", "bucket_is_literal": true,
				"key": stackAKey, "key_is_literal": true,
			}}},
		}},
		{ScopeID: "repo-reader", FactKind: "file", Payload: map[string]any{
			"repo_id": "repo-reader", "relative_path": "data.tf",
			"parsed_file_data": map[string]any{
				"terraform_data_sources": remoteStateDataSources("terraform_remote_state", literalLocator("tfstate-prod", stackAKey)),
			},
		}},
	}
	catalog := []CatalogEntry{{RepoID: "repo-owner", Aliases: []string{"repo-owner"}}, {RepoID: "repo-reader", Aliases: []string{"repo-reader"}}}
	for _, fact := range discoverEvidence(t, envelopes, catalog) {
		if fact.EvidenceKind == EvidenceKindTerraformRemoteState {
			t.Fatalf("static discovery emitted %#v, want no TERRAFORM_REMOTE_STATE evidence", fact)
		}
	}
}

func TestResolveTerraformRemoteStateEvidenceDisambiguatesByEnvironmentAndFailsClosed(t *testing.T) {
	t.Parallel()

	qaOwner := stateKeyOwner("repo-net-qa", "acme-qa-terraform-state", true)
	qaOwner.Environment = "qa"
	prodOwner := stateKeyOwner("repo-net-prod", "acme-prod-terraform-state", true)
	prodOwner.Environment = "prod"

	qaReads := ExtractTerraformRemoteStateReads("repo-app-qa", "git:qa", "gen-qa", "envs/qa/data.tf",
		remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	if len(qaReads) != 1 || qaReads[0].Request.ReaderEnvironment != "qa" {
		t.Fatalf("qaReads = %#v, want ReaderEnvironment=qa", qaReads)
	}
	qaRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  qaReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, prodOwner}},
	}, nil)
	if len(qaRes.Evidence) != 1 || qaRes.Evidence[0].TargetRepoID != "repo-net-qa" {
		t.Fatalf("qa resolution = %+v, want link to repo-net-qa", qaRes)
	}

	// Negative: staging reader against qa + prod owners must fail closed as ambiguous.
	stagingReads := ExtractTerraformRemoteStateReads("repo-app-staging", "git:stg", "gen-stg", "envs/staging/data.tf",
		remoteStateDataSources("terraform_remote_state", interpolatedLocator(stackAKey)))
	stagingRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  stagingReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, prodOwner}},
	}, nil)
	if len(stagingRes.Evidence) != 0 || stagingRes.Forward.Ambiguous != 1 {
		t.Fatalf("staging resolution = %+v, want 0 evidence and Ambiguous=1", stagingRes)
	}

	// Negative: two qa owners remain genuinely ambiguous and fail closed.
	qaOwnerDup := stateKeyOwner("repo-net-qa-2", "acme-qa-terraform-state", true)
	qaOwnerDup.Environment = "qa"
	ambigRes := ResolveTerraformRemoteStateEvidence(TerraformRemoteStateIndex{
		Reads:  qaReads,
		Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{stackAStateKey: {qaOwner, qaOwnerDup}},
	}, nil)
	if len(ambigRes.Evidence) != 0 || ambigRes.Forward.Ambiguous != 1 {
		t.Fatalf("duplicate qa resolution = %+v, want 0 evidence and Ambiguous=1", ambigRes)
	}
}
