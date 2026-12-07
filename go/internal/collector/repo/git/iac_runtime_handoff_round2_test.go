// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"path/filepath"
	"testing"
	"time"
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
