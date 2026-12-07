// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	stdjson "encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/packer"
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

func TestParseEmptyPackerJSONAttachesEmptyRuntimeEvidence(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "empty object", body: "{}"},
		{name: "empty array", body: "[]"},
		{name: "whitespace", body: "   \r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "empty.pkr.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Parse(path, false, shared.Options{}, Config{})
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			ev, ok := got["iac_runtime_evidence"].(shared.RuntimeEvidence)
			if !ok {
				t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", got["iac_runtime_evidence"])
			}
			if ev.Digest != shared.RuntimeDigest([]byte(tc.body)) || ev.ByteSize != len(tc.body) {
				t.Fatalf("RuntimeEvidence digest/size mismatch: %+v", ev)
			}
		})
	}
}

func TestParsePackerDirSpecialJSONAttachesRuntimeEvidenceAndExcludesTFVars(t *testing.T) {
	t.Parallel()

	if packer.IsRuntimeJSONPath("packer/prod.tfvars.json") {
		t.Fatal("packer.IsRuntimeJSONPath(packer/prod.tfvars.json) = true, want false")
	}

	dir := t.TempDir()
	packerDir := filepath.Join(dir, "packer")
	if err := os.MkdirAll(packerDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "cfn.json",
			body: `{"AWSTemplateFormatVersion":"2010-09-09","Resources":{"B":{"Type":"AWS::S3::Bucket"}}}`,
		},
		{
			name: "warehouse_replay.json",
			body: `{"metadata":{"warehouse":"snowflake"},"assets":[],"query_history":[]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(packerDir, tc.name)
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Parse(path, false, shared.Options{}, Config{})
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			ev, ok := got["iac_runtime_evidence"].(shared.RuntimeEvidence)
			if !ok {
				t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", got["iac_runtime_evidence"])
			}
			if ev.Digest != shared.RuntimeDigest([]byte(tc.body)) || ev.ByteSize != len(tc.body) {
				t.Fatalf("RuntimeEvidence digest/size mismatch: %+v", ev)
			}
		})
	}
}
