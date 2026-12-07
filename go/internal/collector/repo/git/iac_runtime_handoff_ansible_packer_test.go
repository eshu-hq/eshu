// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	gitruntime "github.com/eshu-hq/eshu/go/internal/collector/repo/git/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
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
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
	})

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

func TestAnsibleAndPackerCRLFHandoffNoStreamDrops(t *testing.T) {
	root := t.TempDir()
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	files := map[string]string{
		"playbooks/crlf.yml": crlf("---\n- hosts: all\n  vars:\n    corretto_version: \"17.0.10\"\n"),
		"packer/crlf.pkr.hcl": crlf(`variable "tomcat_version" {
  type    = string
  default = "9.0.85"
}
source "amazon-ebs" "web" {
  region = "us-east-1"
}
`),
		"packer/crlf.pkr.json": crlf(`{
  "builders": [{"type": "amazon-ebs"}],
  "provisioners": [{"type": "shell", "inline": ["sudo apt-get install -y openjdk-17-jdk"]}]
}`),
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}
	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-crlf", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)
	if collected.Generation.PreparseIdentityDropped.Load() {
		t.Fatalf("CRLF files caused stream drop: %v", collected.Generation.PreparseIdentityDroppedPaths.Sorted())
	}
	declarations := decodeDeclarationList(t, allEnvelopes)
	want := map[string]bool{
		"playbooks/crlf.yml|java":    false,
		"packer/crlf.pkr.hcl|tomcat": false,
		"packer/crlf.pkr.json|java":  false,
	}
	for _, d := range declarations {
		key := d.RelativePath + "|" + d.Runtime
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("missing CRLF runtime_declaration.version for %q in %+v", k, declarations)
		}
	}
}

func TestAnsibleAndPackerAdmissionAlignment(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"site.yml":                        "---\n- hosts: all\n  vars:\n    python_version: \"3.11.7\"\n",
		"site.yaml":                       "---\n- hosts: all\n  vars:\n    ruby_version: \"3.2.3\"\n",
		"playbook.yml":                    "---\n- hosts: all\n  vars:\n    php_version: \"8.2.15\"\n",
		"playbook.yaml":                   "---\n- hosts: all\n  vars:\n    go_version: \"1.22.5\"\n",
		"deploy.yml":                      "---\n- hosts: web\n  tasks:\n    - ansible.builtin.yum:\n        name: java-11-amazon-corretto\n",
		"ami/web-image.json":              `{"builders":[{"type":"amazon-ebs"}],"provisioners":[{"type":"shell","inline":["sudo apt-get install -y openjdk-17-jdk"]}]}`,
		"packer/legacy.json":              `{"builders":[{"type":"amazon-ebs"}],"provisioners":[{"type":"shell","inline":["sudo yum install -y java-17-amazon-corretto"]}]}`,
		"packer/empty.pkr.json":           `{}`,
		"vendor/roles/app/tasks/main.yml": "- name: Vendored\n  ansible.builtin.yum:\n    name: java-11-amazon-corretto\n",
		"node_modules/packer/app.pkr.hcl": "variable \"tomcat_version\" {\n  default = \"9.0.85\"\n}\n",
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshotter := NativeRepositorySnapshotter{
		Now:              func() time.Time { return observed },
		DiscoveryOptions: discovery.Options{PreservedPathGlobs: []string{"vendor/**", "node_modules/**"}},
	}
	snapshot, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}
	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-admit", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)
	if collected.Generation.PreparseIdentityDropped.Load() {
		t.Fatalf("unexpected stream drop: %v", collected.Generation.PreparseIdentityDroppedPaths.Sorted())
	}
	declarations := decodeDeclarationList(t, allEnvelopes)
	gotPaths := map[string]bool{}
	for _, d := range declarations {
		gotPaths[d.RelativePath] = true
	}
	for _, wantPath := range []string{"site.yml", "site.yaml", "playbook.yml", "playbook.yaml", "deploy.yml", "ami/web-image.json", "packer/legacy.json"} {
		if !gotPaths[wantPath] {
			t.Errorf("missing runtime_declaration.version for %q in %+v", wantPath, declarations)
		}
	}
	for _, forbiddenPath := range []string{"vendor/roles/app/tasks/main.yml", "node_modules/packer/app.pkr.hcl"} {
		if gotPaths[forbiddenPath] {
			t.Fatalf("vendored path %q emitted runtime_declaration.version: %+v", forbiddenPath, declarations)
		}
	}

	// Verify vendored paths never mark dropped even when IACRuntimeExpected is true and snapshot lacks them.
	vendoredSnapshot := &RepositorySnapshot{IACRuntimeExpected: true}
	for _, vendored := range []string{"vendor/roles/app/tasks/main.yml", "node_modules/packer/app.pkr.hcl"} {
		var dropped atomic.Bool
		paths := &scope.StreamDroppedPaths{}
		candidates := map[string]gitruntime.Candidate{}
		noteComposerOrRuntimeCandidate(vendoredSnapshot, candidates, vendored, "hosts: all", &dropped, paths)
		if dropped.Load() || len(candidates) != 0 || len(paths.Sorted()) != 0 {
			t.Fatalf("vendored path %q caused drop=%v candidates=%v paths=%v", vendored, dropped.Load(), candidates, paths.Sorted())
		}
	}
}

func TestPackerCompactJSONAndAnsibleSameLineDistinctEntityIDs(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"packer/compact.pkr.json": `{"builders":[{"type":"amazon-ebs","name":"dup"},{"type":"amazon-ebs","name":"dup"}],"provisioners":[{"type":"ansible","playbook_file":"a.yml"},{"type":"ansible","playbook_file":"b.yml"},{"type":"shell","inline":["yum install -y openssl=1.1.1 && apt-get install -y openssl=3.0.13"]}],"post-processors":["manifest","manifest"]}`,
		"playbooks/same-line.yml": `[{"hosts":"all","tasks":[{"yum":{"name":"openssl=1.1.1"}},{"apt":{"name":"openssl=3.0.13"}}]}]`,
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}

	seenIDs := map[string]string{}
	opensslManagers := map[string]map[string]bool{}
	for _, ent := range snapshot.ContentEntities {
		if prev, dup := seenIDs[ent.EntityID]; dup {
			t.Fatalf("duplicate EntityID %q on %s (prev=%s, curr=%s)", ent.EntityID, ent.RelativePath, prev, ent.EntityName)
		}
		seenIDs[ent.EntityID] = ent.RelativePath + ":" + ent.EntityName
		if ent.EntityName == "openssl" {
			if opensslManagers[ent.RelativePath] == nil {
				opensslManagers[ent.RelativePath] = map[string]bool{}
			}
			mgr, _ := ent.Metadata["package_manager"].(string)
			opensslManagers[ent.RelativePath][mgr] = true
		}
	}
	for _, path := range []string{"packer/compact.pkr.json", "playbooks/same-line.yml"} {
		if !opensslManagers[path]["rpm"] || !opensslManagers[path]["deb"] {
			t.Fatalf("%s missing distinct rpm/deb openssl entities in %#v", path, opensslManagers[path])
		}
	}
}

func TestEndToEndShellInjectionAndSAMThroughSnapshot(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"roles/sec/tasks/main.yml": `- name: Adversarial shell
  ansible.builtin.shell: |
    yum install -y openssl=3.0.13 # auth=SEED_E2E_AUTH
    apt-get install -y jq # token: SEED_E2E_TOKEN
    yum install -y {{ lookup('hashicorp_vault', 'secret/data/pkg', pwd='SEED_E2E_J2') }}
`,
		"packer/sec.pkr.hcl": `build {
  provisioner "shell" {
    inline = [
      "apk add curl # pwd=SEED_E2E_PKR_PWD",
      "apt-get install -y $${var.pkg_override != \"\" ? var.pkg_override : \"SEED_E2E_PKR_INTERP\"}"
    ]
  }
}`,
		"roles/infra/files/sam.yaml": "Transform: AWS::Serverless-2016-10-31\nResources:\n  ApiFn:\n    Type: AWS::Serverless::Function\n",
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}

	samParsedAsCFN := false
	for _, payload := range snapshot.FileData {
		p, _ := payload["path"].(string)
		if strings.HasSuffix(p, "roles/infra/files/sam.yaml") {
			if cfnRes, _ := payload["cloudformation_resources"].([]map[string]any); len(cfnRes) == 1 {
				samParsedAsCFN = true
			}
			if vars, _ := payload["variables"].([]map[string]any); len(vars) > 0 {
				t.Fatalf("SAM file leaked into Ansible variables: %#v", vars)
			}
		}
	}
	if !samParsedAsCFN {
		t.Fatal("roles/infra/files/sam.yaml did not parse into cloudformation_resources")
	}

	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-sec", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)
	deps := correlation.ExtractPackageManifestDependencies(allEnvelopes)
	for _, dep := range deps {
		if dep.DependencyName != "openssl" && dep.DependencyName != "jq" && dep.DependencyName != "curl" {
			t.Fatalf("unexpected junk dependency in ExtractPackageManifestDependencies: %+v", dep)
		}
	}
	for _, env := range allEnvelopes {
		if env.FactKind != "content_entity" {
			continue
		}
		raw, _ := json.Marshal(env.Payload)
		for _, seed := range []string{"SEED_E2E_AUTH", "SEED_E2E_TOKEN", "SEED_E2E_J2", "SEED_E2E_PKR_PWD", "SEED_E2E_PKR_INTERP"} {
			if strings.Contains(string(raw), seed) {
				t.Fatalf("content_entity leaked %q: %s", seed, string(raw))
			}
		}
	}
}
