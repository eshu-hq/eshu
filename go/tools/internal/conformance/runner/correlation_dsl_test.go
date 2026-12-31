// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCorrelationDSLCellsPartitionExactlyOnce(t *testing.T) {
	all := CorrelationDSLCells(Shard{})
	if len(all) != 6 || all[0] != CellSchemaValidation || all[5] != CellRetractionLifecycle {
		t.Fatalf("full cell list = %v, want 6 named cells", all)
	}
	seen := map[string]int{}
	for k := 1; k <= 2; k++ {
		cells := CorrelationDSLCells(Shard{Index: k, Total: 2})
		if len(cells) != 3 {
			t.Fatalf("shard %d/2 = %v, want 3 cells", k, cells)
		}
		for _, c := range cells {
			seen[c]++
		}
	}
	for _, cell := range correlationDSLCells {
		if seen[cell] != 1 {
			t.Errorf("cell %q appeared %d times across 2 shards, want exactly 1", cell, seen[cell])
		}
	}
}

func TestRunCorrelationDSLBundledCorpusPasses(t *testing.T) {
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{})
	if err != nil {
		t.Fatalf("RunCorrelationDSL failed: %v (checks: %+v)", err, report.Checks)
	}
	if !report.Passed() || report.Suite != correlationDSLSuite {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(report.Checks) != 6 {
		t.Fatalf("len(Checks) = %d, want 6", len(report.Checks))
	}
}

func TestRunCorrelationDSLShardRunsAssignedCells(t *testing.T) {
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		Shard: Shard{Index: 1, Total: 2},
	})
	if err != nil {
		t.Fatalf("shard 1/2 failed: %v (checks: %+v)", err, report.Checks)
	}
	if len(report.Checks) != 3 {
		t.Fatalf("shard 1/2 checks = %d, want 3", len(report.Checks))
	}
}

func TestCorrelationDSLMutantsFailTheirCell(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("schema-validation", func(t *testing.T) {
		dir := copyCorpus(t, root)
		path := filepath.Join(dir, "packs", "aws", "ec2_uses_profile.yaml")
		if err := os.WriteFile(path, []byte("api_version: correlation-pack/v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		assertCellFailed(t, dir, CellSchemaValidation, "")
	})
	t.Run("positive-admission", func(t *testing.T) {
		dir := copyCorpus(t, root)
		mutateCorpus(t, dir, func(raw string) string {
			return strings.Replace(raw, "iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web", "iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/missing", 1)
		})
		assertCellFailed(t, dir, CellPositiveAdmission, "")
	})
	t.Run("negative-suppression", func(t *testing.T) {
		dir := copyCorpus(t, root)
		mutateCorpus(t, dir, func(raw string) string {
			old := `  - id: missing-profile
    pack: packs/aws/ec2_uses_profile.yaml
    facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
    expect_state: missing_evidence`
			neu := `  - id: missing-profile
    pack: packs/aws/ec2_uses_profile.yaml
    facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
    expect_state: missing_evidence`
			if !strings.Contains(raw, old) {
				t.Fatal("negative mutant could not find missing-profile case")
			}
			return strings.Replace(raw, old, neu, 1)
		})
		assertCellFailed(t, dir, CellNegativeSuppression, "")
	})
	t.Run("ambiguous-abstention", func(t *testing.T) {
		dir := copyCorpus(t, root)
		mutateCorpus(t, dir, func(raw string) string {
			old := `      - id: prof-b
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
    expect_reason: index_ambiguous`
			if !strings.Contains(raw, old) {
				t.Fatal("ambiguous mutant could not find colliding-profiles case")
			}
			return strings.Replace(raw, old, "    expect_reason: index_ambiguous", 1)
		})
		assertCellFailed(t, dir, CellAmbiguousAbstention, "")
	})
	t.Run("determinism", func(t *testing.T) {
		assertCellFailed(t, root, CellDeterminism, mutantOrderSensitiveDigest)
	})
	t.Run("retraction-lifecycle", func(t *testing.T) {
		dir := copyCorpus(t, root)
		mutateCorpus(t, dir, func(raw string) string {
			old := `      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        tombstone: true
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web`
			neu := `      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web`
			if !strings.Contains(raw, old) {
				t.Fatal("retraction mutant could not find tombstone")
			}
			return strings.Replace(raw, old, neu, 1)
		})
		assertCellFailed(t, dir, CellRetractionLifecycle, "")
	})
}

func TestRunReplayIncludesCorrelationDSL(t *testing.T) {
	report, err := RunReplay(context.Background(), ReplayOptions{})
	if err != nil {
		t.Fatalf("RunReplay failed: %v (checks: %+v)", err, report.Checks)
	}
	found := false
	for _, c := range report.Checks {
		if c.Name == "correlation-dsl" {
			found = true
			if c.Status != StatusPassed {
				t.Fatalf("correlation-dsl replay check = %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("replay report missing correlation-dsl check")
	}
}

func assertCellFailed(t *testing.T, corpusDir, cell, mutant string) {
	t.Helper()
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		CorpusDir: corpusDir,
		mutant:    mutant,
	})
	if err == nil {
		t.Fatalf("mutant corpus passed, want %s to fail; report=%+v", cell, report)
	}
	for _, c := range report.Checks {
		if c.Name == cell {
			if c.Status != StatusFailed {
				t.Fatalf("cell %s status = %s, want failed; report=%+v", cell, c.Status, report)
			}
			return
		}
	}
	t.Fatalf("cell %s missing from report %+v", cell, report)
}

func copyCorpus(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func mutateCorpus(t *testing.T, dir string, mutate func(string) string) {
	t.Helper()
	path := filepath.Join(dir, "corpus.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(mutate(string(data))), 0o644); err != nil {
		t.Fatal(err)
	}
}
