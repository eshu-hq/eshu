// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"testing"

	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

func intPtr(v int) *int { return &v }

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func TestClassifyVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      string
		wantKind string
		maj      *int
		min      *int
		pat      *int
	}{
		{name: "exact semver", raw: "5.42.0", wantKind: terraformcatalog.SpecKindExact, maj: intPtr(5), min: intPtr(42), pat: intPtr(0)},
		{name: "exact with leading v", raw: "v5.42.1", wantKind: terraformcatalog.SpecKindExact, maj: intPtr(5), min: intPtr(42), pat: intPtr(1)},
		{name: "exact equals pin", raw: "= 4.67.0", wantKind: terraformcatalog.SpecKindExact, maj: intPtr(4), min: intPtr(67), pat: intPtr(0)},
		{name: "exact prerelease", raw: "5.0.0-rc1", wantKind: terraformcatalog.SpecKindExact, maj: intPtr(5), min: intPtr(0), pat: intPtr(0)},
		{name: "partial major minor", raw: "5.42", wantKind: terraformcatalog.SpecKindPartial, maj: intPtr(5), min: intPtr(42)},
		{name: "partial major only", raw: "5", wantKind: terraformcatalog.SpecKindPartial, maj: intPtr(5)},
		{name: "partial wildcard", raw: "5.42.x", wantKind: terraformcatalog.SpecKindPartial, maj: intPtr(5), min: intPtr(42)},
		{name: "range pessimistic", raw: "~> 5.0", wantKind: terraformcatalog.SpecKindRange},
		{name: "range multi constraint", raw: ">= 4.10, < 6.0", wantKind: terraformcatalog.SpecKindRange},
		{name: "range not equal + lower", raw: "!= 5.1.0, >= 5.0.0", wantKind: terraformcatalog.SpecKindRange},
		{name: "unresolved blank", raw: "", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved interpolation", raw: "${var.aws_version}", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved branch ref", raw: "main", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved latest", raw: "latest", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved hex git sha 12-char", raw: "4b825dc642cb", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved hex git sha leading zero", raw: "09f3a2c1", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved hex git sha digits prefix", raw: "1234abcd", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved hex git sha 16-char overflow", raw: "9876543210abcdef", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved timestamp tag 12-digit", raw: "202604101234", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved timestamp tag 14-digit", raw: "20250101120000", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved int32 overflow minor", raw: "1.2147483648.0", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved int32 overflow patch", raw: "1.2.9999999999", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved trailing dot", raw: "5.42.", wantKind: terraformcatalog.SpecKindUnresolved},
		{name: "unresolved bare letter suffix on semver", raw: "5.10a", wantKind: terraformcatalog.SpecKindUnresolved},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyVersion(tc.raw)
			if got.SpecKind != tc.wantKind {
				t.Fatalf("ClassifyVersion(%q).SpecKind = %q, want %q", tc.raw, got.SpecKind, tc.wantKind)
			}
			if !equalIntPtr(got.Major, tc.maj) || !equalIntPtr(got.Minor, tc.min) || !equalIntPtr(got.Patch, tc.pat) {
				t.Fatalf("ClassifyVersion(%q) version = (%v, %v, %v), want (%v, %v, %v)",
					tc.raw, got.Major, got.Minor, got.Patch, tc.maj, tc.min, tc.pat)
			}
		})
	}
}

func TestNormalizeProviderSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw      string
		fallback string
		want     string
	}{
		{"hashicorp/aws", "", "registry.terraform.io/hashicorp/aws"},
		{"registry.terraform.io/hashicorp/aws", "", "registry.terraform.io/hashicorp/aws"},
		{`provider["registry.terraform.io/hashicorp/aws"]`, "", "registry.terraform.io/hashicorp/aws"},
		{"", "aws", "registry.terraform.io/hashicorp/aws"},
		{"terraform.example.com/ACME/custom", "", "terraform.example.com/acme/custom"},
	}

	for _, tc := range cases {
		if got := NormalizeProviderSource(tc.raw, tc.fallback); got != tc.want {
			t.Fatalf("NormalizeProviderSource(%q, %q) = %q, want %q", tc.raw, tc.fallback, got, tc.want)
		}
	}
}

func TestClassifyModuleSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw      string
		wantNorm string
		wantKind string
		wantRef  string
	}{
		{"terraform-aws-modules/vpc/aws", "terraform-aws-modules/vpc/aws", terraformcatalog.ModuleSourceKindRegistry, ""},
		{"tfr:///terraform-aws-modules/vpc/aws//modules/vpc", "terraform-aws-modules/vpc/aws//modules/vpc", terraformcatalog.ModuleSourceKindRegistry, ""},
		{"tfr:///terraform-aws-modules/vpc/aws?version=5.5.0", "terraform-aws-modules/vpc/aws", terraformcatalog.ModuleSourceKindRegistry, "5.5.0"},
		{"tfr:///terraform-aws-modules/vpc/aws//modules/vpc?version=~>+5.0", "terraform-aws-modules/vpc/aws//modules/vpc", terraformcatalog.ModuleSourceKindRegistry, "~> 5.0"},
		{"registry.terraform.io/terraform-aws-modules/eks/aws", "terraform-aws-modules/eks/aws", terraformcatalog.ModuleSourceKindRegistry, ""},
		{"app.terraform.io/acme/vpc/aws", "app.terraform.io/acme/vpc/aws", terraformcatalog.ModuleSourceKindRegistry, ""},
		{"git::https://github.com/Acme/terraform-aws-vpc.git//modules/net?ref=v2.4.1", "github.com/acme/terraform-aws-vpc//modules/net", terraformcatalog.ModuleSourceKindGit, "v2.4.1"},
		{"GIT::https://github.com/Acme/terraform-aws-vpc.git?ref=v2.4.1", "github.com/acme/terraform-aws-vpc", terraformcatalog.ModuleSourceKindGit, "v2.4.1"},
		{"HG::https://hg.example.com/Acme/infra-mod?ref=v1.0.0", "hg.example.com/acme/infra-mod", terraformcatalog.ModuleSourceKindGit, "v1.0.0"},
		{"git@github.com:Acme/infra-modules.git?ref=main", "github.com/acme/infra-modules", terraformcatalog.ModuleSourceKindGit, "main"},
		{"./modules/network/", "./modules/network", terraformcatalog.ModuleSourceKindLocal, ""},
		{"../shared/vpc", "../shared/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_repo_root()}/modules/vpc", "modules/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_repo_root()}/modules/vpc/", "modules/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${path.root}/modules/vpc", "modules/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_repo_root()}", ".", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_repo_root()}/.", ".", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${path.root}", ".", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${path.module}/modules/vpc", "./modules/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${path.module}/../shared/vpc", "../shared/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${path.module}", ".", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_terragrunt_dir()}/modules/vpc", "./modules/vpc", terraformcatalog.ModuleSourceKindLocal, ""},
		{"${get_terragrunt_dir()}", ".", terraformcatalog.ModuleSourceKindLocal, ""},
		// Helper prefixes followed by non-slash suffixes must not match as local helpers.
		{"${path.module}-suffix", "", "", ""},
		{"${get_terragrunt_dir()}-suffix", "", "", ""},
		{"${get_repo_root()}_suffix", "", "", ""},
		{"${path.root}_suffix", "", "", ""},
		// Include-dependent Terragrunt helpers cannot be resolved without include context; leave unresolved.
		{"${get_parent_terragrunt_dir()}/modules/vpc", "", "", ""},
		{"${get_parent_terragrunt_dir()}", "", "", ""},
		{"${path_relative_to_include()}/modules/vpc", "", "", ""},
		{"${path_relative_to_include()}", "", "", ""},
		{"git::git@github.com:org/tf-modules.git//wrapper?ref=${feature.version.value}", "github.com/org/tf-modules//wrapper", terraformcatalog.ModuleSourceKindGit, ""},
		{"git::https://github.com/acme/tf-modules.git//vpc?ref=v${local.version}", "github.com/acme/tf-modules//vpc", terraformcatalog.ModuleSourceKindGit, ""},
		{"git::https://github.com/acme/tf-modules.git//vpc?ref=v1.2.3&depth=${var.depth}", "github.com/acme/tf-modules//vpc", terraformcatalog.ModuleSourceKindGit, "v1.2.3"},
		{"git::https://github.com/org/repo.git?depth=1&ref=${var.ref}", "github.com/org/repo", terraformcatalog.ModuleSourceKindGit, ""},
		{"git::https://github.com/org/repo.git?depth=1&ref=%24%7Bvar.ref%7D", "github.com/org/repo", terraformcatalog.ModuleSourceKindGit, ""},
		// Git URLs with interpolated credentials strip userinfo before checking placeholders.
		{"git::https://oauth2:${var.token}@gitlab.com/org/repo.git?ref=v1", "gitlab.com/org/repo", terraformcatalog.ModuleSourceKindGit, "v1"},
		{"git::https://${var.token}@github.com/acme/tf-modules.git//vpc?ref=v1.0.0", "github.com/acme/tf-modules//vpc", terraformcatalog.ModuleSourceKindGit, "v1.0.0"},
		{"git::https://oauth2:${var.token}@gitlab.com/org/repo.git?depth=1&ref=${var.ref}", "gitlab.com/org/repo", terraformcatalog.ModuleSourceKindGit, ""},
		{"tfr:///terraform-aws-modules/vpc/aws?version=${var.vpc_version}", "terraform-aws-modules/vpc/aws", terraformcatalog.ModuleSourceKindRegistry, ""},
		// Unresolved interpolations in module source paths, hosts, orgs, or subdirs must be rejected.
		{"${feature.terraform_aws_iam_module.value}//wrappers/iam-role", "", "", ""},
		{"git::${feature.terraform_aws_iam_module.value}//wrappers/iam-role", "", "", ""},
		{"git::https://${var.host}/acme/tf-modules.git//vpc?ref=v1.0.0", "", "", ""},
		{"git::https://oauth2:${var.token}@${var.host}/org/repo.git?ref=v1", "", "", ""},
		{"git::https://oauth2:${var.token}@gitlab.com/${var.org}/repo.git?ref=v1", "", "", ""},
		{"git::https://github.com/acme/tf-modules.git//${local.subdir}?ref=v1.0.0", "", "", ""},
		{"git::https://github.com/acme/tf-modules.git#ref=${var.ref}", "", "", ""},
		{"${var.module_source}", "", "", ""},
		{"./modules/${var.env}", "", "", ""},
		{"../shared/${local.module_name}", "", "", ""},
		{"${get_repo_root()}/modules/${var.name}", "", "", ""},
		{"git::https://github.com/${var.org}/tf-modules.git?ref=v1.0.0", "", "", ""},
		{"tfr:///${var.module}/aws?version=1.0.0", "", "", ""},
		{"{{ .ModuleSource }}", "", "", ""},
		{"$MODULE_SOURCE", "", "", ""},
	}

	for _, tc := range cases {
		gotNorm, gotKind, gotRef := ClassifyModuleSource(tc.raw)
		if gotNorm != tc.wantNorm || gotKind != tc.wantKind || gotRef != tc.wantRef {
			t.Fatalf("ClassifyModuleSource(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, gotNorm, gotKind, gotRef, tc.wantNorm, tc.wantKind, tc.wantRef)
		}
	}
}

func TestStripGitURLUserinfo(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "interpolated credentials stripped",
			raw:  "git::https://oauth2:${var.token}@gitlab.com/org/repo.git?ref=v1",
			want: "git::https://gitlab.com/org/repo.git?ref=v1",
		},
		{
			name: "empty authority with at-sign in path preserved",
			raw:  "git::https:///user@host/repo.git",
			want: "git::https:///user@host/repo.git",
		},
		{
			name: "empty authority with query at-sign preserved",
			raw:  "git::https://?ref=v1@tag",
			want: "git::https://?ref=v1@tag",
		},
		{
			name: "userinfo with empty host rejected",
			raw:  "git::https://oauth2:@/org/repo.git",
			want: "",
		},
		{
			name: "scp syntax unchanged",
			raw:  "git@github.com:org/repo.git",
			want: "git@github.com:org/repo.git",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := stripGitURLUserinfo(tc.raw); got != tc.want {
				t.Fatalf("stripGitURLUserinfo(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestSanitizeModuleSourceQueryAndFragment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		norm string
		kind string
		want string
	}{
		{
			name: "url-encoded placeholder dropped while clean param preserved",
			raw:  "git::https://github.com/org/repo.git?depth=1&ref=%24%7Bvar.ref%7D",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git?depth=1",
		},
		{
			name: "malformed percent escape preserved when non-placeholder",
			raw:  "git::https://github.com/org/repo.git?depth=1&bad=%ZZ",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git?depth=1&bad=%ZZ",
		},
		{
			name: "clean fragment preserved when query sanitized",
			raw:  "git::https://github.com/org/repo.git?ref=${var.ref}#readme",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git#readme",
		},
		{
			name: "clean query and clean fragment preserved",
			raw:  "git::https://github.com/org/repo.git?depth=1&ref=${var.ref}#readme",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git?depth=1#readme",
		},
		{
			name: "empty trailing fragment stripped without dangling hash",
			raw:  "git::https://github.com/org/repo.git?ref=${var.ref}#",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git",
		},
		{
			name: "interpolated fragment stripped while clean query kept",
			raw:  "git::https://github.com/org/repo.git?depth=1&ref=${var.ref}#${var.frag}",
			norm: "github.com/org/repo",
			kind: terraformcatalog.ModuleSourceKindGit,
			want: "git::https://github.com/org/repo.git?depth=1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeModuleSource(tc.raw, tc.norm, tc.kind); got != tc.want {
				t.Fatalf("sanitizeModuleSource(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}
