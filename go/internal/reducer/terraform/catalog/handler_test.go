// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

type fakeFactLoader struct {
	envelopes []facts.Envelope
	err       error
}

func (f fakeFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return f.envelopes, f.err
}

type recordingStore struct {
	calls     int
	scopeID   string
	genID     string
	providers []terraformcatalog.ProviderDeclarationRow
	modules   []terraformcatalog.ModuleDeclarationRow
	err       error
}

func (s *recordingStore) ReplaceScopeGeneration(
	_ context.Context,
	scopeID string,
	generationID string,
	providers []terraformcatalog.ProviderDeclarationRow,
	modules []terraformcatalog.ModuleDeclarationRow,
) error {
	s.calls++
	s.scopeID = scopeID
	s.genID = generationID
	s.providers = append([]terraformcatalog.ProviderDeclarationRow(nil), providers...)
	s.modules = append([]terraformcatalog.ModuleDeclarationRow(nil), modules...)
	return s.err
}

type fakeBackendQuery struct {
	rows []tfstatebackend.TerraformBackendRow
	err  error
}

func (q fakeBackendQuery) ListTerraformBackendsByLocator(context.Context, string, string) ([]tfstatebackend.TerraformBackendRow, error) {
	return q.rows, q.err
}

func TestHandlerProjectsFileAndLockfileAndModulesIdempotently(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "f-lock",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-infra",
				"relative_path": ".terraform.lock.hcl",
				"parsed_file_data": map[string]any{
					"terraform_lock_providers": []any{
						map[string]any{
							"name":        "registry.terraform.io/hashicorp/aws",
							"source":      "registry.terraform.io/hashicorp/aws",
							"version":     "5.42.0",
							"constraints": "~> 5.0",
							"hash_count":  2,
							"line_number": 1,
						},
					},
				},
			},
		},
		{
			FactID:   "f-main",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-infra",
				"relative_path": "versions.tf",
				"parsed_file_data": map[string]any{
					"terraform_blocks": []any{
						map[string]any{
							"name":                      "terraform",
							"line_number":               1,
							"required_providers":        "aws,random",
							"required_provider_sources": "aws=hashicorp/aws,random=hashicorp/random",
							"required_provider_versions": map[string]any{
								"aws":    ">= 4.10, < 6.0",
								"random": "3.6.2",
							},
						},
					},
					"terraform_providers": []any{
						map[string]any{
							"name":        "aws",
							"source":      "hashicorp/aws",
							"version":     ">= 4.10, < 6.0",
							"alias":       "west",
							"line_number": 18,
						},
					},
					"terraform_modules": []any{
						map[string]any{
							"name":        "vpc",
							"source":      "terraform-aws-modules/vpc/aws",
							"version":     "5.5.0",
							"line_number": 25,
						},
						map[string]any{
							"name":        "internal_net",
							"source":      "git::https://github.com/acme/tf-net.git?ref=v1.4.2",
							"line_number": 35,
						},
						map[string]any{
							"name":        "local_app",
							"source":      "./modules/app",
							"line_number": 45,
						},
					},
				},
			},
		},
	}

	store := &recordingStore{}
	handler := Handler{
		Facts: fakeFactLoader{envelopes: envelopes},
		Store: store,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-1",
		ScopeID:      "git:repo-infra",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainTerraformCatalogProjection,
	}

	res1, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle(1) error = %v", err)
	}
	if res1.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle(1) status = %q, want succeeded", res1.Status)
	}
	if len(store.providers) != 4 {
		t.Fatalf("provider count = %d, want 4 (1 lockfile + 2 required_providers + 1 provider_block)", len(store.providers))
	}
	if len(store.modules) != 3 {
		t.Fatalf("module count = %d, want 3", len(store.modules))
	}

	// Verify retry idempotency: second run produces identical counts & rows.
	firstProviders := append([]terraformcatalog.ProviderDeclarationRow(nil), store.providers...)
	firstModules := append([]terraformcatalog.ModuleDeclarationRow(nil), store.modules...)
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle(2) error = %v", err)
	}
	if len(store.providers) != len(firstProviders) || len(store.modules) != len(firstModules) {
		t.Fatalf("retry diverged: providers %d vs %d, modules %d vs %d",
			len(store.providers), len(firstProviders), len(store.modules), len(firstModules))
	}
	// Check git ?ref=v1.4.2 promoted to exact 1.4.2.
	foundGit := false
	for _, m := range store.modules {
		if m.ModuleName == "internal_net" {
			foundGit = true
			if m.SourceKind != terraformcatalog.ModuleSourceKindGit || m.NormalizedSource != "github.com/acme/tf-net" {
				t.Fatalf("git module = %+v", m)
			}
			if m.SpecKind != terraformcatalog.SpecKindExact || m.VersionMajor == nil || *m.VersionMajor != 1 || *m.VersionMinor != 4 || *m.VersionPatch != 2 {
				t.Fatalf("git module version = %+v, want exact 1.4.2", m)
			}
		}
	}
	if !foundGit {
		t.Fatal("missing internal_net module row")
	}
}

func TestHandlerProjectsAppliedStateBindingsWithBackendResolution(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:        "b-1",
			ScopeID:       "state_snapshot:s3:abc123",
			GenerationID:  "gen-s1",
			FactKind:      cloud.TerraformStateProviderBindingFactKind,
			SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"resource_address":        "aws_instance.a",
				"provider_address":        `provider["registry.terraform.io/hashicorp/aws"]`,
				"provider_source_address": "registry.terraform.io/hashicorp/aws",
				"provider_type":           "aws",
			},
		},
		{
			FactID:        "b-2",
			ScopeID:       "state_snapshot:s3:abc123",
			GenerationID:  "gen-s1",
			FactKind:      cloud.TerraformStateProviderBindingFactKind,
			SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"resource_address":        "aws_instance.b",
				"provider_address":        `provider["registry.terraform.io/hashicorp/aws"]`,
				"provider_source_address": "registry.terraform.io/hashicorp/aws",
				"provider_type":           "aws",
			},
		},
	}

	resolver := tfstatebackend.NewResolver(fakeBackendQuery{
		rows: []tfstatebackend.TerraformBackendRow{{
			RepoID:           "repo-prod-infra",
			ScopeID:          "git:repo-prod-infra",
			CommitID:         "deadbeef",
			CommitObservedAt: time.Now().UTC(),
			BackendKind:      "s3",
			LocatorHash:      "abc123",
		}},
	})
	store := &recordingStore{}
	handler := Handler{
		Facts:           fakeFactLoader{envelopes: envelopes},
		Store:           store,
		BackendResolver: resolver,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-state",
		ScopeID:      "state_snapshot:s3:abc123",
		GenerationID: "gen-s1",
		Domain:       reducercontract.DomainTerraformCatalogProjection,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.providers) != 1 {
		t.Fatalf("applied_state provider rows = %d, want 1 deduplicated row", len(store.providers))
	}
	row := store.providers[0]
	if row.SourceKind != terraformcatalog.ProviderSourceKindAppliedState {
		t.Fatalf("source_kind = %q, want applied_state", row.SourceKind)
	}
	if row.RepoID != "repo-prod-infra" {
		t.Fatalf("repo_id = %q, want repo-prod-infra", row.RepoID)
	}
	if row.SpecKind != terraformcatalog.SpecKindUnresolved || row.VersionMajor != nil {
		t.Fatalf("applied_state version = (%q, %v), want (unresolved, nil)", row.SpecKind, row.VersionMajor)
	}
}

func TestHandlerAppliedStateTransientBackendResolverErrorBubblesUp(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("postgres timeout")
	handler := Handler{
		Facts: fakeFactLoader{envelopes: []facts.Envelope{{
			FactID:        "b-1",
			FactKind:      cloud.TerraformStateProviderBindingFactKind,
			SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"resource_address": "aws_instance.a",
				"provider_address": `provider["registry.terraform.io/hashicorp/aws"]`,
			},
		}}},
		Store:           &recordingStore{},
		BackendResolver: tfstatebackend.NewResolver(fakeBackendQuery{err: wantErr}),
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		ScopeID:      "state_snapshot:s3:abc123",
		GenerationID: "gen-s1",
		Domain:       reducercontract.DomainTerraformCatalogProjection,
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, wantErr)
	}
}

func TestHandlerExtractsTerragruntTFRQueryVersion(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{{
		FactID:   "f-tg",
		FactKind: "file",
		Payload: map[string]any{
			"repo_id":       "repo-infra",
			"relative_path": "env/prod/terragrunt.hcl",
			"parsed_file_data": map[string]any{
				"terraform_modules": []any{
					map[string]any{
						"name":        "terragrunt_vpc",
						"source":      "tfr:///terraform-aws-modules/vpc/aws?version=5.5.0",
						"line_number": 3,
					},
					map[string]any{
						"name":        "terragrunt_eks",
						"source":      "tfr:///terraform-aws-modules/eks/aws?version=~>%2020.0",
						"line_number": 10,
					},
				},
			},
		},
	}}

	store := &recordingStore{}
	handler := Handler{
		Facts: fakeFactLoader{envelopes: envelopes},
		Store: store,
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-tg",
		ScopeID:      "git:repo-infra",
		GenerationID: "gen-tg",
		Domain:       reducercontract.DomainTerraformCatalogProjection,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.modules) != 2 {
		t.Fatalf("module count = %d, want 2", len(store.modules))
	}
	byName := make(map[string]terraformcatalog.ModuleDeclarationRow, 2)
	for _, m := range store.modules {
		byName[m.ModuleName] = m
	}
	vpc := byName["terragrunt_vpc"]
	if vpc.NormalizedSource != "terraform-aws-modules/vpc/aws" || vpc.RawVersion != "5.5.0" ||
		vpc.SpecKind != terraformcatalog.SpecKindExact || vpc.VersionMajor == nil || *vpc.VersionMajor != 5 ||
		vpc.VersionMinor == nil || *vpc.VersionMinor != 5 || vpc.VersionPatch == nil || *vpc.VersionPatch != 0 {
		t.Fatalf("terragrunt_vpc = %+v, want exact 5.5.0", vpc)
	}
	eks := byName["terragrunt_eks"]
	if eks.NormalizedSource != "terraform-aws-modules/eks/aws" || eks.RawVersion != "~> 20.0" ||
		eks.SpecKind != terraformcatalog.SpecKindRange || eks.VersionMajor != nil {
		t.Fatalf("terragrunt_eks = %+v, want range ~> 20.0", eks)
	}
}

func TestHandlerMalformedStateProviderBindingReturnsFactDecodeError(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		schemaVer    string
		payload      map[string]any
		wantField    string
		wantMajorErr bool
	}{
		{
			name:      "missing provider_address",
			schemaVer: "1.0.0",
			payload: map[string]any{
				"resource_address":        "aws_instance.web",
				"provider_source_address": "registry.terraform.io/hashicorp/aws",
				"provider_type":           "aws",
			},
			wantField: "provider_address",
		},
		{
			name:      "missing resource_address",
			schemaVer: "1.0.0",
			payload: map[string]any{
				"provider_address":        `provider["registry.terraform.io/hashicorp/aws"]`,
				"provider_source_address": "registry.terraform.io/hashicorp/aws",
				"provider_type":           "aws",
			},
			wantField: "resource_address",
		},
		{
			name:      "unsupported schema major",
			schemaVer: "99.0.0",
			payload: map[string]any{
				"resource_address": "aws_instance.web",
				"provider_address": `provider["registry.terraform.io/hashicorp/aws"]`,
			},
			wantMajorErr: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := &recordingStore{}
			handler := Handler{
				Facts: fakeFactLoader{envelopes: []facts.Envelope{{
					FactID:        "b-bad",
					ScopeID:       "state_snapshot:s3:abc123",
					GenerationID:  "gen-s1",
					FactKind:      cloud.TerraformStateProviderBindingFactKind,
					SchemaVersion: tc.schemaVer,
					Payload:       tc.payload,
				}}},
				Store: store,
			}

			_, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "i-bad-binding",
				ScopeID:      "state_snapshot:s3:abc123",
				GenerationID: "gen-s1",
				Domain:       reducercontract.DomainTerraformCatalogProjection,
			})
			if err == nil {
				t.Fatalf("Handle() error = nil, want classified *factdecode.FactDecodeError (never silently succeed)")
			}
			if store.calls != 0 {
				t.Fatalf("ReplaceScopeGeneration calls = %d, want 0 when decode fails", store.calls)
			}

			var decodeErr *decode.FactDecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("Handle() error = %v (%T), want wrapped *factdecode.FactDecodeError", err, err)
			}
			if decodeErr.Retryable() {
				t.Fatal("FactDecodeError.Retryable() = true, want false")
			}
			if got := decodeErr.FailureClass(); got != factschema.ClassificationInputInvalid {
				t.Fatalf("FactDecodeError.FailureClass() = %q, want %q", got, factschema.ClassificationInputInvalid)
			}

			var schemaErr *factschema.DecodeError
			if !errors.As(err, &schemaErr) {
				t.Fatalf("Handle() error = %v, want wrapped *factschema.DecodeError", err)
			}
			if tc.wantField != "" && schemaErr.Field != tc.wantField {
				t.Fatalf("DecodeError.Field = %q, want %q", schemaErr.Field, tc.wantField)
			}
			if tc.wantMajorErr && !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
				t.Fatalf("Handle() error = %v, want ErrUnsupportedSchemaMajor", err)
			}
		})
	}
}

func TestExtractModulesExcludesFixturePathsAndUnresolvedInterpolations(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "f-examples-root",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "examples/complete/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "doc_placeholder",
							"source":      "git::https://github.com/your-org/tf-modules.git//vpc?ref=v1.0.0",
							"line_number": 5,
						},
					},
				},
			},
		},
		{
			FactID:   "f-examples-nested",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "modules/vpc/examples/basic/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "nested_example",
							"source":      "../../",
							"line_number": 3,
						},
					},
				},
			},
		},
		{
			FactID:   "f-example-singular",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "example/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "singular_example",
							"source":      "terraform-aws-modules/vpc/aws",
							"line_number": 4,
						},
					},
				},
			},
		},
		{
			FactID:   "f-testdata",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "testdata/vpc/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "testdata_mod",
							"source":      "terraform-aws-modules/vpc/aws",
							"line_number": 7,
						},
					},
				},
			},
		},
		{
			FactID:   "f-fixtures",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "modules/iam/fixtures/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "fixture_mod",
							"source":      "terraform-aws-modules/iam/aws",
							"line_number": 9,
						},
					},
				},
			},
		},
		{
			FactID:   "f-prod-with-interpolation-and-real",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "envs/test/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "iam_wrapper",
							"source":      "${feature.terraform_aws_iam_module.value}//wrappers/iam-role",
							"line_number": 10,
						},
						map[string]any{
							"name":        "real_vpc",
							"source":      "terraform-aws-modules/vpc/aws",
							"version":     "5.5.0",
							"line_number": 20,
						},
					},
				},
			},
		},
		{
			FactID:   "f-examples-prefix-not-banned",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-mod",
				"relative_path": "examples-service/main.tf",
				"parsed_file_data": map[string]any{
					"terraform_modules": []any{
						map[string]any{
							"name":        "service_mod",
							"source":      "git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3",
							"line_number": 12,
						},
					},
				},
			},
		},
	}

	_, modules, err := ExtractFromEnvelopes("git:repo-mod", "gen-1", "", envelopes)
	if err != nil {
		t.Fatalf("ExtractFromEnvelopes() error = %v", err)
	}
	if len(modules) != 2 {
		t.Fatalf("len(modules) = %d, want 2 (real_vpc + service_mod); got %+v", len(modules), modules)
	}
	gotNames := map[string]bool{}
	for _, m := range modules {
		gotNames[m.ModuleName] = true
	}
	if !gotNames["real_vpc"] || !gotNames["service_mod"] {
		t.Fatalf("got module names %v, want real_vpc and service_mod", gotNames)
	}
}

func TestExtractModulesNormalizesInterpolatedRefsAndRejectsInterpolatedPaths(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{{
		FactID:   "f-interp",
		FactKind: "file",
		Payload: map[string]any{
			"repo_id":       "repo-infra-stack",
			"relative_path": "envs/prod/terragrunt.hcl",
			"parsed_file_data": map[string]any{
				"terraform_modules": []any{
					map[string]any{
						"name":        "clean_git",
						"source":      "git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3",
						"line_number": 10,
					},
					map[string]any{
						"name":        "git_interpolated_ref",
						"source":      "git::git@github.com:acme/tf-modules.git//wrapper?ref=${feature.version.value}",
						"line_number": 20,
					},
					map[string]any{
						"name":        "git_literal_ref_with_interpolated_param",
						"source":      "git::https://github.com/acme/tf-modules.git//net?ref=v2.0.0&depth=${var.depth}",
						"line_number": 30,
					},
					map[string]any{
						"name":        "git_depth_and_interpolated_ref",
						"source":      "git::https://github.com/org/repo.git?depth=1&ref=${var.ref}",
						"line_number": 35,
					},
					map[string]any{
						"name":        "git_interpolated_credentials",
						"source":      "git::https://oauth2:${var.token}@gitlab.com/org/repo.git?ref=v1",
						"line_number": 36,
					},
					map[string]any{
						"name":        "git_literal_credentials",
						"source":      "git::https://oauth2:literal-secret@gitlab.com/org/repo.git?ref=v1.2.0",
						"line_number": 37,
					},
					map[string]any{
						"name":        "registry_interpolated_version",
						"source":      "tfr:///terraform-aws-modules/vpc/aws?version=${var.vpc_ver}",
						"line_number": 40,
					},
					map[string]any{
						"name":        "local_repo_root_helper",
						"source":      "${get_repo_root()}/modules/network",
						"line_number": 50,
					},
					map[string]any{
						"name":        "local_path_root_helper",
						"source":      "${path.root}/modules/iam",
						"line_number": 51,
					},
					map[string]any{
						"name":        "local_path_module_helper",
						"source":      "${path.module}/modules/local_helper",
						"line_number": 52,
					},
					map[string]any{
						"name":        "local_terragrunt_dir_helper",
						"source":      "${get_terragrunt_dir()}/modules/tg_local",
						"line_number": 53,
					},
					map[string]any{
						"name":        "rejected_parent_terragrunt_dir",
						"source":      "${get_parent_terragrunt_dir()}/modules/parent",
						"line_number": 54,
					},
					map[string]any{
						"name":        "rejected_path_relative_to_include",
						"source":      "${path_relative_to_include()}/modules/rel",
						"line_number": 55,
					},
					map[string]any{
						"name":        "clean_source_interpolated_version_field",
						"source":      "terraform-aws-modules/eks/aws",
						"version":     "${var.eks_version}",
						"line_number": 60,
					},
					map[string]any{
						"name":        "rejected_git_interpolated_host",
						"source":      "git::${feature.terraform_aws_iam_module.value}//wrappers/iam-role",
						"line_number": 70,
					},
					map[string]any{
						"name":        "rejected_git_interpolated_hostname",
						"source":      "git::https://${var.host}/acme/tf-modules.git//vpc?ref=v1.0.0",
						"line_number": 80,
					},
					map[string]any{
						"name":        "rejected_git_interpolated_org",
						"source":      "git::https://github.com/${var.org}/tf-modules.git//vpc?ref=v1.0.0",
						"line_number": 90,
					},
					map[string]any{
						"name":        "rejected_git_interpolated_subdir",
						"source":      "git::https://github.com/acme/tf-modules.git//${local.subdir}?ref=v1.0.0",
						"line_number": 100,
					},
				},
			},
		},
	}}

	_, modules, err := ExtractFromEnvelopes("git:repo-infra-stack", "gen-1", "", envelopes)
	if err != nil {
		t.Fatalf("ExtractFromEnvelopes() error = %v", err)
	}
	if len(modules) != 12 {
		t.Fatalf("len(modules) = %d, want 12; got %+v", len(modules), modules)
	}
	byName := make(map[string]terraformcatalog.ModuleDeclarationRow, len(modules))
	for _, m := range modules {
		if strings.Contains(m.Source, "${") || strings.Contains(m.NormalizedSource, "${") || strings.Contains(m.RawVersion, "${") {
			t.Fatalf("module %q leaked raw interpolation: source=%q normalized=%q raw_version=%q", m.ModuleName, m.Source, m.NormalizedSource, m.RawVersion)
		}
		if strings.Contains(m.Source, "oauth2:") || strings.Contains(m.Source, "literal-secret") {
			t.Fatalf("module %q leaked credentials in persisted source=%q", m.ModuleName, m.Source)
		}
		byName[m.ModuleName] = m
	}

	if got := byName["clean_git"]; got.Source != "git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3" || got.RawVersion != "v1.2.3" || got.SpecKind != terraformcatalog.SpecKindExact {
		t.Fatalf("clean_git = %+v", got)
	}
	if got := byName["git_interpolated_ref"]; got.Source != "git::git@github.com:acme/tf-modules.git//wrapper" || got.NormalizedSource != "github.com/acme/tf-modules//wrapper" || got.RawVersion != "" || got.SpecKind != terraformcatalog.SpecKindUnresolved || got.VersionMajor != nil {
		t.Fatalf("git_interpolated_ref = %+v", got)
	}
	if got := byName["git_literal_ref_with_interpolated_param"]; got.Source != "git::https://github.com/acme/tf-modules.git//net?ref=v2.0.0" || got.RawVersion != "v2.0.0" || got.SpecKind != terraformcatalog.SpecKindExact {
		t.Fatalf("git_literal_ref_with_interpolated_param = %+v", got)
	}
	if got := byName["git_depth_and_interpolated_ref"]; got.Source != "git::https://github.com/org/repo.git?depth=1" || got.NormalizedSource != "github.com/org/repo" || got.RawVersion != "" || got.SpecKind != terraformcatalog.SpecKindUnresolved {
		t.Fatalf("git_depth_and_interpolated_ref = %+v", got)
	}
	if got := byName["git_interpolated_credentials"]; got.Source != "git::https://gitlab.com/org/repo.git?ref=v1" || got.NormalizedSource != "gitlab.com/org/repo" || got.RawVersion != "v1" || got.SpecKind != terraformcatalog.SpecKindPartial {
		t.Fatalf("git_interpolated_credentials = %+v", got)
	}
	if got := byName["git_literal_credentials"]; got.Source != "git::https://gitlab.com/org/repo.git?ref=v1.2.0" || got.NormalizedSource != "gitlab.com/org/repo" || got.RawVersion != "v1.2.0" || got.SpecKind != terraformcatalog.SpecKindExact {
		t.Fatalf("git_literal_credentials = %+v", got)
	}
	if got := byName["registry_interpolated_version"]; got.Source != "tfr:///terraform-aws-modules/vpc/aws" || got.NormalizedSource != "terraform-aws-modules/vpc/aws" || got.RawVersion != "" || got.SpecKind != terraformcatalog.SpecKindUnresolved {
		t.Fatalf("registry_interpolated_version = %+v", got)
	}
	if got := byName["local_repo_root_helper"]; got.Source != "modules/network" || got.NormalizedSource != "modules/network" || got.SourceKind != terraformcatalog.ModuleSourceKindLocal {
		t.Fatalf("local_repo_root_helper = %+v", got)
	}
	if got := byName["local_path_root_helper"]; got.Source != "modules/iam" || got.NormalizedSource != "modules/iam" || got.SourceKind != terraformcatalog.ModuleSourceKindLocal {
		t.Fatalf("local_path_root_helper = %+v", got)
	}
	if got := byName["local_path_module_helper"]; got.Source != "./modules/local_helper" || got.NormalizedSource != "./modules/local_helper" || got.SourceKind != terraformcatalog.ModuleSourceKindLocal {
		t.Fatalf("local_path_module_helper = %+v", got)
	}
	if got := byName["local_terragrunt_dir_helper"]; got.Source != "./modules/tg_local" || got.NormalizedSource != "./modules/tg_local" || got.SourceKind != terraformcatalog.ModuleSourceKindLocal {
		t.Fatalf("local_terragrunt_dir_helper = %+v", got)
	}
	if got := byName["clean_source_interpolated_version_field"]; got.RawVersion != "" || got.SpecKind != terraformcatalog.SpecKindUnresolved {
		t.Fatalf("clean_source_interpolated_version_field = %+v", got)
	}
}
