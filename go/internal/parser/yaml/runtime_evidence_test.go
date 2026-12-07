// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	"github.com/eshu-hq/eshu/go/internal/parser/yaml/ansible"
)

func TestHelmChartKubeVersionEvidence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "Chart.yaml")
	if err := os.WriteFile(file, []byte("apiVersion: v2\nname: example\nkubeVersion: '>= 1.27.0'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(file, false, shared.Options{})
	if err != nil {
		t.Fatal(err)
	}
	evidence, ok := payload["iac_runtime_evidence"].(shared.RuntimeEvidence)
	if !ok || len(evidence.Values) != 1 || evidence.Values[0].SourceKind != "helm_chart_kube_version" || evidence.Values[0].Line != 3 {
		t.Fatalf("runtime evidence = %#v", payload["iac_runtime_evidence"])
	}
}

func TestStackResolverEvidence(t *testing.T) {
	tests := []struct {
		name         string
		filename     string
		body         string
		want         []shared.RuntimeValue
		wantRejected int
		wantState    string
		wantKey      bool
		wantErr      bool
	}{
		{"resolver", "stack.yaml", "packages:\n  - .\nresolver: lts-22.43\nextra-deps: []\n", []shared.RuntimeValue{{SourceKind: "stack_yaml_resolver", Runtime: "haskell", Value: "lts-22.43", Line: 3}}, 0, "parsed_values", true, false},
		{"absent", "stack.yaml", "packages:\n  - .\n", nil, 0, "parsed_empty", true, false},
		{"empty", "stack.yaml", "", nil, 0, "parsed_empty", true, false},
		{"malformed", "stack.yaml", "resolver: [unclosed\n", nil, 0, "", false, true},
		{"mapping", "stack.yaml", "resolver:\n  snapshot: custom\n", nil, 1, "parsed_empty", true, false},
		{"nested", "stack.yaml", "packages:\n  - resolver: lts-22.43\n", nil, 0, "parsed_empty", true, false},
		{"credential", "stack.yaml", "resolver: https://user:password@example.com/lts\n", nil, 1, "parsed_empty", true, false},
		{"lock", "stack.yaml.lock", "resolver: lts-22.43\n", nil, 0, "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), tc.filename)
			if err := os.WriteFile(file, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			payload, err := Parse(file, false, shared.Options{})
			if tc.wantErr {
				if err == nil {
					t.Fatal("Parse() succeeded, want decode error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			evidence, ok := payload["haskell_runtime_evidence"].(shared.RuntimeEvidence)
			if ok != tc.wantKey {
				t.Fatalf("haskell_runtime_evidence present = %v, want %v", ok, tc.wantKey)
			}
			if !tc.wantKey {
				return
			}
			if len(evidence.Values) != len(tc.want) || evidence.Rejected != tc.wantRejected || evidence.State != tc.wantState || evidence.Digest != shared.RuntimeDigest([]byte(tc.body)) {
				t.Fatalf("evidence = %+v", evidence)
			}
			for i, want := range tc.want {
				if evidence.Values[i] != want {
					t.Fatalf("value = %+v, want %+v", evidence.Values[i], want)
				}
			}
		})
	}
}

func TestStackYamlCloudFormationFallsThrough(t *testing.T) {
	body := "AWSTemplateFormatVersion: '2010-09-09'\nResources:\n  Logs:\n    Type: AWS::S3::Bucket\n"
	file := filepath.Join(t.TempDir(), "stack.yaml")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(file, false, shared.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["haskell_runtime_evidence"]; ok {
		t.Fatal("CloudFormation stack.yaml claimed as Stack evidence")
	}
	resources := payload["cloudformation_resources"].([]map[string]any)
	if len(resources) != 1 || resources[0]["name"] != "Logs" {
		t.Fatalf("cloudformation_resources = %+v", resources)
	}
}

func TestHelmChartIgnoresNestedKubeVersion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "Chart.yaml")
	if err := os.WriteFile(file, []byte("apiVersion: v2\nname: example\nannotations:\n  kubeVersion: '1.27.0'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(file, false, shared.Options{})
	if err != nil {
		t.Fatal(err)
	}
	evidence := payload["iac_runtime_evidence"].(shared.RuntimeEvidence)
	if len(evidence.Values) != 0 {
		t.Fatalf("nested value emitted %+v", evidence.Values)
	}
}

func TestSAMInsideRolesDirParsesAsCloudFormationNotAnsible(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	samDir := filepath.Join(dir, "roles", "infra", "files")
	if err := os.MkdirAll(samDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(samDir, "sam.yaml")
	body := "Transform: AWS::Serverless-2016-10-31\nResources:\n  ApiFn:\n    Type: AWS::Serverless::Function\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(file, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	cfnRes, _ := payload["cloudformation_resources"].([]map[string]any)
	if len(cfnRes) != 1 || cfnRes[0]["name"] != "ApiFn" {
		t.Fatalf("cloudformation_resources = %#v, want ApiFn", payload["cloudformation_resources"])
	}
	if vars, _ := payload["variables"].([]map[string]any); len(vars) != 0 {
		t.Fatalf("SAM template leaked into Ansible variables: %#v", vars)
	}
}

func TestKustomizeOverlayWithoutKindInsideRolesDirPreservesOverlay(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	filesDir := filepath.Join(dir, "roles", "infra", "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filesDir, "overlay.yaml")
	body := "apiVersion: kustomize.config.k8s.io/v1beta1\nresources:\n  - ../../base\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(file, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	overlays, _ := payload["kustomize_overlays"].([]map[string]any)
	if len(overlays) != 1 {
		t.Fatalf("kustomize_overlays = %#v, want 1 overlay row", payload["kustomize_overlays"])
	}
	if _, ok := payload["iac_runtime_evidence"].(shared.RuntimeEvidence); !ok {
		t.Fatalf("iac_runtime_evidence = %T, want shared.RuntimeEvidence", payload["iac_runtime_evidence"])
	}
	if vars, _ := payload["variables"].([]map[string]any); len(vars) != 0 {
		t.Fatalf("Kustomize overlay leaked into Ansible variables: %#v", vars)
	}
}

func TestParseKubernetesManifestProducesZeroAnsibleArtifacts(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "k8s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "deploy.yaml")
	source := buildRepresentativeKubernetesManifest(16)
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(path, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	resources, _ := payload["k8s_resources"].([]map[string]any)
	if len(resources) != 16 {
		t.Fatalf("k8s_resources = %d, want 16", len(resources))
	}
	if vars, _ := payload["variables"].([]map[string]any); len(vars) != 0 {
		t.Fatalf("variables = %#v, want empty", vars)
	}
	if _, present := payload["iac_runtime_evidence"]; present {
		t.Fatalf("unexpected iac_runtime_evidence on Kubernetes manifest: %#v", payload["iac_runtime_evidence"])
	}
}

func TestParseAnsibleParityAcrossValidUnquotedJinjaShellVaultAndMalformed(t *testing.T) {
	t.Parallel()

	t.Run("valid playbook matches ansible.Extract", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "playbooks")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "deploy.yml")
		body := `---
- hosts: app_servers
  vars:
    tomcat_version: "9.0.85"
    env_token: "{{ lookup('env', 'APP_SIGNING_TOKEN') }}"
    inline_secret: !vault |
      $ANSIBLE_VAULT;1.1;AES256
      313233343536SEEDHEXVALUE
  tasks:
    - name: Install Java
      apt:
        name: openjdk-17-jdk
        state: present
`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		want := ansible.Extract(path, []byte(body))
		gotEv, ok := payload["iac_runtime_evidence"].(shared.RuntimeEvidence)
		if !ok {
			t.Fatalf("iac_runtime_evidence missing or wrong type: %T", payload["iac_runtime_evidence"])
		}
		if len(gotEv.Values) != len(want.RuntimeEvidence.Values) {
			t.Fatalf("runtime values got=%+v want=%+v", gotEv.Values, want.RuntimeEvidence.Values)
		}
		gotVars, _ := payload["variables"].([]map[string]any)
		if len(gotVars) != len(want.Variables) {
			t.Fatalf("variables len got=%d want=%d (%#v)", len(gotVars), len(want.Variables), gotVars)
		}
		raw, _ := json.Marshal(payload)
		if strings.Contains(string(raw), "SEEDHEXVALUE") {
			t.Fatalf("vault ciphertext leaked in payload: %s", raw)
		}
	})

	t.Run("unquoted Jinja playbook preserves lookup extraction", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "playbooks")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "unquoted.yml")
		body := "---\n{% if enable_app %}\n- hosts: web\n  vars:\n    db_pass: {{ lookup('env', 'DB_PASS') }}\n    jdk_version: \"21.0.2\"\n{% endif %}\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		vars, _ := payload["variables"].([]map[string]any)
		found := false
		for _, row := range vars {
			if row["name"] == "secret_reference:env:DB_PASS" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing secret_reference:env:DB_PASS in %#v", vars)
		}
	})

	t.Run("shell block with Jinja and tab heredoc is not corrupted by SanitizeTemplating", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "roles", "app", "tasks")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "main.yml")
		body := "---\n- hosts: web\n  tasks:\n    - name: Shell task\n      ansible.builtin.shell: |\n        {% if install_extra %}\n        apt-get install -y jq\n        {% endif %}\n        cat <<-EOF\n        \tapk add fake_heredoc_tab SEED_HEREDOC_TAB\n        \tEOF\n        yum install -y curl=7.88.1\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		gotDeps := map[string]bool{}
		for _, row := range payload["variables"].([]map[string]any) {
			if row["config_kind"] == "dependency" {
				gotDeps[row["name"].(string)] = true
			}
		}
		if !gotDeps["jq"] || !gotDeps["curl"] || gotDeps["fake_heredoc_tab"] {
			t.Fatalf("dependencies = %#v, want jq and curl without fake_heredoc_tab", gotDeps)
		}
		raw, _ := json.Marshal(payload)
		if strings.Contains(string(raw), "SEED_HEREDOC_TAB") {
			t.Fatalf("heredoc secret leaked: %s", raw)
		}
	})

	t.Run("whole-file vault short-circuits without YAML decode", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "group_vars")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "prod.yml")
		body := "$ANSIBLE_VAULT;1.1;AES256\n313233343536SEEDWHOLEFILEHEX\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		vars := payload["variables"].([]map[string]any)
		if len(vars) != 1 || vars[0]["provider"] != "ansible_vault" {
			t.Fatalf("variables = %#v, want single ansible_vault row", vars)
		}
		raw, _ := json.Marshal(payload)
		if strings.Contains(string(raw), "SEEDWHOLEFILEHEX") {
			t.Fatalf("whole-file vault ciphertext leaked: %s", raw)
		}
	})

	t.Run("malformed YAML at Ansible path yields unavailable evidence", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "roles", "app", "tasks")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "broken.yml")
		if err := os.WriteFile(path, []byte("tasks: [unclosed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v, want nil with unavailable evidence", err)
		}
		ev, ok := payload["iac_runtime_evidence"].(shared.RuntimeEvidence)
		if !ok || ev.State != "unavailable" {
			t.Fatalf("iac_runtime_evidence = %+v, want State=unavailable", ev)
		}
	})

	t.Run("templated non-Ansible Kubernetes manifest still sanitizes and parses", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "k8s")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "templated.yaml")
		body := "{% if enabled %}\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n\tname: web\nspec:\n\treplicas: {{ .Values.replicas }}\n{% endif %}\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(path, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		resources := payload["k8s_resources"].([]map[string]any)
		if len(resources) != 1 || resources[0]["name"] != "web" {
			t.Fatalf("k8s_resources = %#v, want single Deployment web", resources)
		}
	})
}

func TestParseKubernetesManifestWithTabsProducesZeroAnsibleArtifacts(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "k8s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "deploy-tabs.yaml")
	source := buildRepresentativeKubernetesManifestWithTabs(16)
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := Parse(path, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	resources, _ := payload["k8s_resources"].([]map[string]any)
	if len(resources) != 16 {
		t.Fatalf("k8s_resources = %d, want 16", len(resources))
	}
	if vars, _ := payload["variables"].([]map[string]any); len(vars) != 0 {
		t.Fatalf("variables = %#v, want empty", vars)
	}
	if _, present := payload["iac_runtime_evidence"]; present {
		t.Fatalf("unexpected iac_runtime_evidence on tab-bearing Kubernetes manifest: %#v", payload["iac_runtime_evidence"])
	}
}

func TestDecodeYAMLDocumentsTabAndTemplatingBehavior(t *testing.T) {
	t.Parallel()

	t.Run("valid tab-bearing ConfigMap preserves literal tab without sanitize re-decode", func(t *testing.T) {
		t.Parallel()
		source := []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: routes\ndata:\n  routes.tsv: \"service\tport\"\n")
		docs, _, _, handled, err := decodeYAMLDocuments(yamlBasePayload("k8s/configmap.yaml", false), "k8s/configmap.yaml", source, source, Options{})
		if err != nil {
			t.Fatalf("decodeYAMLDocuments() error = %v", err)
		}
		if handled {
			t.Fatal("decodeYAMLDocuments() handled = true, want false")
		}
		if len(docs) != 1 {
			t.Fatalf("len(docs) = %d, want 1", len(docs))
		}
		data := docs[0].(map[string]any)["data"].(map[string]any)
		if got, want := data["routes.tsv"], "service\tport"; got != want {
			t.Fatalf("data[routes.tsv] = %q, want %q (tab should not trigger SanitizeTemplating re-decode)", got, want)
		}
	})

	t.Run("valid manifest with quoted template string and literal tab skips sanitize re-decode", func(t *testing.T) {
		t.Parallel()
		source := []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-template\n  annotations:\n    template: \"{{ .Values.name }}\"\ndata:\n  routes.tsv: \"service\tport\"\n")
		docs, _, _, handled, err := decodeYAMLDocuments(yamlBasePayload("k8s/configmap.yaml", false), "k8s/configmap.yaml", source, source, Options{})
		if err != nil {
			t.Fatalf("decodeYAMLDocuments() error = %v", err)
		}
		if handled {
			t.Fatal("decodeYAMLDocuments() handled = true, want false")
		}
		data := docs[0].(map[string]any)["data"].(map[string]any)
		if got, want := data["routes.tsv"], "service\tport"; got != want {
			t.Fatalf("data[routes.tsv] = %q, want %q (quoted template + tab should not trigger re-decode)", got, want)
		}
	})

	t.Run("excluded path with valid literal tab preserves tab without sanitize re-decode", func(t *testing.T) {
		t.Parallel()
		source := []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\ncommonAnnotations:\n  note: \"team\tplatform\"\nresources:\n  - deploy.yaml\n")
		docs, _, _, handled, err := decodeYAMLDocuments(yamlBasePayload("k8s/kustomization.yaml", false), "k8s/kustomization.yaml", source, source, Options{})
		if err != nil {
			t.Fatalf("decodeYAMLDocuments() error = %v", err)
		}
		if handled {
			t.Fatal("decodeYAMLDocuments() handled = true, want false")
		}
		ann := docs[0].(map[string]any)["commonAnnotations"].(map[string]any)
		if got, want := ann["note"], "team\tplatform"; got != want {
			t.Fatalf("commonAnnotations[note] = %q, want %q", got, want)
		}
	})

	t.Run("illegal tab indentation falls back to SanitizeTemplating on non-Ansible and excluded paths", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "k8s")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		deployPath := filepath.Join(dir, "tab-indented.yaml")
		deployBody := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n\tname: tab-web\n"
		if err := os.WriteFile(deployPath, []byte(deployBody), 0o600); err != nil {
			t.Fatal(err)
		}
		payload, err := Parse(deployPath, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse(tab-indented.yaml) error = %v", err)
		}
		resources := payload["k8s_resources"].([]map[string]any)
		if len(resources) != 1 || resources[0]["name"] != "tab-web" {
			t.Fatalf("k8s_resources = %#v, want single Deployment tab-web", resources)
		}

		kustPath := filepath.Join(dir, "kustomization.yaml")
		kustBody := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n\t- deploy.yaml\n"
		if err := os.WriteFile(kustPath, []byte(kustBody), 0o600); err != nil {
			t.Fatal(err)
		}
		kustPayload, err := Parse(kustPath, false, shared.Options{})
		if err != nil {
			t.Fatalf("Parse(kustomization.yaml) error = %v", err)
		}
		overlays := kustPayload["kustomize_overlays"].([]map[string]any)
		if len(overlays) != 1 {
			t.Fatalf("kustomize_overlays = %#v, want 1 overlay", overlays)
		}
	})

	t.Run("unquoted Go-template value in non-Ansible manifest still sanitizes to placeholder", func(t *testing.T) {
		t.Parallel()
		source := []byte("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  replicas: {{ .Values.replicas }}\n")
		docs, _, _, handled, err := decodeYAMLDocuments(yamlBasePayload("k8s/deploy.yaml", false), "k8s/deploy.yaml", source, source, Options{})
		if err != nil {
			t.Fatalf("decodeYAMLDocuments() error = %v", err)
		}
		if handled {
			t.Fatal("decodeYAMLDocuments() handled = true, want false")
		}
		spec := docs[0].(map[string]any)["spec"].(map[string]any)
		if got, want := spec["replicas"], "__ESHU_JINJA_EXPR__"; got != want {
			t.Fatalf("spec[replicas] = %#v, want %q", got, want)
		}
	})
}
