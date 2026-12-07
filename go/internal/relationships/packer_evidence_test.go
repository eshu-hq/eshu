// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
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
