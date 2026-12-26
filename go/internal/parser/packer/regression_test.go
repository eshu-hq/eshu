// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"encoding/json"
	"strings"
	"testing"

	hclv2 "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	packercontract "github.com/eshu-hq/eshu-sdk/parsercontract/packer"
)

func TestPackerShellCommentAndTemplateInjectionNeverLeaksSecretsOrJunk(t *testing.T) {
	t.Parallel()

	hclSrc := `build {
  provisioner "shell" {
    inline = [
      "yum install -y openssl=3.0.13 # auth=SEED_PKR_AUTH",
      "apt-get install -y jq # token: SEED_PKR_TOKEN",
      "apk add curl # pwd=SEED_PKR_PWD",
      "yum install -y {{ lookup('hashicorp_vault', 'secret/data/pkg', pwd='SEED_PKR_J2') }}",
      "apt-get install -y $${var.pkg_override != \"\" ? var.pkg_override : \"SEED_PKR_HCL_ESCAPED\"}",
      "yum install -y $(echo SEED_PKR_SUBSHELL)",
      "apk add ` + "`echo SEED_PKR_BACKTICK`" + `"
    ]
  }
}`
	p := hclparse.NewParser()
	hclFile, diags := p.ParseHCL([]byte(hclSrc), "packer/sec.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	hclRes := ParseHCL("packer/sec.pkr.hcl", hclFile.Body.(*hclsyntax.Body), []byte(hclSrc))
	hclDeps := map[string]bool{}
	for _, row := range hclRes.Variables {
		if row["config_kind"] == "dependency" {
			hclDeps[row["name"].(string)] = true
		}
	}
	if len(hclDeps) != 3 || !hclDeps["openssl"] || !hclDeps["jq"] || !hclDeps["curl"] {
		t.Fatalf("HCL dependencies = %#v, want ONLY openssl, jq, curl", hclDeps)
	}
	rawHCLOut, _ := json.Marshal(hclRes)
	for _, forbidden := range []string{
		"SEED_PKR_AUTH", "SEED_PKR_TOKEN", "SEED_PKR_PWD",
		"SEED_PKR_J2", "SEED_PKR_HCL_ESCAPED", "SEED_PKR_SUBSHELL", "SEED_PKR_BACKTICK",
	} {
		if strings.Contains(string(rawHCLOut), forbidden) {
			t.Fatalf("Packer HCL shell extraction leaked %q: %s", forbidden, string(rawHCLOut))
		}
	}

	jsonSrc := `{
  "builders": [{"type": "amazon-ebs"}],
  "provisioners": [
    {
      "type": "shell",
      "inline": [
        "yum install -y openssl=3.0.13 # auth=SEED_PKR_AUTH",
        "apt-get install -y jq # token: SEED_PKR_TOKEN",
        "apk add curl # pwd=SEED_PKR_PWD",
        "yum install -y {{ lookup('hashicorp_vault', 'secret/data/pkg', pwd='SEED_PKR_J2') }}",
        "apt-get install -y ${var.pkg_override != \"\" ? var.pkg_override : \"SEED_PKR_INTERP\"}",
        "yum install -y $(echo SEED_PKR_SUBSHELL)",
        "apk add ` + "`echo SEED_PKR_BACKTICK`" + `"
      ]
    }
  ]
}`
	var doc map[string]any
	if err := json.Unmarshal([]byte(jsonSrc), &doc); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	res := ParseJSON("packer/sec.pkr.json", doc, []byte(jsonSrc))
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
		"SEED_PKR_AUTH",
		"SEED_PKR_TOKEN",
		"SEED_PKR_PWD",
		"SEED_PKR_J2",
		"SEED_PKR_INTERP",
		"SEED_PKR_SUBSHELL",
		"SEED_PKR_BACKTICK",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("Packer shell extraction leaked %q: %s", forbidden, outStr)
		}
	}
}

func TestPackerOSLibraryPackagesDoNotEmitInterpreterRuntimes(t *testing.T) {
	t.Parallel()

	hclSrc := `build {
  provisioner "shell" {
    inline = [
      "apt-get install -y python3-pip=23.0.1 python3-requests=2.31.0 python3-cryptography=41.0.7 ruby-bundler=2.4.19 php-pear=1.10.13",
      "apt-get install -y python3=3.11.7 ruby=3.2.3 php-cli=8.2.15"
    ]
  }
}`
	p := hclparse.NewParser()
	file, diags := p.ParseHCL([]byte(hclSrc), "packer/libs.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	res := ParseHCL("packer/libs.pkr.hcl", file.Body.(*hclsyntax.Body), []byte(hclSrc))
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
		t.Fatalf("missing interpreter runtimes: %#v", wantRT)
	}
}

func TestPackerSecretTemplateSuppressionAndPositionalHCLArgs(t *testing.T) {
	t.Parallel()

	hclSrc := `variable "secret_path" {
  type = string
}
variable "key_name" {
  type = string
}
locals {
  bad_vault   = vault(var.secret_path, "SEED_SHIFTED_VAULT_ARG1")
  bad_secrets = aws_secretsmanager(var.secret_path, "SEED_SHIFTED_SM_ARG1")
  good_vault  = vault("secret/data/real", var.key_name)
}
source "amazon-ebs" "app" {
  source_ami = ssm("/prod/ami")
  ami_name   = secretsmanager("prod/ami", "name")
}
`
	p := hclparse.NewParser()
	file, diags := p.ParseHCL([]byte(hclSrc), "packer/args.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	hclRes := ParseHCL("packer/args.pkr.hcl", file.Body.(*hclsyntax.Body), []byte(hclSrc))
	var hclSecretNames []string
	for _, row := range hclRes.Variables {
		if row["config_kind"] == "secret_reference" {
			hclSecretNames = append(hclSecretNames, row["name"].(string))
		}
		if row["config_kind"] == "packer_source" {
			if row["source_ami"] != nil || row["ami_name"] != nil {
				t.Fatalf("hclSafeStringAttr did not suppress ssm()/secretsmanager(): %#v", row)
			}
		}
	}
	if len(hclSecretNames) != 3 {
		t.Fatalf("hclSecretNames = %#v, want 3 (good_vault, source_ami ssm, ami_name secretsmanager)", hclSecretNames)
	}
	rawHCL, _ := json.Marshal(hclRes)
	for _, forbidden := range []string{"SEED_SHIFTED_VAULT_ARG1", "SEED_SHIFTED_SM_ARG1"} {
		if strings.Contains(string(rawHCL), forbidden) {
			t.Fatalf("HCL positional arg shifted %q into secret ref: %s", forbidden, string(rawHCL))
		}
	}

	jsonSrc := `{
  "builders": [
    {
      "type": "amazon-ebs",
      "source_ami": "{{vault ` + "`secret/ami`" + ` ` + "`id`" + `}}",
      "ami_name": "{{ ssm ` + "`/prod/ami/name`" + ` }}",
      "region": "{{ secretsmanager ` + "`prod/region`" + ` ` + "`val`" + ` }}"
    }
  ]
}`
	var doc map[string]any
	if err := json.Unmarshal([]byte(jsonSrc), &doc); err != nil {
		t.Fatal(err)
	}
	jsonRes := ParseJSON("packer/suppress.pkr.json", doc, []byte(jsonSrc))
	for _, row := range jsonRes.Variables {
		if row["config_kind"] == "packer_source" {
			if row["source_ami"] != nil || row["ami_name"] != nil || row["region"] != nil {
				t.Fatalf("safeJSONStringField did not suppress secret template: %#v", row)
			}
		}
	}
}

func TestPackerJSONLineCursorAndSameLineDisambiguation(t *testing.T) {
	t.Parallel()

	multiLine := `{
  "builders": [
    {"type": "amazon-ebs", "name": "first"},
    {"type": "amazon-ebs", "name": "second"}
  ],
  "provisioners": [
    {"type": "shell", "inline": ["yum install -y openssl=1.1.1"]},
    {"type": "shell", "inline": ["yum install -y openssl=1.1.1"]}
  ],
  "post-processors": [
    "manifest",
    "manifest"
  ]
}`
	var multiDoc map[string]any
	if err := json.Unmarshal([]byte(multiLine), &multiDoc); err != nil {
		t.Fatal(err)
	}
	multiRes := ParseJSON("packer/multi.pkr.json", multiDoc, []byte(multiLine))
	var sourceLines, ppLines []int
	for _, row := range multiRes.Variables {
		switch row["config_kind"] {
		case "packer_source":
			sourceLines = append(sourceLines, row["line_number"].(int))
		case "packer_post_processor":
			ppLines = append(ppLines, row["line_number"].(int))
		}
	}
	if len(sourceLines) != 2 || sourceLines[0] == sourceLines[1] {
		t.Fatalf("repeated builders collided on line: %#v", sourceLines)
	}
	if len(ppLines) != 2 || ppLines[0] == ppLines[1] {
		t.Fatalf("repeated post-processors collided on line: %#v", ppLines)
	}

	compact := `{"builders":[{"type":"amazon-ebs","name":"dup"},{"type":"amazon-ebs","name":"dup"}],"provisioners":[{"type":"ansible","playbook_file":"a.yml"},{"type":"ansible","playbook_file":"b.yml"}],"post-processors":["manifest","manifest"]}`
	var compactDoc map[string]any
	if err := json.Unmarshal([]byte(compact), &compactDoc); err != nil {
		t.Fatal(err)
	}
	compactRes := ParseJSON("packer/compact.pkr.json", compactDoc, []byte(compact))
	names := map[string]bool{}
	for _, row := range compactRes.Variables {
		n := row["name"].(string)
		if names[n] {
			t.Fatalf("duplicate entity name %q on same line in compact JSON: %#v", n, compactRes.Variables)
		}
		names[n] = true
	}

	sameLinePos := hclv2.Range{Start: hclv2.Pos{Line: 1, Column: 1}}
	syntheticBody := &hclsyntax.Body{
		Blocks: hclsyntax.Blocks{
			{Type: "source", Labels: []string{"amazon-ebs", "dup"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
			{Type: "source", Labels: []string{"amazon-ebs", "dup"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
			{
				Type:      "build",
				TypeRange: sameLinePos,
				Body: &hclsyntax.Body{
					Blocks: hclsyntax.Blocks{
						{Type: "provisioner", Labels: []string{"ansible"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
						{Type: "provisioner", Labels: []string{"ansible"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
						{Type: "post-processor", Labels: []string{"manifest"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
						{Type: "post-processor", Labels: []string{"manifest"}, TypeRange: sameLinePos, Body: &hclsyntax.Body{}},
					},
				},
			},
		},
	}
	hclRes := ParseHCL("packer/single.pkr.hcl", syntheticBody, []byte("source"))
	hclNames := map[string]bool{}
	for _, row := range hclRes.Variables {
		n := row["name"].(string)
		if hclNames[n] {
			t.Fatalf("duplicate entity name %q on same line in HCL AST: %#v", n, hclRes.Variables)
		}
		hclNames[n] = true
	}
	if len(hclNames) != 6 {
		t.Fatalf("expected 6 disambiguated HCL entities, got %d: %#v", len(hclNames), hclNames)
	}
}

func TestPackerIsJSONDocumentRejectsNonPackerPipelineJSON(t *testing.T) {
	t.Parallel()

	nonPackerDoc := map[string]any{
		"builders":     []any{map[string]any{"type": "custom-ci-builder"}},
		"provisioners": []any{map[string]any{"name": "step1"}},
	}
	if packercontract.IsJSONDocument("config/pipeline.json", nonPackerDoc) {
		t.Fatal("IsJSONDocument(config/pipeline.json) = true, want false for non-Packer builders/provisioners")
	}
	legacyPackerDoc := map[string]any{
		"builders":     []any{map[string]any{"type": "amazon-ebs"}},
		"provisioners": []any{map[string]any{"type": "shell", "inline": []any{"echo ok"}}},
	}
	if !packercontract.IsJSONDocument("ami/web-image.json", legacyPackerDoc) {
		t.Fatal("IsJSONDocument(ami/web-image.json) = false, want true for legacy Packer JSON")
	}
}

func TestPackerShellSanitizationBypasses(t *testing.T) {
	t.Parallel()

	shellCommands := []string{
		`yum install -y jq {# comment token=SEED_PKR_JINJA_COMMENT #}`,
		`{% if install_extra %}apt-get install -y ca-certificates{% endif %}`,
		`echo $'it\'s ok' # secret=SEED_PKR_ANSIC_COMMENT && yum install -y evil_ansic`,
		`$(printf '%s' '\') && yum install -y wget`,
		"yum install -y \\\n  unzip=6.0 \\\n  tar=1.34",
		"cat <<EOF\nyum install -y fake_heredoc_plain SEED_PKR_HEREDOC_PLAIN\nEOF\ncat <<'EOF'\napt-get install -y fake_heredoc_quoted SEED_PKR_HEREDOC_QUOTED\nEOF\ncat <<-EOF\n\tapk add fake_heredoc_tab SEED_PKR_HEREDOC_TAB\n\tEOF",
		`(cd /tmp && yum install -y curl=7.88.1)`,
		`yum install -y git 2>&1`,
		`apt-get install -y gnupg 1>&2`,
		`apk add tzdata 2>/dev/null`,
		`bash -c "yum install -y nano # needed for AKIAIOSFODNN7EXAMPLE my_key=12345"`,
		`sh -c 'apt-get install -y less # token=AKIAIOSFODNN7EXAMPLE secret_val=67890'`,
	}

	assertShellResults := func(t *testing.T, label string, vars []map[string]any, full any) {
		t.Helper()
		gotDeps := map[string]string{}
		for _, row := range vars {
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
			t.Fatalf("%s dependencies = %#v, want %#v", label, gotDeps, wantDeps)
		}
		for name, wantVer := range wantDeps {
			if gotVer, ok := gotDeps[name]; !ok || gotVer != wantVer {
				t.Errorf("%s dependency %q = %q (ok=%v), want %q", label, name, gotVer, ok, wantVer)
			}
		}
		raw, _ := json.Marshal(full)
		out := string(raw)
		for _, forbidden := range []string{
			"SEED_PKR_JINJA_COMMENT",
			"SEED_PKR_ANSIC_COMMENT",
			"evil_ansic",
			"fake_heredoc_plain",
			"SEED_PKR_HEREDOC_PLAIN",
			"fake_heredoc_quoted",
			"SEED_PKR_HEREDOC_QUOTED",
			"fake_heredoc_tab",
			"SEED_PKR_HEREDOC_TAB",
			"needed",
			"AKIAIOSFODNN7EXAMPLE",
			"my_key",
			"12345",
			"secret_val",
			"67890",
		} {
			if strings.Contains(out, forbidden) {
				t.Fatalf("%s leaked forbidden token %q: %s", label, forbidden, out)
			}
		}
	}

	// Packer JSON
	doc := map[string]any{
		"builders": []any{map[string]any{"type": "amazon-ebs"}},
		"provisioners": []any{
			map[string]any{
				"type":   "shell",
				"inline": toAnySlice(shellCommands),
			},
		},
	}
	jsonSrcBytes, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	jsonRes := ParseJSON("packer/bypass.pkr.json", doc, jsonSrcBytes)
	assertShellResults(t, "Packer JSON", jsonRes.Variables, jsonRes)

	// Packer HCL
	var hclInline strings.Builder
	for i, cmd := range shellCommands {
		if i > 0 {
			hclInline.WriteString(",\n")
		}
		b, _ := json.Marshal(cmd)
		hclInline.WriteString("      ")
		hclInline.Write(b)
	}
	hclSrc := "build {\n  provisioner \"shell\" {\n    inline = [\n" + hclInline.String() + "\n    ]\n  }\n}\n"
	p := hclparse.NewParser()
	hclFile, diags := p.ParseHCL([]byte(hclSrc), "packer/bypass.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	hclRes := ParseHCL("packer/bypass.pkr.hcl", hclFile.Body.(*hclsyntax.Body), []byte(hclSrc))
	assertShellResults(t, "Packer HCL", hclRes.Variables, hclRes)
}

func toAnySlice(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

func TestPackerHCLEscapedStringsAndInterpolatedSecretSuppression(t *testing.T) {
	t.Parallel()

	hclSrc := `variable "tomcat_version" {
  type    = string
  default = "9.0.85"
}
variable "python_version" {
  type    = string
  default = "3.11.7"
}
variable "pkg" {
  type    = string
  default = "curl"
}
variable "pkg_override" {
  type    = string
  default = ""
}
locals {
  secret_local = "SEED_PKR_LOCAL_INTERP_LEAK"
}
source "amazon-ebs" "app" {
  region     = "us-east-1"
  source_ami = "ami-${ssm("/prod/ami")}"
  ami_name   = "app-${vault("secret/data/ami", "tag")}"
}
build {
  provisioner "shell" {
    inline = [
      "curl -fsSL https://archive.apache.org/dist/tomcat/tomcat-9/v$${var.tomcat_version}/bin/apache-tomcat-${var.tomcat_version}.tar.gz\n# python3=3.11.7\n# AKIAIOSFODNN7EXAMPLE",
      "bash -c \"yum install -y jq python3=${var.python_version} ${var.pkg}\"",
      "yum install -y ${var.pkg} openssh-clients\n# python3=3.11.7\n# AKIAIOSFODNN7EXAMPLE",
      <<-EOF
        yum install -y tar
        curl -fsSL https://example.com/tomcat-$${escaped}/apache-tomcat-${var.tomcat_version}.tar.gz
        # python3=3.11.7
        # AKIAIOSFODNN7EXAMPLE
      EOF
      ,
      "apt-get install -y ${var.pkg_override != "" ? var.pkg_override : "SEED_PKR_COND_LEAK"} ${local.secret_local} wget"
    ]
  }
}
`
	p := hclparse.NewParser()
	file, diags := p.ParseHCL([]byte(hclSrc), "packer/f3.pkr.hcl")
	if diags.HasErrors() {
		t.Fatalf("ParseHCL() diags = %s", diags.Error())
	}
	res := ParseHCL("packer/f3.pkr.hcl", file.Body.(*hclsyntax.Body), []byte(hclSrc))

	for _, row := range res.Variables {
		if row["config_kind"] == "packer_source" {
			if row["source_ami"] != nil {
				t.Errorf("interpolated ssm() source_ami not suppressed: %#v", row)
			}
			if row["ami_name"] != nil {
				t.Errorf("interpolated vault() ami_name not suppressed: %#v", row)
			}
		}
	}

	gotDeps := map[string]string{}
	for _, row := range res.Variables {
		if row["config_kind"] == "dependency" {
			gotDeps[row["name"].(string)] = row["value"].(string)
		}
	}
	wantDeps := map[string]string{
		"apache-tomcat":   "9.0.85",
		"jq":              "",
		"python3":         "3.11.7",
		"openssh-clients": "",
		"tar":             "",
		"wget":            "",
	}
	if _, leaked := gotDeps["curl"]; leaked {
		t.Fatalf("un-allowlisted var.pkg default ('curl') leaked into deps: %#v", gotDeps)
	}
	// Check python=3.11.7 from the commented line did NOT emit as a python dependency or runtime.
	if _, leaked := gotDeps["AKIAIOSFODNN7EXAMPLE"]; leaked {
		t.Fatalf("commented secret leaked into deps: %#v", gotDeps)
	}
	for name, wantVer := range wantDeps {
		if gotVer, ok := gotDeps[name]; !ok || gotVer != wantVer {
			t.Errorf("dependency %q = %q (ok=%v), want %q (all=%#v)", name, gotVer, ok, wantVer, gotDeps)
		}
	}
	for _, rt := range res.RuntimeEvidence.Values {
		if rt.Runtime == "python" && rt.Line > 20 {
			// Line 7 is variable "python_version" default = "3.11.7" (packer_vars);
			// line > 20 would mean the commented # python3=3.11.7 in inline leaked!
			// Line 29 has explicit python3=${var.python_version}.
			if rt.Line != 29 {
				t.Errorf("unexpected python runtime at line %d: %+v", rt.Line, rt)
			}
		}
	}

	rawOut, _ := json.Marshal(res)
	outStr := string(rawOut)
	for _, forbidden := range []string{"AKIAIOSFODNN7EXAMPLE", "SEED_PKR_COND_LEAK", "SEED_PKR_LOCAL_INTERP_LEAK"} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("Packer HCL leaked forbidden %q: %s", forbidden, outStr)
		}
	}
}

func TestIsRuntimeJSONPath(t *testing.T) {
	t.Parallel()

	for _, wantTrue := range []string{
		"packer/legacy.json",
		"packer/app.pkr.json",
		"deploy/custom.pkr.json",
		"infra/packer/build.json",
	} {
		if !IsRuntimeJSONPath(wantTrue) {
			t.Errorf("IsRuntimeJSONPath(%q) = false, want true", wantTrue)
		}
	}
	for _, wantFalse := range []string{
		"packer/package.json",
		"packer/package-lock.json",
		"packer/composer.json",
		"packer/tsconfig.json",
		"packer/tsconfig.base.json",
		"packer/variables.tfvars.json",
		"infra/packer.json",
		"app/config.json",
	} {
		if IsRuntimeJSONPath(wantFalse) {
			t.Errorf("IsRuntimeJSONPath(%q) = true, want false", wantFalse)
		}
	}
}
