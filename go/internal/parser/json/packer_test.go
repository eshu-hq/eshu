// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	stdjson "encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestParsePackerJSONTemplate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "app.pkr.json")
	body := `{
  "variables": {
    "aws_secret_key": "SEED_JSON_PKR_SECRET_999",
    "vault_pass": "{{ vault ` + "`secret/data/app/db`" + ` ` + "`password`" + ` }}"
  },
  "builders": [
    {
      "type": "amazon-ebs",
      "source_ami": "ami-0abcdef1234567890",
      "region": "us-east-1"
    }
  ],
  "provisioners": [
    {
      "type": "ansible",
      "playbook_file": "playbooks/deploy.yml"
    },
    {
      "type": "shell",
      "inline": ["sudo yum install -y java-17-amazon-corretto"]
    }
  ]
}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Parse(path, false, shared.Options{}, Config{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if _, ok := got["iac_runtime_evidence"].(shared.RuntimeEvidence); !ok {
		t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", got["iac_runtime_evidence"])
	}
	vars, ok := got["variables"].([]map[string]any)
	if !ok || len(vars) == 0 {
		t.Fatalf("variables = %#v, want non-empty Packer rows", got["variables"])
	}
	raw, _ := stdjson.Marshal(got)
	if strings.Contains(string(raw), "SEED_JSON_PKR_SECRET_999") {
		t.Fatalf("Packer JSON payload leaked literal secret: %s", string(raw))
	}
}
