// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/parser"
)

func TestAnsibleValuesUnderscoreAndPackerSpecialJSONNoStreamDrops(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	files := map[string]string{
		"group_vars/values_prod.yml": "corretto_version: \"17.0.10\"\ntomcat_version: \"9.0.85\"\n",
		"roles/app/vars/values_common.yaml": `---
java_version: "21.0.2"
python_version: "3.11.7"
`,
		"packer/cfn.json": `{
  "AWSTemplateFormatVersion": "2010-09-09",
  "Resources": {
    "Bucket": {
      "Type": "AWS::S3::Bucket"
    }
  }
}`,
		"packer/warehouse_replay.json": `{
  "metadata": {"warehouse": "snowflake"},
  "assets": [],
  "query_history": []
}`,
		"packer/prod.tfvars.json": `{
  "region": "us-east-1",
  "instance_type": "t3.medium"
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

	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-round2", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)
	if collected.Generation.PreparseIdentityDropped.Load() {
		t.Fatalf("unexpected PreparseIdentityDropped=true, paths=%v", collected.Generation.PreparseIdentityDroppedPaths.Sorted())
	}

	declarations := decodeDeclarationList(t, allEnvelopes)
	type declKey struct {
		path    string
		runtime string
		spec    string
	}
	got := map[declKey]bool{}
	for _, d := range declarations {
		got[declKey{path: d.RelativePath, runtime: d.Runtime, spec: d.RawSpec}] = true
	}
	for _, want := range []declKey{
		{path: "group_vars/values_prod.yml", runtime: "java", spec: "17.0.10"},
		{path: "group_vars/values_prod.yml", runtime: "tomcat", spec: "9.0.85"},
		{path: "roles/app/vars/values_common.yaml", runtime: "java", spec: "21.0.2"},
		{path: "roles/app/vars/values_common.yaml", runtime: "python", spec: "3.11.7"},
	} {
		if !got[want] {
			t.Errorf("missing runtime_declaration.version %+v in %+v", want, declarations)
		}
	}
}

func TestIACAdmissionSpecialFilenamesNoStreamDropAndDockerfileExtraction(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	files := map[string]string{
		"packer/Dockerfile.json":               "FROM node:20.11.1-alpine\n",
		"packer/Jenkinsfile.json":              "pipeline {\n  agent any\n  stages {\n    stage('Build') {\n      steps { echo 'ok' }\n    }\n  }\n}\n",
		"packer/META-INF/services/config.json": "com.example.PackerPlugin\n",
		"playbooks/Dockerfile.yml":             "FROM python:3.11.7-slim\n",
		"roles/app/tasks/Jenkinsfile.yml":      "pipeline {\n  agent any\n  stages {\n    stage('Test') {\n      steps { echo 'ok' }\n    }\n  }\n}\n",
		"playbooks/META-INF/services/svc.yml":  "com.example.AnsiblePlugin\n",
		"playbooks/pnpm-lock.yaml":             "lockfileVersion: '9.0'\n",
		"playbooks/.yarnrc.yml":                "nodeLinker: node-modules\n",
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}

	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-f5-special", observed, snapshot, false, "")
	allEnvelopes := drainFactChannel(collected.Facts)
	if collected.Generation.PreparseIdentityDropped.Load() {
		t.Fatalf("unexpected PreparseIdentityDropped=true, paths=%v", collected.Generation.PreparseIdentityDroppedPaths.Sorted())
	}

	declarations := decodeDeclarationList(t, allEnvelopes)
	type dfKey struct {
		path       string
		sourceKind string
		runtime    string
		spec       string
	}
	got := map[dfKey]bool{}
	for _, d := range declarations {
		got[dfKey{path: d.RelativePath, sourceKind: d.SourceKind, runtime: d.Runtime, spec: d.RawSpec}] = true
	}
	for _, want := range []dfKey{
		{path: "packer/Dockerfile.json", sourceKind: "dockerfile_from", runtime: "node", spec: "20.11.1-alpine"},
		{path: "playbooks/Dockerfile.yml", sourceKind: "dockerfile_from", runtime: "python", spec: "3.11.7-slim"},
	} {
		if !got[want] {
			t.Errorf("missing dockerfile_from declaration %+v in %+v", want, declarations)
		}
	}
}

func TestIACAdmissionMissingEvidenceSetsPreparseIdentityDropped(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	files := map[string]string{
		"playbooks/deploy.yml": "---\n- hosts: web\n  vars:\n    python_version: \"3.11.7\"\n",
		"packer/app.pkr.hcl":   "variable \"tomcat_version\" {\n  default = \"9.0.85\"\n}\n",
		"packer/legacy.json":   `{"builders":[{"type":"amazon-ebs"}],"provisioners":[{"type":"shell","inline":["yum install -y java-17-amazon-corretto"]}]}`,
	}
	for rel, body := range files {
		writeCollectorTestFile(t, filepath.Join(root, rel), body)
	}

	observed := time.Date(2026, time.December, 7, 0, 0, 0, 0, time.UTC)
	snapshot, err := (NativeRepositorySnapshotter{Now: func() time.Time { return observed }}).SnapshotRepository(context.Background(), SelectedRepository{RepoPath: root})
	if err != nil {
		t.Fatalf("SnapshotRepository() error = %v", err)
	}
	for rel := range files {
		delete(snapshot.IACRuntime, rel)
	}

	collected := buildStreamingGeneration(root, testCollectorRepositoryMetadata(root), "run-f5-missing", observed, snapshot, false, "")
	_ = drainFactChannel(collected.Facts)
	if !collected.Generation.PreparseIdentityDropped.Load() {
		t.Fatal("expected PreparseIdentityDropped=true when admitted yaml/hcl/json IaC evidence is missing")
	}
	dropped := collected.Generation.PreparseIdentityDroppedPaths.Sorted()
	for _, wantPath := range []string{"packer/app.pkr.hcl", "packer/legacy.json", "playbooks/deploy.yml"} {
		if !slices.Contains(dropped, wantPath) {
			t.Errorf("PreparseIdentityDroppedPaths = %v, missing %q", dropped, wantPath)
		}
	}
}

func TestIACPathAdmissionChecksParserKeyAndOverrideRegistry(t *testing.T) {
	t.Parallel()

	// Default registry: .yarnrc.yml has Language="yaml" but ParserKey="yarnrc" -> must NOT admit.
	for _, rejectPath := range []string{
		"playbooks/.yarnrc.yml",
		"playbooks/pnpm-lock.yaml",
		"packer/Dockerfile.json",
		"packer/Jenkinsfile.json",
		"node_modules/playbooks/deploy.yml",
	} {
		if isIACRuntimePathForSnapshot(nil, rejectPath) {
			t.Errorf("isIACRuntimePathForSnapshot(nil, %q) = true, want false", rejectPath)
		}
	}
	for _, admitPath := range []string{
		"playbooks/deploy.yml",
		"packer/app.pkr.hcl",
		"packer/legacy.json",
	} {
		if !isIACRuntimePathForSnapshot(nil, admitPath) {
			t.Errorf("isIACRuntimePathForSnapshot(nil, %q) = false, want true", admitPath)
		}
	}

	// Non-empty ContentStoreFallbackRegistry overrides defaultIACAdmissionRegistry and still checks ParserKey.
	customReg, err := parser.NewRegistry([]parser.Definition{
		{ParserKey: "custom", Language: "yaml", Extensions: []string{".yml"}},
		{ParserKey: "yaml", Language: "custom", Extensions: []string{".yaml"}},
	})
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	snap := &RepositorySnapshot{ContentStoreFallbackRegistry: customReg}
	if isIACRuntimePathForSnapshot(snap, "playbooks/deploy.yml") {
		t.Error("expected ParserKey=custom with Language=yaml to be rejected")
	}
	if !isIACRuntimePathForSnapshot(snap, "playbooks/deploy.yaml") {
		t.Error("expected ParserKey=yaml override to be admitted")
	}
}
