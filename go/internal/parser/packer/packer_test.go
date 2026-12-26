// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	packercontract "github.com/eshu-hq/eshu-sdk/parsercontract/packer"
)

func TestParseHCLFullPackerTemplateAndSecretSuppression(t *testing.T) {
	t.Parallel()

	src := `packer {
  required_version = ">= 1.10.0"
}

variable "tomcat_version" {
  type    = string
  default = "9.0.85"
}

variable "api_token" {
  type      = string
  sensitive = true
  default   = "SEED_PACKER_HCL_SENSITIVE_DEFAULT_999"
}

variable "db_password" {
  type    = string
  default = "SEED_PACKER_HCL_PASSWORD_DEFAULT_999"
}

locals {
  vault_db_pass = vault("secret/data/prod/db", "password")
  aws_api_key   = aws_secretsmanager("prod/payments/api", "api_key")
  ci_token      = env("PACKER_CI_TOKEN")
  literal_pass  = "SEED_PACKER_LOCAL_SECRET_999"
}

source "amazon-ebs" "app" {
  region        = "us-east-1"
  ami_name      = "payments-app-{{timestamp}}"
  instance_type = "t3.medium"
  source_ami    = "ami-0123456789abcdef0"

  source_ami_filter {
    filters = {
      name = "al2023-base-ami-*"
    }
    owners      = ["137112412989"]
    most_recent = true
  }
}

build {
  sources = ["source.amazon-ebs.app"]

  provisioner "ansible" {
    playbook_file = "playbooks/payments-deploy.yml"
    role_paths    = ["roles/tomcat"]
  }

  provisioner "shell" {
    inline = [
      "sudo yum install -y java-17-amazon-corretto-devel openssl=3.0.13",
      "curl -fsSL https://archive.apache.org/dist/tomcat/tomcat-9/v${var.tomcat_version}/bin/apache-tomcat-${var.tomcat_version}.tar.gz -o /tmp/tomcat.tar.gz"
    ]
  }

  post-processor "manifest" {
    output = "manifest.json"
  }
}
`

	p := hclparse.NewParser()
	file, diags := p.ParseHCL([]byte(src), "packer/app.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	res := ParseHCL("packer/app.pkr.hcl", file.Body.(*hclsyntax.Body), []byte(src))

	// Check runtime evidence.
	type wantRT struct {
		runtime string
		version string
		dist    string
	}
	for _, want := range []wantRT{
		{runtime: "packer", version: ">= 1.10.0"},
		{runtime: "tomcat", version: "9.0.85"},
		{runtime: "java", version: "17", dist: "corretto"},
	} {
		found := false
		for _, got := range res.RuntimeEvidence.Values {
			if got.Runtime == want.runtime && got.Value == want.version && got.Distribution == want.dist && got.Line >= 1 {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing runtime %+v in %+v", want, res.RuntimeEvidence.Values)
		}
	}

	// Check secret_reference rows & source_cache_withheld.
	secrets := map[string]map[string]any{}
	deps := map[string]map[string]any{}
	var hasSource, hasProv, hasPP bool
	for _, row := range res.Variables {
		if row["source_cache_withheld"] != true {
			t.Errorf("row %v missing source_cache_withheld=true", row["name"])
		}
		switch row["config_kind"] {
		case "secret_reference":
			secrets[row["name"].(string)] = row
		case "dependency":
			deps[row["name"].(string)] = row
		case "packer_source":
			hasSource = row["source_ami"] == "ami-0123456789abcdef0" && row["source_ami_filter_name"] == "al2023-base-ami-*"
		case "packer_provisioner":
			hasProv = row["playbook_file"] == "playbooks/payments-deploy.yml"
		case "packer_post_processor":
			hasPP = row["post_processor_type"] == "manifest"
		}
	}
	if !hasSource || !hasProv || !hasPP {
		t.Fatalf("missing packer structure rows: source=%v prov=%v pp=%v", hasSource, hasProv, hasPP)
	}
	for _, wantSecret := range []string{
		"secret_reference:vault:password",
		"secret_reference:aws_secretsmanager:api_key",
		"secret_reference:env:PACKER_CI_TOKEN",
	} {
		row, ok := secrets[wantSecret]
		if !ok {
			t.Fatalf("missing secret_reference %q in %#v", wantSecret, secrets)
		}
		if row["source_format"] != "packer_hcl" {
			t.Errorf("secret %q source_format = %#v, want packer_hcl", wantSecret, row["source_format"])
		}
	}
	for _, wantDep := range []string{"apache-tomcat", "java-17-amazon-corretto-devel", "openssl"} {
		if _, ok := deps[wantDep]; !ok {
			t.Errorf("missing dependency %q in %#v", wantDep, deps)
		}
	}

	rawOut, _ := json.Marshal(res)
	outStr := string(rawOut)
	for _, forbidden := range []string{
		"SEED_PACKER_HCL_SENSITIVE_DEFAULT_999",
		"SEED_PACKER_HCL_PASSWORD_DEFAULT_999",
		"SEED_PACKER_LOCAL_SECRET_999",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("Packer HCL output leaked literal secret %q: %s", forbidden, outStr)
		}
	}
}

func TestParseJSONLegacyPackerAndSecretSuppression(t *testing.T) {
	t.Parallel()

	src := `{
  "variables": {
    "tomcat_version": "9.0.85",
    "aws_secret_key": "SEED_PACKER_JSON_LITERAL_SECRET_999",
    "db_pass": "{{ vault ` + "`secret/data/prod/db`" + ` ` + "`password`" + ` }}",
    "api_key": "{{ aws_secretsmanager ` + "`prod/app/keys`" + ` ` + "`api_key`" + ` }}",
    "ci_token": "{{ env ` + "`PACKER_JSON_TOKEN`" + ` }}"
  },
  "builders": [
    {
      "type": "amazon-ebs",
      "name": "web-ami",
      "region": "us-east-1",
      "source_ami": "ami-0987654321fedcba0",
      "ami_name": "web-ami-{{timestamp}}"
    }
  ],
  "provisioners": [
    {
      "type": "ansible",
      "playbook_file": "playbooks/web.yml"
    },
    {
      "type": "shell",
      "inline": [
        "sudo apt-get install -y openjdk-17-jdk",
        "wget https://archive.apache.org/dist/tomcat/tomcat-9/v{{ user ` + "`tomcat_version`" + ` }}/bin/apache-tomcat-{{ user ` + "`tomcat_version`" + ` }}.tar.gz"
      ]
    }
  ],
  "post-processors": ["manifest"]
}`

	var doc map[string]any
	if err := json.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !packercontract.IsJSONDocument("packer/web.pkr.json", doc) {
		t.Fatal("IsJSONDocument() = false, want true")
	}

	res := ParseJSON("packer/web.pkr.json", doc, []byte(src))
	secrets := map[string]map[string]any{}
	deps := map[string]map[string]any{}
	for _, row := range res.Variables {
		if row["source_cache_withheld"] != true {
			t.Errorf("row %v missing source_cache_withheld=true", row["name"])
		}
		switch row["config_kind"] {
		case "secret_reference":
			secrets[row["name"].(string)] = row
		case "dependency":
			deps[row["name"].(string)] = row
		}
	}

	for _, wantSecret := range []string{
		"secret_reference:vault:password",
		"secret_reference:aws_secretsmanager:api_key",
		"secret_reference:env:PACKER_JSON_TOKEN",
	} {
		row, ok := secrets[wantSecret]
		if !ok {
			t.Fatalf("missing secret_reference %q in %#v", wantSecret, secrets)
		}
		if row["source_format"] != "packer_json" {
			t.Errorf("secret %q source_format = %#v, want packer_json", wantSecret, row["source_format"])
		}
	}
	for _, wantDep := range []string{"apache-tomcat", "openjdk-17-jdk"} {
		if _, ok := deps[wantDep]; !ok {
			t.Errorf("missing dependency %q in %#v", wantDep, deps)
		}
	}

	foundTomcat := false
	foundJava := false
	for _, rt := range res.RuntimeEvidence.Values {
		if rt.Runtime == "tomcat" && rt.Value == "9.0.85" {
			foundTomcat = true
		}
		if rt.Runtime == "java" && rt.Value == "17" && rt.Distribution == "openjdk" {
			foundJava = true
		}
	}
	if !foundTomcat || !foundJava {
		t.Fatalf("missing runtime evidence tomcat=%v java=%v in %+v", foundTomcat, foundJava, res.RuntimeEvidence.Values)
	}

	rawOut, _ := json.Marshal(res)
	if strings.Contains(string(rawOut), "SEED_PACKER_JSON_LITERAL_SECRET_999") {
		t.Fatalf("Packer JSON output leaked literal secret: %s", string(rawOut))
	}
}
