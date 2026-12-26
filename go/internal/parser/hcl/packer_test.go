// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestPackerHCLDoesNotFallThroughToTerraformBlocks(t *testing.T) {
	t.Parallel()

	filePath := writeHCLTestFile(t, "app.pkr.hcl", `variable "api_token" {
  type      = string
  sensitive = true
  default   = "SEED_MUST_NOT_LEAK_VIA_TERRAFORM_VARIABLES"
}

locals {
  db_pass    = vault("secret/data/prod/db", "password")
  raw_secret = "SEED_MUST_NOT_LEAK_VIA_TERRAFORM_LOCALS"
}

source "amazon-ebs" "app" {
  source_ami = "ami-0123456789abcdef0"
  region     = "us-east-1"
}

build {
  sources = ["source.amazon-ebs.app"]
  provisioner "shell" {
    inline = ["sudo yum install -y java-11-amazon-corretto"]
  }
}
`)

	got, err := Parse(filePath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil", err)
	}

	for _, tfBucket := range []string{"terraform_variables", "terraform_locals", "terraform_resources", "terraform_blocks"} {
		rows := bucketForTest(t, got, tfBucket)
		if len(rows) != 0 {
			t.Fatalf("%s = %#v, want empty (Packer .pkr.hcl must not fall through to Terraform)", tfBucket, rows)
		}
	}

	vars := bucketForTest(t, got, "variables")
	if len(vars) == 0 {
		t.Fatal("variables bucket is empty, want Packer rows")
	}
	if _, ok := got["iac_runtime_evidence"].(shared.RuntimeEvidence); !ok {
		t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", got["iac_runtime_evidence"])
	}

	raw, _ := json.Marshal(got)
	for _, forbidden := range []string{
		"SEED_MUST_NOT_LEAK_VIA_TERRAFORM_VARIABLES",
		"SEED_MUST_NOT_LEAK_VIA_TERRAFORM_LOCALS",
	} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("Packer HCL payload leaked %q: %s", forbidden, string(raw))
		}
	}
}

func TestPackerVarsHCLDispatchesViaParserContract(t *testing.T) {
	t.Parallel()

	filePath := writeHCLTestFile(t, "prod.pkrvars.hcl", "aws_region = \"us-east-1\"\n")
	got, err := Parse(filePath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse(prod.pkrvars.hcl) error = %v, want nil", err)
	}
	if rows := bucketForTest(t, got, "terraform_variables"); len(rows) != 0 {
		t.Fatalf("terraform_variables = %#v, want empty for .pkrvars.hcl", rows)
	}
	if _, ok := got["iac_runtime_evidence"].(shared.RuntimeEvidence); !ok {
		t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", got["iac_runtime_evidence"])
	}
}
