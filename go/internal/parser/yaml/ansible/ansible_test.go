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
		{
			path:   "roles/infra/files/sam.yaml",
			source: "Transform: AWS::Serverless-2016-10-31\nResources:\n  ApiFn:\n    Type: AWS::Serverless::Function\n",
		},
		{
			path:   "compose.yaml",
			source: "services:\n  api:\n    image: nginx:1.25\n",
		},
		{
			path:   "roles/app/files/compose.yml",
			source: "services:\n  web:\n    build: .\n",
		},
		{
			path:   "roles/app/files/kustomize-no-apiversion.yml",
			source: "kind: Kustomization\nresources:\n  - base\n",
		},
	}

	for _, tc := range cases {
		res := Extract(tc.path, []byte(tc.source))
		if res.Handled {
			t.Errorf("Extract(%q) Handled = true, want false", tc.path)
		}
	}
}

func TestAnsibleLookupUnquotedFirstArgNeverLeaksSecrets(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  vars:
    vault_secret: "{{ lookup('community.hashi_vault.hashi_vault', vault_path_var, token='SEED_LOOKUP_VAULT_TOKEN') }}"
    ssm_secret: "{{ lookup('amazon.aws.aws_ssm', ssm_param_var, aws_secret_key='SEED_LOOKUP_SSM_KEY') }}"
    aws_secret: "{{ lookup('amazon.aws.aws_secret', secret_id_var, aws_secret_key='SEED_LOOKUP_AWS_SECRET') }}"
    env_secret: "{{ lookup('env', env_key_var, default='SEED_LOOKUP_ENV_DEFAULT') }}"
    kwarg_first: "{{ query('community.hashi_vault.hashi_vault', token='SEED_KWARG_FIRST_TOKEN', secret='secret/data/app/db') }}"
    valid_with_token: "{{ lookup('community.hashi_vault.hashi_vault', 'secret=secret/data/prod/db:password', token='SEED_VALID_EXTRA_TOKEN') }}"
`
	res := Extract("playbooks/lookup.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}
	var secretNames []string
	for _, row := range res.Variables {
		if row["config_kind"] == "secret_reference" {
			secretNames = append(secretNames, row["name"].(string))
		}
	}
	if len(secretNames) != 1 || secretNames[0] != "secret_reference:vault:password" {
		t.Fatalf("secret_reference names = %#v, want ONLY [secret_reference:vault:password]", secretNames)
	}
	rawOut, _ := json.Marshal(res)
	outStr := string(rawOut)
	for _, forbidden := range []string{
		"SEED_LOOKUP_VAULT_TOKEN",
		"SEED_LOOKUP_SSM_KEY",
		"SEED_LOOKUP_AWS_SECRET",
		"SEED_LOOKUP_ENV_DEFAULT",
		"SEED_KWARG_FIRST_TOKEN",
		"SEED_VALID_EXTRA_TOKEN",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("lookup extraction leaked %q: %s", forbidden, outStr)
		}
	}
}

func TestAnsibleShellCommentAndTemplateInjectionNeverLeaksSecretsOrJunk(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  tasks:
    - name: Install packages with adversarial shell comments and templates
      ansible.builtin.shell: |
        yum install -y openssl=3.0.13 # auth=SEED_SHELL_AUTH
        apt-get install -y jq # token: SEED_SHELL_TOKEN
        apk add curl # pwd=SEED_SHELL_PWD
        yum install -y {{ lookup('hashicorp_vault', 'secret/data/pkg', pwd='SEED_SHELL_JINJA_PWD') }}
        apt-get install -y ${var.pkg_override != "" ? var.pkg_override : "SEED_SHELL_INTERP"}
        yum install -y $(echo SEED_SHELL_SUBSHELL)
        apk add ` + "`echo SEED_SHELL_BACKTICK`" + `
`
	res := Extract("roles/app/tasks/main.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}
	gotDeps := map[string]bool{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			gotDeps[row["name"].(string)] = true
		}
	}
	if len(gotDeps) != 3 || !gotDeps["openssl"] || !gotDeps["jq"] || !gotDeps["curl"] {
		t.Fatalf("dependencies = %#v, want ONLY openssl, jq, curl", gotDeps)
	}
	rawOut, _ := json.Marshal(res)
	outStr := string(rawOut)
	for _, forbidden := range []string{
		"SEED_SHELL_AUTH",
		"SEED_SHELL_TOKEN",
		"SEED_SHELL_PWD",
		"SEED_SHELL_JINJA_PWD",
		"SEED_SHELL_INTERP",
		"SEED_SHELL_SUBSHELL",
		"SEED_SHELL_BACKTICK",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("shell extraction leaked %q: %s", forbidden, outStr)
		}
	}
}

func TestAnsibleOSLibraryPackagesDoNotEmitInterpreterRuntimes(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  tasks:
    - name: Install OS libraries and real interpreters
      ansible.builtin.apt:
        name:
          - python3-pip=23.0.1
          - python3-requests=2.31.0
          - python3-cryptography=41.0.7
          - ruby-bundler=2.4.19
          - php-pear=1.10.13
          - python3.11=3.11.7
          - ruby3.2=3.2.3
          - php8.2-cli=8.2.15
        state: present
`
	res := Extract("roles/app/tasks/main.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}
	if len(res.RuntimeEvidence.Values) != 3 {
		t.Fatalf("RuntimeEvidence.Values = %+v, want 3 interpreter entries only", res.RuntimeEvidence.Values)
	}
	wantRT := map[string]string{"python": "3.11.7", "ruby": "3.2.3", "php": "8.2.15"}
	for _, v := range res.RuntimeEvidence.Values {
		if wantRT[v.Runtime] != v.Value {
			t.Fatalf("unexpected runtime declaration %+v", v)
		}
		delete(wantRT, v.Runtime)
	}
	if len(wantRT) != 0 {
		t.Fatalf("missing expected interpreter runtimes: %#v", wantRT)
	}
	depNames := map[string]bool{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			depNames[row["name"].(string)] = true
		}
	}
	for _, pkg := range []string{"python3-pip", "python3-requests", "python3-cryptography", "ruby-bundler", "php-pear", "python3.11", "ruby3.2", "php8.2-cli"} {
		if !depNames[pkg] {
			t.Errorf("missing dependency row for %q in %#v", pkg, depNames)
		}
	}
}
