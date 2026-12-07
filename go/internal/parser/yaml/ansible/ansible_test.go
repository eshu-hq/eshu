// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractAnsiblePlaybookRuntimeDepsAndSecrets(t *testing.T) {
	t.Parallel()

	source := `---
- name: Deploy JVM app server
  hosts: app_servers
  vars:
    tomcat_version: "9.0.85"
    corretto_version: "17.0.10"
    db_password: "SEED_LITERAL_ANSIBLE_PASSWORD_999"
    vault_db_pass: "{{ lookup('community.hashi_vault.hashi_vault', 'secret=secret/data/prod/db:password token=SEED_VAULT_TOKEN_999') }}"
    ssm_api_key: "{{ lookup('amazon.aws.aws_ssm', '/prod/app/api_key', region='us-east-1') }}"
    env_token: "{{ lookup('env', 'APP_SIGNING_TOKEN') }}"
    inline_vault_secret: !vault |
      $ANSIBLE_VAULT;1.1;AES256
      31323334353637383930616263646566SEEDHEX999
  tasks:
    - name: Download Tomcat archive
      ansible.builtin.get_url:
        url: "https://archive.apache.org/dist/tomcat/tomcat-9/v{{ tomcat_version }}/bin/apache-tomcat-{{ tomcat_version }}.tar.gz"
        dest: /opt/tomcat.tar.gz
    - name: Install Corretto RPM
      ansible.builtin.yum:
        name:
          - java-11-amazon-corretto
          - openssl=3.0.13
        state: present
    - name: Install apt runtime
      apt:
        name: openjdk-17-jdk
        state: present
`

	res := Extract("playbooks/deploy.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}

	// Verify runtime evidence extracted with distributions and exact lines.
	type wantRT struct {
		runtime string
		version string
		dist    string
	}
	wantRuntimes := []wantRT{
		{runtime: "tomcat", version: "9.0.85", dist: ""},
		{runtime: "java", version: "17.0.10", dist: "corretto"},
		{runtime: "java", version: "11", dist: "corretto"},
		{runtime: "java", version: "17", dist: "openjdk"},
	}
	for _, want := range wantRuntimes {
		found := false
		for _, got := range res.RuntimeEvidence.Values {
			if got.Runtime == want.runtime && got.Value == want.version && got.Distribution == want.dist && got.Line >= 1 {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing runtime evidence %+v in %+v", want, res.RuntimeEvidence.Values)
		}
	}

	// Verify standardized secret_reference rows.
	secretByName := map[string]map[string]any{}
	depByName := map[string]map[string]any{}
	for _, row := range res.Variables {
		if row["source_cache_withheld"] != true {
			t.Errorf("row %v missing source_cache_withheld=true", row["name"])
		}
		switch row["config_kind"] {
		case "secret_reference":
			secretByName[row["name"].(string)] = row
		case "dependency":
			depByName[row["name"].(string)] = row
		}
	}

	wantSecrets := map[string]struct {
		provider string
		keyName  string
		refPath  string
	}{
		"secret_reference:vault:password":                    {provider: "vault", keyName: "password", refPath: "secret/data/prod/db"},
		"secret_reference:ssm:api_key":                       {provider: "ssm", keyName: "api_key", refPath: "/prod/app/api_key"},
		"secret_reference:env:APP_SIGNING_TOKEN":             {provider: "env", keyName: "APP_SIGNING_TOKEN", refPath: "env:APP_SIGNING_TOKEN"},
		"secret_reference:ansible_vault:inline_vault_secret": {provider: "ansible_vault", keyName: "inline_vault_secret", refPath: "vars.inline_vault_secret"},
	}
	for name, want := range wantSecrets {
		row, ok := secretByName[name]
		if !ok {
			t.Fatalf("missing secret_reference row %q in %#v", name, secretByName)
		}
		if row["provider"] != want.provider || row["key_name"] != want.keyName || row["ref_path"] != want.refPath {
			t.Errorf("secret row %q = %#v, want %+v", name, row, want)
		}
		if row["source_format"] != "ansible_yaml" {
			t.Errorf("secret row %q source_format = %#v, want ansible_yaml", name, row["source_format"])
		}
		if line, ok := row["line_number"].(int); !ok || line < 1 {
			t.Errorf("secret row %q line_number = %#v, want >= 1", name, row["line_number"])
		}
	}

	// Verify dependency rows.
	for _, wantDep := range []string{"apache-tomcat", "amazon-corretto", "java-11-amazon-corretto", "openssl", "openjdk-17-jdk"} {
		if _, ok := depByName[wantDep]; !ok {
			t.Errorf("missing dependency row %q in %#v", wantDep, depByName)
		}
	}

	// Mandatory negative secrets check: ZERO seeded literals or ciphertext hex anywhere.
	rawOut, _ := json.Marshal(res)
	outStr := string(rawOut)
	for _, forbidden := range []string{
		"SEED_LITERAL_ANSIBLE_PASSWORD_999",
		"SEED_VAULT_TOKEN_999",
		"31323334353637383930616263646566SEEDHEX999",
		"SEEDHEX999",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("extracted Ansible output leaked forbidden secret %q: %s", forbidden, outStr)
		}
	}
}

func TestExtractWholeFileAnsibleVault(t *testing.T) {
	t.Parallel()

	ciphertext := "$ANSIBLE_VAULT;1.1;AES256\n3631323334353637383930SEEDVAULTCIPHERHEX\n"
	res := Extract("group_vars/prod.yml", []byte(ciphertext))
	if !res.Handled {
		t.Fatal("whole-file vault Handled = false, want true")
	}
	if len(res.Variables) != 1 {
		t.Fatalf("len(Variables) = %d, want 1", len(res.Variables))
	}
	row := res.Variables[0]
	if row["config_kind"] != "secret_reference" || row["provider"] != "ansible_vault" || row["source_cache_withheld"] != true {
		t.Fatalf("unexpected whole-file vault row: %#v", row)
	}
	rawOut, _ := json.Marshal(res)
	if strings.Contains(string(rawOut), "SEEDVAULTCIPHERHEX") {
		t.Fatalf("whole-file vault leaked ciphertext: %s", string(rawOut))
	}
}

func TestExtractRoleTasksDefaultsGroupVarsHostVarsInventories(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		path        string
		source      string
		wantRuntime string
		wantVersion string
		wantSecret  string
	}{
		{
			name: "roles tasks unarchive",
			path: "roles/tomcat/tasks/main.yml",
			source: `- name: Extract Tomcat
  ansible.builtin.unarchive:
    src: https://downloads.apache.org/tomcat/tomcat-10/v10.1.19/bin/apache-tomcat-10.1.19.tar.gz
    dest: /opt
`,
			wantRuntime: "tomcat",
			wantVersion: "10.1.19",
		},
		{
			name: "roles defaults",
			path: "roles/java/defaults/main.yml",
			source: `jdk_version: "21.0.2"
api_secret: "SEED_DEFAULT_SECRET"
`,
			wantRuntime: "java",
			wantVersion: "21.0.2",
		},
		{
			name: "host_vars with lookup",
			path: "host_vars/web01.yml",
			source: `tomcat_version: "9.0.88"
keystore_pass: "{{ lookup('hashicorp_vault', 'secret/data/web/tls:keystore_pass') }}"
`,
			wantRuntime: "tomcat",
			wantVersion: "9.0.88",
			wantSecret:  "secret_reference:vault:keystore_pass",
		},
		{
			name: "inventories yaml",
			path: "inventories/prod.yml",
			source: `all:
  vars:
    corretto_version: "17.0.11"
    db_pass: "{{ lookup('aws_ssm', '/prod/db/pass') }}"
`,
			wantRuntime: "java",
			wantVersion: "17.0.11",
			wantSecret:  "secret_reference:ssm:pass",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Extract(tc.path, []byte(tc.source))
			if !res.Handled {
				t.Fatalf("Extract(%q) Handled = false, want true", tc.path)
			}
			foundRT := false
			for _, v := range res.RuntimeEvidence.Values {
				if v.Runtime == tc.wantRuntime && v.Value == tc.wantVersion {
					foundRT = true
				}
			}
			if !foundRT {
				t.Errorf("Extract(%q) missing runtime %s=%s in %+v", tc.path, tc.wantRuntime, tc.wantVersion, res.RuntimeEvidence.Values)
			}
			if tc.wantSecret != "" {
				foundSec := false
				for _, row := range res.Variables {
					if row["name"] == tc.wantSecret && row["config_kind"] == "secret_reference" {
						foundSec = true
					}
				}
				if !foundSec {
					t.Errorf("Extract(%q) missing secret %q in %#v", tc.path, tc.wantSecret, res.Variables)
				}
			}
			rawOut, _ := json.Marshal(res)
			if strings.Contains(string(rawOut), "SEED_DEFAULT_SECRET") {
				t.Fatalf("leaked literal secret: %s", string(rawOut))
			}
		})
	}
}

func TestExtractDoesNotHijackNonAnsibleYAML(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path   string
		source string
	}{
		{
			path:   "deploy/deployment.yaml",
			source: "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n",
		},
		{
			path:   "charts/app/Chart.yaml",
			source: "apiVersion: v2\nname: app\nversion: 1.0.0\n",
		},
		{
			path:   "infra/stack.yaml",
			source: "AWSTemplateFormatVersion: '2010-09-09'\nResources:\n  Bucket:\n    Type: AWS::S3::Bucket\n",
		},
		{
			path:   "overlays/prod/kustomization.yaml",
			source: "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - base\n",
		},
		{
			path:   ".github/workflows/ci.yml",
			source: "on: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n",
		},
	}

	for _, tc := range cases {
		res := Extract(tc.path, []byte(tc.source))
		if res.Handled {
			t.Errorf("Extract(%q) Handled = true, want false", tc.path)
		}
	}
}
