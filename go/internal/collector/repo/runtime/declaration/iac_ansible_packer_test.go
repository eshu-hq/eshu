// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declaration

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestExtractIACEvidenceAnsibleAndPackerWithDistribution(t *testing.T) {
	t.Parallel()

	ev := shared.NewRuntimeEvidence([]byte("corretto_version: 17.0.10\n"))
	ev.AddWithDistribution("ansible_var_runtime", "java", "17.0.10", "corretto", 4)
	ev.AddWithDistribution("ansible_task_runtime", "tomcat", "9.0.85", "", 12)
	ev.AddWithDistribution("packer_runtime", "nodejs", "20.11.1", "", 18)
	ev.AddWithDistribution("packer_runtime", "java", "11", "openjdk", 22)

	ext := ExtractIACEvidence(ev)
	if ext.Skip().Skipped() {
		t.Fatalf("unexpected skip: %+v", ext.Skip())
	}
	if got, want := ext.Len(), 4; got != want {
		t.Fatalf("Len() = %d, want %d", got, want)
	}

	ctx := FixtureContext{ScopeID: "scope-1", GenerationID: "gen-1"}
	envelopes, skip := EmitExtraction(ctx, "repo-vm", "playbooks/deploy.yml", ext)
	if skip.Skipped() {
		t.Fatalf("EmitExtraction() skip = %+v", skip)
	}
	if len(envelopes) != 4 {
		t.Fatalf("len(envelopes) = %d, want 4", len(envelopes))
	}

	if got := envelopes[0].Payload["distribution"]; got != "corretto" {
		t.Fatalf("envelopes[0] distribution = %#v, want corretto", got)
	}
	if got := envelopes[0].Payload["source_kind"]; got != "ansible_var_runtime" {
		t.Fatalf("envelopes[0] source_kind = %#v, want ansible_var_runtime", got)
	}
	if got := envelopes[1].Payload["runtime"]; got != "tomcat" {
		t.Fatalf("envelopes[1] runtime = %#v, want tomcat", got)
	}
	if got := envelopes[2].Payload["runtime"]; got != "node" {
		t.Fatalf("envelopes[2] runtime = %#v, want normalized node", got)
	}
	if got := envelopes[3].Payload["distribution"]; got != "openjdk" {
		t.Fatalf("envelopes[3] distribution = %#v, want openjdk", got)
	}
}

func TestClassifyPathAdmitsAnsibleAndPackerRejectsVendor(t *testing.T) {
	t.Parallel()

	for _, admitted := range []string{
		"playbooks/deploy.yml",
		"infra/playbooks/site.yaml",
		"roles/app/tasks/main.yml",
		"roles/app/defaults/main.yml",
		"group_vars/prod.yml",
		"host_vars/web.yml",
		"inventories/prod.yml",
		"packer/app.pkr.hcl",
		"packer/vars.pkrvars.hcl",
		"packer/web.pkr.json",
		"packer/legacy.json",
	} {
		if got := ClassifyPath(admitted); got != FileManifest {
			t.Errorf("ClassifyPath(%q) = %v, want FileManifest", admitted, got)
		}
	}

	for _, rejected := range []string{
		"vendor/roles/app/tasks/main.yml",
		"node_modules/packer/app.pkr.hcl",
		"bower_components/playbooks/deploy.yml",
		"jspm_packages/packer/web.pkr.json",
		"packer/package-lock.json",
		"packer/prod.tfvars.json",
		"playbooks/pnpm-lock.yaml",
		"playbooks/pnpm-lock.yml",
		"playbooks/.yarnrc.yml",
	} {
		if got := ClassifyPath(rejected); got != FileNotAdmitted {
			t.Errorf("ClassifyPath(%q) = %v, want FileNotAdmitted", rejected, got)
		}
		if IsIACManifestPath(rejected) {
			t.Errorf("IsIACManifestPath(%q) = true, want false", rejected)
		}
	}
	if got := manifestKindForPath("packer/package.json"); got != manifestPackageJSON {
		t.Errorf("manifestKindForPath(packer/package.json) = %v, want manifestPackageJSON", got)
	}
	for _, df := range []string{"packer/Dockerfile.json", "playbooks/Dockerfile.yml"} {
		if got := manifestKindForPath(df); got != manifestDockerfile {
			t.Errorf("manifestKindForPath(%q) = %v, want manifestDockerfile", df, got)
		}
		if IsIACManifestPath(df) {
			t.Errorf("IsIACManifestPath(%q) = true, want false", df)
		}
		ext, ok := Extract(df, "FROM python:3.11.7-slim\n")
		if !ok || ext.Len() != 1 {
			t.Fatalf("Extract(%q) = (%+v, %v), want 1 dockerfile_from declaration", df, ext, ok)
		}
	}
}
