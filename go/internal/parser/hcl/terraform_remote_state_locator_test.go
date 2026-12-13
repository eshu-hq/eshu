// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl_test

import (
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/parser/parsertest"
)

// TestRemoteStateLocatorKeepsInterpolatedSafeAttributes pins issue #12701:
// the remote_state_locator map keeps every allowlisted locator attribute,
// literal or interpolated, with a per-attribute _is_literal flag, while
// remote_state_config stays literal-only for its existing readers and every
// secret or non-allowlisted key stays out of both maps.
func TestRemoteStateLocatorKeepsInterpolatedSafeAttributes(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "main.tf")
	writeTestFile(t, filePath, `data "terraform_remote_state" "stack_a" {
  backend = "s3"
  config = {
    bucket     = "${var.aws_profile}-terraform-state"
    key        = "stack-a/terraform.tfstate"
    region     = var.region
    role_arn   = "arn:aws:iam::123456789012:role/secret"
    access_key = "AKIAEXAMPLE"
    secret_key = "secret"
    token      = "secret-token"
    profile    = "ops"
  }
}
`)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}
	got, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath() error = %v, want nil", err)
	}

	row := parsertest.AssertBucketItemByName(t, got, "terraform_data_sources", "terraform_remote_state.stack_a")
	locator, ok := row["remote_state_locator"].(map[string]any)
	if !ok {
		t.Fatalf("remote_state_locator = %T, want map[string]any", row["remote_state_locator"])
	}
	wantValues := map[string]string{
		"bucket": "${var.aws_profile}-terraform-state",
		"key":    "stack-a/terraform.tfstate",
		"region": "var.region",
	}
	for name, want := range wantValues {
		if locator[name] != want {
			t.Fatalf("remote_state_locator[%q] = %#v, want %q", name, locator[name], want)
		}
	}
	wantLiteral := map[string]bool{"bucket": false, "key": true, "region": false}
	for name, want := range wantLiteral {
		if locator[name+"_is_literal"] != want {
			t.Fatalf("remote_state_locator[%q_is_literal] = %#v, want %v", name, locator[name+"_is_literal"], want)
		}
	}
	for _, unsafe := range []string{"role_arn", "access_key", "secret_key", "token", "profile"} {
		if _, leaked := locator[unsafe]; leaked {
			t.Fatalf("remote_state_locator leaked unsafe key %q", unsafe)
		}
		if _, leaked := locator[unsafe+"_is_literal"]; leaked {
			t.Fatalf("remote_state_locator leaked unsafe flag %q_is_literal", unsafe)
		}
	}

	cfg, _ := row["remote_state_config"].(map[string]any)
	if _, has := cfg["bucket"]; has {
		t.Fatalf("remote_state_config[bucket] = %#v, want omitted: the map stays literal-only", cfg["bucket"])
	}
	if cfg["key"] != "stack-a/terraform.tfstate" {
		t.Fatalf("remote_state_config[key] = %#v, want literal key", cfg["key"])
	}
	if len(cfg) != 1 {
		t.Fatalf("remote_state_config = %#v, want only the literal key", cfg)
	}
}
