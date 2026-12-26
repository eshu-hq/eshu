// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

func TestAnsibleLookupKeyValueOptionSecretRedaction(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  vars:
    ssm_leak: "{{ lookup('amazon.aws.aws_ssm', '/prod/db/pass aws_secret_key=SEED_SSM_LEAK') }}"
    env_leak: "{{ lookup('env', 'APP_TOKEN default=SEED_ENV_LEAK') }}"
    aws_leak: "{{ lookup('amazon.aws.aws_secret', 'prod/db aws_secret_key=SEED_AWS_LEAK') }}"
    ssm_query_leak: "{{ query('ssm_parameter', '/prod/api/key region=us-east-1 aws_access_key=SEED_SSM_QUERY_LEAK') }}"
    aws_dot_leak: "{{ lookup('aws_secret', 'prod/app:api_key region=us-west-2 aws_secret_key=SEED_AWS_COLON_LEAK') }}"
    rejected_kv_first: "{{ lookup('env', 'default=SEED_KV_ONLY_LEAK') }}"
`
	res := Extract("playbooks/secrets_kv.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}

	gotSecrets := map[string]map[string]any{}
	for _, row := range res.Variables {
		if row["config_kind"] == "secret_reference" {
			gotSecrets[row["name"].(string)] = row
		}
	}

	want := map[string]struct {
		provider string
		keyName  string
		refPath  string
	}{
		"secret_reference:ssm:pass":                   {provider: "ssm", keyName: "pass", refPath: "/prod/db/pass"},
		"secret_reference:env:APP_TOKEN":              {provider: "env", keyName: "APP_TOKEN", refPath: "env:APP_TOKEN"},
		"secret_reference:aws_secretsmanager:db":      {provider: "aws_secretsmanager", keyName: "db", refPath: "prod/db"},
		"secret_reference:ssm:key":                    {provider: "ssm", keyName: "key", refPath: "/prod/api/key"},
		"secret_reference:aws_secretsmanager:api_key": {provider: "aws_secretsmanager", keyName: "api_key", refPath: "prod/app"},
	}
	if len(gotSecrets) != len(want) {
		t.Fatalf("secret_reference count = %d, want %d: %#v", len(gotSecrets), len(want), gotSecrets)
	}
	for name, exp := range want {
		row, ok := gotSecrets[name]
		if !ok {
			t.Fatalf("missing secret_reference %q in %#v", name, gotSecrets)
		}
		if row["provider"] != exp.provider || row["key_name"] != exp.keyName || row["ref_path"] != exp.refPath {
			t.Errorf("secret %q = %#v, want %+v", name, row, exp)
		}
	}

	raw, _ := json.Marshal(res)
	out := string(raw)
	for _, seed := range []string{
		"SEED_SSM_LEAK",
		"SEED_ENV_LEAK",
		"SEED_AWS_LEAK",
		"SEED_SSM_QUERY_LEAK",
		"SEED_AWS_COLON_LEAK",
		"SEED_KV_ONLY_LEAK",
		"aws_secret_key",
		"aws_access_key",
	} {
		if strings.Contains(out, seed) {
			t.Fatalf("lookup extraction leaked %q: %s", seed, out)
		}
	}
}

func TestAnsibleShellSanitizationBypasses(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  tasks:
    - name: Adversarial shell constructs
      ansible.builtin.shell: |
        yum install -y jq {# comment token=SEED_JINJA_COMMENT #}
        {% if install_extra %}
        apt-get install -y ca-certificates
        {% endif %}
        echo $'it\'s ok' # secret=SEED_ANSIC_COMMENT && yum install -y evil_ansic
        $(printf '%s' '\') && yum install -y wget
        yum install -y \
          unzip=6.0 \
          tar=1.34
        cat <<EOF
        yum install -y fake_heredoc_plain SEED_HEREDOC_PLAIN
        EOF
        cat <<'EOF'
        apt-get install -y fake_heredoc_quoted SEED_HEREDOC_QUOTED
        EOF
        cat <<-EOF
        	apk add fake_heredoc_tab SEED_HEREDOC_TAB
        	EOF
        (cd /tmp && yum install -y curl=7.88.1)
        yum install -y git 2>&1
        apt-get install -y gnupg 1>&2
        apk add tzdata 2>/dev/null
        bash -c "yum install -y nano # needed for AKIAIOSFODNN7EXAMPLE my_key=12345"
        sh -c 'apt-get install -y less # token=AKIAIOSFODNN7EXAMPLE secret_val=67890'
`
	res := Extract("roles/app/tasks/shell_bypass.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}

	gotDeps := map[string]string{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			gotDeps[row["name"].(string)] = row["value"].(string)
		}
	}

	wantDeps := map[string]string{
		"jq":              "",
		"ca-certificates": "",
		"wget":            "",
		"unzip":           "6.0",
		"tar":             "1.34",
		"curl":            "7.88.1",
		"git":             "",
		"gnupg":           "",
		"tzdata":          "",
		"nano":            "",
		"less":            "",
	}
	if len(gotDeps) != len(wantDeps) {
		t.Fatalf("dependencies = %#v, want %#v", gotDeps, wantDeps)
	}
	for name, wantVer := range wantDeps {
		gotVer, ok := gotDeps[name]
		if !ok {
			t.Errorf("missing expected dependency %q in %#v", name, gotDeps)
			continue
		}
		if gotVer != wantVer {
			t.Errorf("dependency %q version = %q, want %q", name, gotVer, wantVer)
		}
	}

	raw, _ := json.Marshal(res)
	out := string(raw)
	for _, forbidden := range []string{
		"SEED_JINJA_COMMENT",
		"SEED_ANSIC_COMMENT",
		"evil_ansic",
		"fake_heredoc_plain",
		"SEED_HEREDOC_PLAIN",
		"fake_heredoc_quoted",
		"SEED_HEREDOC_QUOTED",
		"fake_heredoc_tab",
		"SEED_HEREDOC_TAB",
		"needed",
		"AKIAIOSFODNN7EXAMPLE",
		"my_key",
		"12345",
		"secret_val",
		"67890",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("shell extraction leaked forbidden token %q: %s", forbidden, out)
		}
	}
}

func TestAnsibleKustomizeWithoutKindNotClaimed(t *testing.T) {
	t.Parallel()

	source := "apiVersion: kustomize.config.k8s.io/v1beta1\nresources:\n  - ../../base\n"
	res := Extract("roles/infra/files/overlay.yaml", []byte(source))
	if res.Handled {
		t.Fatal("Extract(roles/infra/files/overlay.yaml) Handled = true, want false")
	}
}

func TestAnsibleShellAndCommandTaskArgsAndFreeForm(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  tasks:
    - name: Task args.cmd
      ansible.builtin.shell:
      args:
        cmd: yum install -y curl=7.88.1
        chdir: /tmp
    - name: Task mapping free_form
      ansible.builtin.command:
        free_form: apt-get install -y jq=1.6
    - name: Task args.free_form
      command:
      args:
        free_form: apk add wget
`
	res := Extract("roles/app/tasks/args_shell.yml", []byte(source))
	if !res.Handled {
		t.Fatal("Extract() Handled = false, want true")
	}

	got := map[string]string{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			got[row["name"].(string)] = row["value"].(string)
		}
	}
	want := map[string]string{
		"curl": "7.88.1",
		"jq":   "1.6",
		"wget": "",
	}
	if len(got) != len(want) {
		t.Fatalf("dependencies = %#v, want %#v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("dependency %q version = %q, want %q", k, got[k], v)
		}
	}
}

func TestAnsibleExcludesNodeLockfilesAndYarnrc(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"playbooks/pnpm-lock.yaml",
		"playbooks/pnpm-lock.yml",
		"playbooks/.yarnrc.yml",
	} {
		if IsAnsiblePath(path) {
			t.Errorf("IsAnsiblePath(%q) = true, want false", path)
		}
		if !pathrule.IsExcludedYAMLPath(path) {
			t.Errorf("IsExcludedYAMLPath(%q) = false, want true", path)
		}
		res := Extract(path, []byte("- hosts: all\n  vars:\n    python_version: \"3.11.7\"\n"))
		if res.Handled {
			t.Errorf("Extract(%q).Handled = true, want false", path)
		}
	}
}

func TestAnsibleShellStructuralFixesF1F2F4(t *testing.T) {
	t.Parallel()

	source := `---
- hosts: web
  tasks:
    - name: Nested cmdsubst and comment boundaries
      ansible.builtin.shell: |
        echo "$(grep '"' file)" # secret=SEED_ANS_F1 && yum install -y evil_ans_f1
        (echo ok)# https://archive.apache.org/dist/tomcat/tomcat-9/v9.0.85/bin/apache-tomcat-9.0.85.tar.gz
        bash -c $'yum install -y jq\n# python3=3.11.7\n# AKIAIOSFODNN7EXAMPLE'
        $(case "$OS" in amzn2) echo ok;; *) yum install -y evil_ans_case;; esac) && yum install -y curl
        {#
        yum install -y fake_ans_jinja
        #}
        grep '$(' script.sh && yum install -y wget
        apt-get install -y -t bookworm-backports real_git
`
	res := Extract("playbooks/shell_fixes.yml", []byte(source))
	if !res.Handled {
		t.Fatal("expected playbooks/shell_fixes.yml to be handled")
	}
	deps := map[string]bool{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			deps[row["name"].(string)] = true
		}
	}
	for _, want := range []string{"jq", "curl", "wget", "real_git"} {
		if !deps[want] {
			t.Errorf("missing expected dep %q in %#v", want, deps)
		}
	}
	for _, forbid := range []string{"evil_ans_f1", "evil_ans_case", "fake_ans_jinja", "bookworm-backports"} {
		if deps[forbid] {
			t.Errorf("forbidden dep %q extracted: %#v", forbid, deps)
		}
	}
	raw, _ := json.Marshal(res)
	s := string(raw)
	for _, secret := range []string{"SEED_ANS_F1", "AKIAIOSFODNN7EXAMPLE", "apache-tomcat", "python3"} {
		if strings.Contains(s, secret) {
			t.Fatalf("Ansible Extract leaked forbidden %q: %s", secret, s)
		}
	}
}

func TestExtractFromNodesMatchesExtract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		path        string
		source      string
		wantHandled bool
	}{
		{
			name: "ansible playbook parity",
			path: "playbooks/deploy.yml",
			source: `---
- hosts: app_servers
  vars:
    tomcat_version: "9.0.85"
    env_token: "{{ lookup('env', 'APP_SIGNING_TOKEN') }}"
  tasks:
    - name: Install runtime
      apt:
        name: openjdk-17-jdk
        state: present
`,
			wantHandled: true,
		},
		{
			name:        "kubernetes deployment rejected",
			path:        "k8s/deploy.yaml",
			source:      "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n",
			wantHandled: false,
		},
		{
			name:        "excluded compose path rejected",
			path:        "compose.yaml",
			source:      "- hosts: web\n  tasks:\n    - apt:\n        name: curl\n",
			wantHandled: false,
		},
		{
			name:        "empty ansible vars file handled",
			path:        "roles/app/vars/main.yml",
			source:      "",
			wantHandled: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := Extract(tc.path, []byte(tc.source))
			nodes, ok := decodeRawYAMLNodes(tc.source)
			if !ok {
				t.Fatalf("decodeRawYAMLNodes(%q) failed", tc.name)
			}
			got := ExtractFromNodes(tc.path, []byte(tc.source), nodes)
			if got.Handled != tc.wantHandled || want.Handled != tc.wantHandled {
				t.Fatalf("Handled got=%v want=%v expected=%v", got.Handled, want.Handled, tc.wantHandled)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("ExtractFromNodes mismatch:\n got: %s\nwant: %s", gotJSON, wantJSON)
			}
		})
	}
}

func TestExtractFromJinjaSourceHandlesUnquotedJinjaAndMalformedPaths(t *testing.T) {
	t.Parallel()

	unquoted := `---
{% if deploy_enabled %}
- hosts: web
  vars:
    db_pass: {{ lookup('env', 'DB_PASS') }}
    tomcat_version: "10.1.19"
{% endif %}
`
	res := ExtractFromJinjaSource("playbooks/unquoted.yml", []byte(unquoted), []byte(unquoted))
	if !res.Handled {
		t.Fatal("ExtractFromJinjaSource(unquoted) Handled = false, want true")
	}
	foundSecret := false
	for _, row := range res.Variables {
		if row["name"] == "secret_reference:env:DB_PASS" && row["config_kind"] == "secret_reference" {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatalf("missing secret_reference:env:DB_PASS in %#v", res.Variables)
	}
	if len(res.RuntimeEvidence.Values) != 1 || res.RuntimeEvidence.Values[0].Runtime != "tomcat" || res.RuntimeEvidence.Values[0].Value != "10.1.19" {
		t.Fatalf("RuntimeEvidence.Values = %+v, want tomcat 10.1.19", res.RuntimeEvidence.Values)
	}

	malformed := []byte("foo: [unclosed\n")
	unavailable := ExtractFromJinjaSource("roles/app/tasks/broken.yml", malformed, malformed)
	if !unavailable.Handled || unavailable.RuntimeEvidence.State != "unavailable" {
		t.Fatalf("malformed Ansible path = %+v, want Handled=true State=unavailable", unavailable)
	}

	nonAnsible := ExtractFromJinjaSource("k8s/broken.yaml", malformed, malformed)
	if nonAnsible.Handled {
		t.Fatalf("malformed non-Ansible path Handled = true, want false")
	}

	excluded := ExtractFromJinjaSource("compose.yaml", []byte(unquoted), []byte(unquoted))
	if excluded.Handled {
		t.Fatalf("excluded YAML path Handled = true, want false")
	}
}
