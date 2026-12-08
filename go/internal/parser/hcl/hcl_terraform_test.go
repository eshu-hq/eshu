// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/parser/parsertest"
)

func TestDefaultEngineParsePathHCLTerraformBlockMetadata(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "main.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	parsertest.AssertNamedBucketContains(t, got, "terraform_blocks", "terraform")
	parsertest.AssertBucketContainsFieldValue(t, got, "terraform_blocks", "required_providers", "aws")
	parsertest.AssertBucketContainsFieldValue(t, got, "terraform_blocks", "required_provider_sources", "aws=hashicorp/aws")

	blocks, ok := got["terraform_blocks"].([]map[string]any)
	if !ok {
		t.Fatalf("terraform_blocks = %T, want []map[string]any", got["terraform_blocks"])
	}
	if len(blocks) != 1 {
		t.Fatalf("len(terraform_blocks) = %d, want 1", len(blocks))
	}
	if got, want := blocks[0]["required_provider_count"], 1; got != want {
		t.Fatalf("terraform_blocks[0].required_provider_count = %#v, want %#v", got, want)
	}
	versions, ok := blocks[0]["required_provider_versions"].(map[string]string)
	if !ok {
		t.Fatalf("terraform_blocks[0].required_provider_versions = %T, want map[string]string", blocks[0]["required_provider_versions"])
	}
	if got, want := versions["aws"], "~> 5.0"; got != want {
		t.Fatalf("terraform_blocks[0].required_provider_versions[aws] = %q, want %q", got, want)
	}
}

func TestDefaultEngineParsePathHCLRequiredProviderVersionsWithoutProviderBlock(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "versions.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 4.10, < 6.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.6.2"
    }
    null = {
      source = "hashicorp/null"
    }
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}
	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	providers, ok := got["terraform_providers"].([]map[string]any)
	if !ok || len(providers) != 0 {
		t.Fatalf("terraform_providers = %#v, want empty slice", got["terraform_providers"])
	}
	blocks, ok := got["terraform_blocks"].([]map[string]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("terraform_blocks = %#v, want 1 block", got["terraform_blocks"])
	}
	versions, ok := blocks[0]["required_provider_versions"].(map[string]string)
	if !ok {
		t.Fatalf("required_provider_versions = %T, want map[string]string", blocks[0]["required_provider_versions"])
	}
	if versions["aws"] != ">= 4.10, < 6.0" {
		t.Fatalf("versions[aws] = %q, want %q", versions["aws"], ">= 4.10, < 6.0")
	}
	if versions["random"] != "3.6.2" {
		t.Fatalf("versions[random] = %q, want %q", versions["random"], "3.6.2")
	}
	if _, exists := versions["null"]; exists {
		t.Fatalf("versions[null] = %q, want omitted when version attribute is absent", versions["null"])
	}
}

func TestDefaultEngineParsePathHCLMultipleTerraformBlocksDoNotDuplicateRequiredProviders(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "main.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "s3" {
    bucket = "app-tfstate"
    key    = "app/terraform.tfstate"
    region = "us-east-1"
  }
}

terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}
	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	blocks, ok := got["terraform_blocks"].([]map[string]any)
	if !ok || len(blocks) != 2 {
		t.Fatalf("terraform_blocks = %#v, want 2 blocks", got["terraform_blocks"])
	}

	var backendBlock, providersBlock map[string]any
	for _, b := range blocks {
		switch b["line_number"] {
		case 1:
			backendBlock = b
		case 9:
			providersBlock = b
		}
	}
	if backendBlock == nil || providersBlock == nil {
		t.Fatalf("expected blocks at lines 1 and 9, got %#v", blocks)
	}
	if _, hasVersions := backendBlock["required_provider_versions"]; hasVersions {
		t.Fatalf("backend terraform block unexpectedly duplicated required_provider_versions: %#v", backendBlock)
	}
	if count := backendBlock["required_provider_count"]; count != 0 {
		t.Fatalf("backend terraform block required_provider_count = %#v, want 0", count)
	}
	versions, ok := providersBlock["required_provider_versions"].(map[string]string)
	if !ok || versions["aws"] != "~> 5.0" {
		t.Fatalf("providers terraform block required_provider_versions = %#v, want aws=~> 5.0", providersBlock["required_provider_versions"])
	}
}

func TestDefaultEngineParsePathHCLTerraformBackendMetadata(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "backend.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "s3" {
    bucket = "app-tfstate-prod"
    key    = "services/api/terraform.tfstate"
    region = "us-east-1"
    secret_key = "should-not-be-indexed"
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	backend := parsertest.AssertBucketItemByName(t, got, "terraform_backends", "s3")
	if got, want := backend["backend_kind"], "s3"; got != want {
		t.Fatalf("terraform_backends[0].backend_kind = %#v, want %#v", got, want)
	}
	if got, want := backend["bucket"], "app-tfstate-prod"; got != want {
		t.Fatalf("terraform_backends[0].bucket = %#v, want %#v", got, want)
	}
	if got, want := backend["key"], "services/api/terraform.tfstate"; got != want {
		t.Fatalf("terraform_backends[0].key = %#v, want %#v", got, want)
	}
	if got, want := backend["region"], "us-east-1"; got != want {
		t.Fatalf("terraform_backends[0].region = %#v, want %#v", got, want)
	}
	if got, want := backend["key_is_literal"], true; got != want {
		t.Fatalf("terraform_backends[0].key_is_literal = %#v, want %#v", got, want)
	}
	if _, ok := backend["secret_key"]; ok {
		t.Fatalf("terraform_backends[0].secret_key = %#v, want omitted", backend["secret_key"])
	}
	if _, ok := backend["secret_key_is_literal"]; ok {
		t.Fatalf("terraform_backends[0].secret_key_is_literal = %#v, want omitted", backend["secret_key_is_literal"])
	}
}

func TestDefaultEngineParsePathHCLTerraformBackendMarksDynamicMetadata(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "backend.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "s3" {
    bucket = var.state_bucket
    key    = "services/${terraform.workspace}/terraform.tfstate"
    region = "us-east-1"
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	backend := parsertest.AssertBucketItemByName(t, got, "terraform_backends", "s3")
	if got, want := backend["bucket_is_literal"], false; got != want {
		t.Fatalf("terraform_backends[0].bucket_is_literal = %#v, want %#v", got, want)
	}
	if got, want := backend["key_is_literal"], false; got != want {
		t.Fatalf("terraform_backends[0].key_is_literal = %#v, want %#v", got, want)
	}
	if got, want := backend["region_is_literal"], true; got != want {
		t.Fatalf("terraform_backends[0].region_is_literal = %#v, want %#v", got, want)
	}
}

func TestDefaultEngineParsePathHCLTerraformBackendAttributeLineNumbers(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "backend.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "s3" {
    bucket = var.state_bucket
    key    = "services/api/terraform.tfstate"
    region = "us-east-1"
    workspace_key_prefix = terraform.workspace
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	backend := parsertest.AssertBucketItemByName(t, got, "terraform_backends", "s3")
	cases := []struct {
		field string
		want  int
	}{
		{field: "bucket_line_number", want: 3},
		{field: "key_line_number", want: 4},
		{field: "region_line_number", want: 5},
		{field: "workspace_key_prefix_line_number", want: 6},
	}
	for _, tc := range cases {
		if got := backend[tc.field]; got != tc.want {
			t.Fatalf("terraform_backends[0].%s = %#v, want %#v", tc.field, got, tc.want)
		}
	}
}

// TestDefaultEngineParsePathHCLLocalBackendBareBlockOmitsPathAttribute is the
// parser-layer regression for issue #5594: a bare `backend "local" {}` block
// (no `path` attribute — the ordinary way to write a local backend, since
// Terraform itself defaults path to "terraform.tfstate") must not emit a
// state_path row field. The row's own "path" field (the source .tf file this
// backend block was parsed from) must stay untouched.
func TestDefaultEngineParsePathHCLLocalBackendBareBlockOmitsPathAttribute(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "env", "prod", "main.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "local" {}
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	backend := parsertest.AssertBucketItemByName(t, got, "terraform_backends", "local")
	if got, want := backend["backend_kind"], "local"; got != want {
		t.Fatalf("terraform_backends[0].backend_kind = %#v, want %#v", got, want)
	}
	if _, ok := backend["state_path"]; ok {
		t.Fatalf("terraform_backends[0].state_path = %#v, want omitted for a bare block", backend["state_path"])
	}
	if got, ok := backend["path"].(string); !ok || !strings.HasSuffix(got, filepath.Join("env", "prod", "main.tf")) {
		t.Fatalf("terraform_backends[0].path = %#v, want the source file path (unchanged by the local backend fix)", backend["path"])
	}
}

// TestDefaultEngineParsePathHCLLocalBackendCapturesPathAttributeSeparately
// proves an explicit `path` attribute on a local backend is captured under
// "state_path" (not "path", which already holds the source .tf file path for
// every backend row) so both values survive without one silently overwriting
// the other (issue #5594).
func TestDefaultEngineParsePathHCLLocalBackendCapturesPathAttributeSeparately(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "env", "prod", "main.tf")
	writeTestFile(
		t,
		filePath,
		`terraform {
  backend "local" {
    path = "custom/terraform.tfstate"
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	backend := parsertest.AssertBucketItemByName(t, got, "terraform_backends", "local")
	if got, want := backend["state_path"], "custom/terraform.tfstate"; got != want {
		t.Fatalf("terraform_backends[0].state_path = %#v, want %#v", got, want)
	}
	if got, want := backend["state_path_is_literal"], true; got != want {
		t.Fatalf("terraform_backends[0].state_path_is_literal = %#v, want %#v", got, want)
	}
	if got, want := backend["state_path_line_number"], 3; got != want {
		t.Fatalf("terraform_backends[0].state_path_line_number = %#v, want %#v", got, want)
	}
	if got, ok := backend["path"].(string); !ok || !strings.HasSuffix(got, filepath.Join("env", "prod", "main.tf")) {
		t.Fatalf("terraform_backends[0].path = %#v, want the source file path, not overwritten by the "+
			"backend's own path attribute", backend["path"])
	}
}

func TestDefaultEngineParsePathHCLTerraformResourceMultiplicityMetadata(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "main.tf")
	writeTestFile(
		t,
		filePath,
		`resource "aws_s3_bucket" "logs" {
  count = 2
}

resource "aws_iam_user" "writer" {
  for_each = { alice = "reader" }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}

	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	resources, ok := got["terraform_resources"].([]map[string]any)
	if !ok {
		t.Fatalf("terraform_resources = %T, want []map[string]any", got["terraform_resources"])
	}
	if len(resources) != 2 {
		t.Fatalf("len(terraform_resources) = %d, want 2", len(resources))
	}

	bucket := parsertest.AssertBucketItemByName(t, got, "terraform_resources", "aws_s3_bucket.logs")
	if got, want := bucket["count"], "2"; got != want {
		t.Fatalf("terraform_resources[aws_s3_bucket.logs].count = %#v, want %#v", got, want)
	}
	if got, want := bucket["provider"], "aws"; got != want {
		t.Fatalf("terraform_resources[aws_s3_bucket.logs].provider = %#v, want %#v", got, want)
	}
	if got, want := bucket["resource_service"], "s3"; got != want {
		t.Fatalf("terraform_resources[aws_s3_bucket.logs].resource_service = %#v, want %#v", got, want)
	}
	if got, want := bucket["resource_category"], "storage"; got != want {
		t.Fatalf("terraform_resources[aws_s3_bucket.logs].resource_category = %#v, want %#v", got, want)
	}

	user := parsertest.AssertBucketItemByName(t, got, "terraform_resources", "aws_iam_user.writer")
	if got, want := user["for_each"], `{ alice = "reader" }`; got != want {
		t.Fatalf("terraform_resources[aws_iam_user.writer].for_each = %#v, want %#v", got, want)
	}
	if got, want := user["resource_category"], "security"; got != want {
		t.Fatalf("terraform_resources[aws_iam_user.writer].resource_category = %#v, want %#v", got, want)
	}
}

func TestDefaultEngineParsePathHCLRemoteStateDataSourceSafeLiteralsOnly(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "main.tf")
	writeTestFile(
		t,
		filePath,
		`data "terraform_remote_state" "network" {
  backend = "s3"
  config = {
    bucket     = "tfstate-prod"
    key        = "network/terraform.tfstate"
    region     = "us-east-1"
    role_arn   = "arn:aws:iam::123456789012:role/secret"
    access_key = var.aws_access_key
    token      = "secret-token-should-not-leak"
  }
}

data "terraform_remote_state" "dynamic" {
  backend = var.backend_kind
  config = {
    bucket = "${var.prefix}-state"
    key    = "app/terraform.tfstate"
  }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}
	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	net := parsertest.AssertBucketItemByName(t, got, "terraform_data_sources", "terraform_remote_state.network")
	if net["backend"] != "s3" {
		t.Fatalf("network.backend = %#v, want s3", net["backend"])
	}
	cfg, ok := net["remote_state_config"].(map[string]any)
	if !ok {
		t.Fatalf("network.remote_state_config = %T, want map[string]any", net["remote_state_config"])
	}
	if cfg["bucket"] != "tfstate-prod" || cfg["key"] != "network/terraform.tfstate" || cfg["region"] != "us-east-1" {
		t.Fatalf("network.remote_state_config = %#v, want literal s3 locator keys", cfg)
	}
	for _, secretKey := range []string{"role_arn", "access_key", "token"} {
		if _, leaked := cfg[secretKey]; leaked {
			t.Fatalf("network.remote_state_config leaked unsafe key %q", secretKey)
		}
	}

	dyn := parsertest.AssertBucketItemByName(t, got, "terraform_data_sources", "terraform_remote_state.dynamic")
	if _, hasDynamicBackend := dyn["backend"]; hasDynamicBackend {
		t.Fatalf("dynamic.backend = %#v, want omitted for non-literal var.backend_kind", dyn["backend"])
	}
	dynCfg, _ := dyn["remote_state_config"].(map[string]any)
	if _, hasDynamicBucket := dynCfg["bucket"]; hasDynamicBucket {
		t.Fatalf("dynamic.remote_state_config[bucket] = %#v, want omitted for interpolated value", dynCfg["bucket"])
	}
	if dynCfg["key"] != "app/terraform.tfstate" {
		t.Fatalf("dynamic.remote_state_config[key] = %#v, want literal key retained", dynCfg["key"])
	}
}
