// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

// TestAnsibleAndPackerEndToEndRuntimeConsumptionAndSecretMatrix proves:
//  1. NativeRepositorySnapshotter -> buildStreamingGeneration emits
//     runtime_declaration.version facts for Ansible YAML and Packer (.pkr.hcl
//     and .pkr.json) with accurate file, line, runtime, raw_spec, and
//     distribution metadata.
//  2. Emitted config_kind="dependency" rows flow through content_entity facts
//     into correlation.ExtractPackageManifestDependencies.
//  3. Mandatory risk:secrets negative matrix: ZERO seeded literal secrets or
//     vault ciphertext hex appear in variables, entity_metadata,
//     content_entity facts, source_cache ("" via source_cache_withheld: true),
//     structured parsed_file_data buckets (excluding raw source under
//     ContentStoreStore), or logs.
func TestAnsibleAndPackerEndToEndRuntimeConsumptionAndSecretMatrix(t *testing.T) {
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prevLogger)

	root := t.TempDir()
	files := map[string]string{
		"group_vars/prod.yml": "$ANSIBLE_VAULT;1.1;AES256\n3132333435363738SEEDVAULTWHOLEFILEHEX\n",
		"host_vars/web.yml": `tomcat_version: "9.0.85"
db_password: "SEED_ANSIBLE_HOSTVAR_LITERAL_1"
vault_pass: "{{ lookup('hashicorp_vault', 'secret/data/prod/db:password') }}"
ssm_key: "{{ lookup('amazon.aws.aws_ssm', '/prod/web/api_key') }}"
`,
		"playbooks/deploy.yml": `---
- name: Deploy VM app
  hosts: web
  vars:
    corretto_version: "17.0.10"
    db_password: "SEED_ANSIBLE_PLAYBOOK_LITERAL_2"
    inline_secret: !vault |
      $ANSIBLE_VAULT;1.1;AES256
      616263646566SEEDINLINEVAULTHEX
  tasks:
    - name: Fetch Tomcat
      ansible.builtin.get_url:
        url: https://archive.apache.org/dist/tomcat/tomcat-9/v9.0.85/bin/apache-tomcat-9.0.85.tar.gz
        dest: /opt/tomcat.tar.gz
`,
		"roles/app/tasks/main.yml": `- name: Install Java 11 Corretto
  ansible.builtin.yum:
    name: java-11-amazon-corretto
    state: present
`,
		"packer/app.pkr.hcl": `variable "api_token" {
  type      = string
  sensitive = true
  default   = "SEED_PACKER_HCL_TOKEN_3"
}

locals {
  db_pass     = vault("secret/data/packer/db", "password")
  aws_key     = aws_secretsmanager("prod/packer/api", "api_key")
  raw_secret  = "SEED_PACKER_HCL_LOCAL_4"
}

source "amazon-ebs" "app" {
  region     = "us-east-1"
  source_ami = "ami-0123456789abcdef0"
  ami_name   = "payments-app"
}

build {
  sources = ["source.amazon-ebs.app"]
  provisioner "ansible" {
    playbook_file = "playbooks/deploy.yml"
  }
  provisioner "shell" {
    inline = [
      "sudo yum install -y java-17-amazon-corretto",
      "curl -fsSL https://archive.apache.org/dist/tomcat/tomcat-9/v9.0.85/bin/apache-tomcat-9.0.85.tar.gz -o /tmp/t.tar.gz"
    ]
  }
}
`,
		"packer/web.pkr.json": `{
  "variables": {
    "aws_secret_key": "SEED_PACKER_JSON_SECRET_5",
    "vault_pass": "{{ vault ` + "`secret/data/web/db`" + ` ` + "`password`" + ` }}",
    "env_tok": "{{ env ` + "`PACKER_WEB_TOKEN`" + ` }}"
  },
  "builders": [
    {
      "type": "amazon-ebs",
      "source_ami": "ami-0fedcba9876543210",
      "region": "us-east-1"
    }
  ],
  "provisioners": [
    {
      "type": "shell",
      "inline": ["sudo apt-get install -y openjdk-17-jdk"]
    }
  ]
}`,
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}

	// Verify private iac_runtime_evidence was stripped from every file payload
	// and .pkr.hcl never fell through into terraform_variables or terraform_locals.
	for _, payload := range snapshot.FileData {
		if _, ok := payload["iac_runtime_evidence"]; ok {
			t.Fatal("private iac_runtime_evidence leaked into snapshot.FileData")
		}
		if p, _ := payload["path"].(string); strings.HasSuffix(p, ".pkr.hcl") {
			for _, tfBucket := range []string{"terraform_variables", "terraform_locals", "terraform_resources"} {
				if rows, ok := payload[tfBucket].([]map[string]any); ok && len(rows) > 0 {
					t.Fatalf(".pkr.hcl fell through into %s: %#v", tfBucket, rows)
				}
			}
		}
	}

	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-12309", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)

	// 1. Verify runtime_declaration.version facts.
	declarations := decodeDeclarationList(t, allEnvelopes)
	type rtKey struct {
		path    string
		runtime string
		spec    string
		dist    string
	}
	gotRT := map[rtKey]bool{}
	for _, d := range declarations {
		dist := ""
		if d.Distribution != nil {
			dist = *d.Distribution
		}
		gotRT[rtKey{path: d.RelativePath, runtime: d.Runtime, spec: d.RawSpec, dist: dist}] = true
		if d.LineNumber < 1 {
			t.Errorf("runtime declaration missing line number: %+v", d)
		}
	}
	for _, want := range []rtKey{
		{path: "host_vars/web.yml", runtime: "tomcat", spec: "9.0.85"},
		{path: "playbooks/deploy.yml", runtime: "java", spec: "17.0.10", dist: "corretto"},
		{path: "playbooks/deploy.yml", runtime: "tomcat", spec: "9.0.85"},
		{path: "roles/app/tasks/main.yml", runtime: "java", spec: "11", dist: "corretto"},
		{path: "packer/app.pkr.hcl", runtime: "java", spec: "17", dist: "corretto"},
		{path: "packer/app.pkr.hcl", runtime: "tomcat", spec: "9.0.85"},
		{path: "packer/web.pkr.json", runtime: "java", spec: "17", dist: "openjdk"},
	} {
		if !gotRT[want] {
			t.Errorf("missing runtime_declaration.version %+v in %+v", want, declarations)
		}
	}

	// 2. Verify consumption.go ingests emitted config_kind="dependency" rows.
	deps := correlation.ExtractPackageManifestDependencies(allEnvelopes)
	gotDep := map[string]bool{}
	for _, dep := range deps {
		gotDep[dep.RelativePath+"|"+dep.DependencyName+"|"+dep.PackageManager] = true
	}
	for _, wantDep := range []string{
		"playbooks/deploy.yml|apache-tomcat|generic",
		"roles/app/tasks/main.yml|java-11-amazon-corretto|rpm",
		"packer/app.pkr.hcl|java-17-amazon-corretto|rpm",
		"packer/app.pkr.hcl|apache-tomcat|generic",
		"packer/web.pkr.json|openjdk-17-jdk|deb",
	} {
		if !gotDep[wantDep] {
			t.Errorf("ExtractPackageManifestDependencies missing %q in %#v", wantDep, gotDep)
		}
	}

	// 3. Mandatory risk:secrets negative matrix: ZERO seeded secrets/ciphertext in
	//    content_entity facts, entity_metadata, source_cache, structured
	//    parsed_file_data buckets (excluding raw source under ContentStoreStore),
	//    or logs.
	forbiddenSeeds := []string{
		"SEEDVAULTWHOLEFILEHEX",
		"SEED_ANSIBLE_HOSTVAR_LITERAL_1",
		"SEED_ANSIBLE_PLAYBOOK_LITERAL_2",
		"SEEDINLINEVAULTHEX",
		"SEED_PACKER_HCL_TOKEN_3",
		"SEED_PACKER_HCL_LOCAL_4",
		"SEED_PACKER_JSON_SECRET_5",
	}

	secretRefCount := 0
	for _, env := range allEnvelopes {
		switch env.FactKind {
		case "content_entity":
			if sc, _ := env.Payload["source_cache"].(string); sc != "" {
				t.Errorf("content_entity %v has non-empty source_cache %q, want empty (source_cache_withheld)", env.Payload["entity_name"], sc)
			}
			if meta, _ := env.Payload["entity_metadata"].(map[string]any); meta != nil && meta["config_kind"] == "secret_reference" {
				secretRefCount++
				if meta["source_cache_withheld"] != true {
					t.Errorf("secret_reference entity missing source_cache_withheld=true: %#v", meta)
				}
			}
			raw, _ := json.Marshal(env.Payload)
			for _, seed := range forbiddenSeeds {
				if strings.Contains(string(raw), seed) {
					t.Fatalf("content_entity fact leaked seed %q: %s", seed, string(raw))
				}
			}
		case "file":
			// Inspect every structured bucket inside parsed_file_data (excluding
			// raw "source", which for ungoverned .yml/.pkr.hcl/.pkr.json remains
			// under ContentStoreStore).
			pfd, _ := env.Payload["parsed_file_data"].(map[string]any)
			for bucket, val := range pfd {
				if bucket == "source" {
					continue
				}
				raw, _ := json.Marshal(val)
				for _, seed := range forbiddenSeeds {
					if strings.Contains(string(raw), seed) {
						t.Fatalf("parsed_file_data[%q] leaked seed %q: %s", bucket, seed, string(raw))
					}
				}
			}
		}
	}
	if secretRefCount < 7 {
		t.Fatalf("emitted secret_reference content_entity count = %d, want >= 7", secretRefCount)
	}

	logOutput := logBuf.String()
	for _, seed := range forbiddenSeeds {
		if strings.Contains(logOutput, seed) {
			t.Fatalf("logs leaked seed %q: %s", seed, logOutput)
		}
	}
}
