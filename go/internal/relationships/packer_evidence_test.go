// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestDiscoverPackerAnsibleAndBaseAMIEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-payments-ami",
			Payload: map[string]any{
				"relative_path": "packer/payments.pkr.hcl",
				"content": `source "amazon-ebs" "payments" {
  source_ami_filter {
    filters = {
      name = "golden-base-ami-*"
    }
    owners = ["123456789012"]
  }
}

build {
  sources = ["source.amazon-ebs.payments"]
  provisioner "ansible" {
    playbook_file = "playbooks/payments-ansible.yml"
  }
}
`,
			},
		},
		{
			ScopeID: "repo-web-ami",
			Payload: map[string]any{
				"relative_path": "packer/web.pkr.json",
				"content": `{
  "builders": [
    {
      "type": "amazon-ebs",
      "source_ami_filter": {
        "filters": { "name": "golden-base-ami-*" },
        "owners": ["123456789012"]
      }
    }
  ],
  "provisioners": [
    {
      "type": "ansible",
      "playbook_file": "playbooks/payments-ansible.yml"
    }
  ]
}`,
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-base-ami", Aliases: []string{"golden-base-ami"}},
		{RepoID: "repo-payments-ansible", Aliases: []string{"payments-ansible"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)

	var hclAMI, hclPlaybook, jsonAMI, jsonPlaybook bool
	for _, ev := range evidence {
		if ev.RelationshipType != RelDependsOn {
			t.Errorf("unexpected relationship type %q on %+v", ev.RelationshipType, ev)
		}
		switch {
		case ev.SourceRepoID == "repo-payments-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			hclAMI = true
		case ev.SourceRepoID == "repo-payments-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			hclPlaybook = true
		case ev.SourceRepoID == "repo-web-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			jsonAMI = true
		case ev.SourceRepoID == "repo-web-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			jsonPlaybook = true
		}
	}
	if !hclAMI || !hclPlaybook || !jsonAMI || !jsonPlaybook {
		t.Fatalf("missing Packer evidence hclAMI=%v hclPlaybook=%v jsonAMI=%v jsonPlaybook=%v; got=%+v", hclAMI, hclPlaybook, jsonAMI, jsonPlaybook, evidence)
	}
}

func TestDiscoverAnsibleRoleTasksAndMetaDependenciesAndVaultSafety(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ops",
			Payload: map[string]any{
				"relative_path": "roles/app/tasks/main.yml",
				"content": `- name: Include shared runtime role
  ansible.builtin.include_role:
    name: shared-java-role
`,
			},
		},
		{
			ScopeID: "repo-ops",
			Payload: map[string]any{
				"relative_path": "roles/app/meta/main.yml",
				"content": `dependencies:
  - role: shared-tomcat-role
    src: git+https://github.com/myorg/shared-tomcat-role.git
`,
			},
		},
		{
			ScopeID: "repo-ops",
			Payload: map[string]any{
				"relative_path": "group_vars/prod.yml",
				"content":       "$ANSIBLE_VAULT;1.1;AES256\n3132333435363738\n",
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-java-role", Aliases: []string{"shared-java-role"}},
		{RepoID: "repo-tomcat-role", Aliases: []string{"shared-tomcat-role"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	var gotJava, gotTomcat bool
	for _, ev := range evidence {
		if ev.EvidenceKind == EvidenceKindAnsibleRoleReference && ev.TargetRepoID == "repo-java-role" {
			gotJava = true
		}
		if ev.EvidenceKind == EvidenceKindAnsibleRoleReference && ev.TargetRepoID == "repo-tomcat-role" {
			gotTomcat = true
		}
	}
	if !gotJava || !gotTomcat {
		t.Fatalf("missing role evidence java=%v tomcat=%v; got=%+v", gotJava, gotTomcat, evidence)
	}
}

func TestPackerHCLIsNotTerraformArtifact(t *testing.T) {
	t.Parallel()

	if isTerraformArtifact("", "packer/app.pkr.hcl") {
		t.Fatal("isTerraformArtifact(packer/app.pkr.hcl) = true, want false")
	}
	if isTerraformArtifact("", "packer/prod.pkrvars.hcl") {
		t.Fatal("isTerraformArtifact(packer/prod.pkrvars.hcl) = true, want false")
	}
}

func TestAnsiblePathDoesNotHijackPackerTerraformHelmAndHandlesBOMVault(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"artifact_type": "ansible_playbook",
				"relative_path": "playbooks/packer/payments.pkr.hcl",
				"content": `source "amazon-ebs" "payments" {
  source_ami_filter {
    filters = { name = "golden-base-ami-*" }
  }
}
build {
  sources = ["source.amazon-ebs.payments"]
  provisioner "ansible" {
    playbook_file = "playbooks/payments-ansible.yml"
  }
}`,
			},
		},
		{
			ScopeID: "repo-infra",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/infra/files/main.tf",
				"content": `module "vpc" {
  source = "git::https://github.com/acme/shared-vpc.git"
}`,
			},
		},
		{
			ScopeID: "repo-app",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/app/files/Chart.yaml",
				"content":       "apiVersion: v2\nname: app\ndependencies:\n  - name: shared-chart\n    repository: shared-chart-repo\n",
			},
		},
		{
			ScopeID: "repo-bom",
			Payload: map[string]any{
				"artifact_type": "ansible_vars",
				"relative_path": "group_vars/bom.yml",
				"content":       "\xef\xbb\xbf$ANSIBLE_VAULT;1.1;AES256\n31323334\n",
			},
		},
		{
			ScopeID: "repo-sam",
			Payload: map[string]any{
				"artifact_type": "ansible_role",
				"relative_path": "roles/infra/files/sam.yaml",
				"content":       "Transform: AWS::Serverless-2016-10-31\nResources:\n  Fn:\n    Type: AWS::Serverless::Function\n",
			},
		},
	}

	catalog := []CatalogEntry{
		{RepoID: "repo-base-ami", Aliases: []string{"golden-base-ami"}},
		{RepoID: "repo-payments-ansible", Aliases: []string{"payments-ansible"}},
		{RepoID: "repo-shared-vpc", Aliases: []string{"shared-vpc"}},
		{RepoID: "repo-shared-chart", Aliases: []string{"shared-chart-repo"}},
	}

	evidence := DiscoverEvidence(envelopes, catalog)
	var gotPackerAMI, gotPackerPB, gotTF, gotHelm bool
	for _, ev := range evidence {
		switch {
		case ev.SourceRepoID == "repo-ami" && ev.EvidenceKind == EvidenceKindPackerBaseAMI && ev.TargetRepoID == "repo-base-ami":
			gotPackerAMI = true
		case ev.SourceRepoID == "repo-ami" && ev.EvidenceKind == EvidenceKindPackerAnsiblePlaybook && ev.TargetRepoID == "repo-payments-ansible":
			gotPackerPB = true
		case ev.SourceRepoID == "repo-infra" && ev.EvidenceKind == EvidenceKindTerraformModuleSource && ev.TargetRepoID == "repo-shared-vpc":
			gotTF = true
		case ev.SourceRepoID == "repo-app" && ev.EvidenceKind == EvidenceKindHelmChart && ev.TargetRepoID == "repo-shared-chart":
			gotHelm = true
		case ev.SourceRepoID == "repo-bom" || ev.SourceRepoID == "repo-sam":
			t.Fatalf("unexpected evidence from BOM vault or SAM template: %+v", ev)
		}
	}
	if !gotPackerAMI || !gotPackerPB || !gotTF || !gotHelm {
		t.Fatalf("missing non-Ansible evidence packerAMI=%v packerPB=%v tf=%v helm=%v; got=%+v", gotPackerAMI, gotPackerPB, gotTF, gotHelm, evidence)
	}
}

func TestDiscoverPackerEvidenceLogsMalformedTemplates(t *testing.T) {
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	envelopes := []facts.Envelope{
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"relative_path": "packer/broken.pkr.hcl",
				"content":       `source "amazon-ebs" "broken" {`,
			},
		},
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"relative_path": "packer/broken.pkr.json",
				"content":       `{"builders": [`,
			},
		},
		{
			ScopeID: "repo-ami",
			Payload: map[string]any{
				"relative_path": "packer/legacy-broken.json",
				"content":       `{"builders": [`,
			},
		},
	}

	evidence, stats := DiscoverEvidenceWithStats(envelopes, nil)
	if len(evidence) != 0 {
		t.Fatalf("len(evidence) = %d, want 0 for malformed templates", len(evidence))
	}
	if got, want := stats.PackerParseErrors.HCL, 1; got != want {
		t.Fatalf("stats.PackerParseErrors.HCL = %d, want %d", got, want)
	}
	if got, want := stats.PackerParseErrors.JSON, 2; got != want {
		t.Fatalf("stats.PackerParseErrors.JSON = %d, want %d", got, want)
	}
	logged := logBuf.String()
	for _, wantPath := range []string{"packer/broken.pkr.hcl", "packer/broken.pkr.json", "packer/legacy-broken.json"} {
		if !strings.Contains(logged, wantPath) {
			t.Fatalf("expected structured WARN log mentioning %q, got %q", wantPath, logged)
		}
	}
}
