// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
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
	if !strings.Contains(report.Checks[0].Detail, "validated 33 pack(s)") {
		t.Fatalf("schema-validation detail = %q, want 33 packs (20 bundled + 13 first-party)", report.Checks[0].Detail)
	}
}

func TestRunCorrelationDSLTemplateRulePackPasses(t *testing.T) {
	repoRoot, err := stack.FindRepoRoot("")
	if err != nil {
		t.Fatalf("locate repo root: %v", err)
	}
	packPath := filepath.Join(repoRoot, "templates", "rule-pack", "packs", "example.yaml")
	fixturesPath := filepath.Join(repoRoot, "templates", "rule-pack", "testdata", "corpus.yaml")
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		PackPath:     packPath,
		FixturesPath: fixturesPath,
	})
	if err != nil {
		t.Fatalf("RunCorrelationDSL(templates/rule-pack) failed: %v (checks: %+v)", err, report.Checks)
	}
	if !report.Passed() || len(report.Checks) != 6 {
		t.Fatalf("templates/rule-pack report = %+v, want 6/6 pass", report)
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
		assertCellFailed(t, dir, CellSchemaValidation)
	})
	t.Run("positive-admission", func(t *testing.T) {
		dir := copyCorpus(t, root)
		mutateCorpus(t, dir, func(raw string) string {
			return strings.Replace(raw, "iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web", "iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/missing", 1)
		})
		assertCellFailed(t, dir, CellPositiveAdmission)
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
		assertCellFailed(t, dir, CellNegativeSuppression)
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
		assertCellFailed(t, dir, CellAmbiguousAbstention)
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
		assertCellFailed(t, dir, CellRetractionLifecycle)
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

func assertCellFailed(t *testing.T, corpusDir, cell string) {
	t.Helper()
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		CorpusDir: corpusDir,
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

func TestPilotPackCopiesMatchTestdata(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(root, "..", "..", "..", "..", "..", ".."))
	srcDir := filepath.Join(repoRoot, "go", "internal", "correlation", "pack", "testdata", "aws")
	copyDir := filepath.Join(root, "packs", "aws")
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("pilot pack count = %d, want 5", len(entries))
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		want, err := os.ReadFile(filepath.Join(srcDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(copyDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s drifted from go/internal/correlation/pack/testdata/aws/%s", entry.Name(), entry.Name())
		}
	}
}

func TestExternalPackModeFromOutsideRepo(t *testing.T) {
	srcRoot, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	packBytes, err := os.ReadFile(filepath.Join(srcRoot, "packs", "aws", "ec2_uses_profile.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("valid pack and companion fixtures pass 6/6", func(t *testing.T) {
		dir := t.TempDir()
		packPath := filepath.Join(dir, "ec2_uses_profile.yaml")
		fixPath := filepath.Join(dir, "ec2_uses_profile.fixtures.yaml")
		if err := os.WriteFile(packPath, packBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixPath, []byte(externalEC2Fixtures(packPath)), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(t.TempDir())
		report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
			PackPath:     packPath,
			FixturesPath: fixPath,
		})
		if err != nil {
			t.Fatalf("external pack run failed: %v (checks: %+v)", err, report.Checks)
		}
		if !report.Passed() || len(report.Checks) != 6 {
			t.Fatalf("external pack report = %+v, want 6/6 pass", report)
		}
	})

	t.Run("invalid unbounded pack fails closed", func(t *testing.T) {
		dir := t.TempDir()
		packPath := filepath.Join(dir, "unbounded.yaml")
		fixPath := filepath.Join(dir, "unbounded.fixtures.yaml")
		invalid, err := os.ReadFile(filepath.Join(srcRoot, "invalid", "unbounded_max_rules.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(packPath, invalid, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixPath, []byte(externalEC2Fixtures(packPath)), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(t.TempDir())
		report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
			PackPath:     packPath,
			FixturesPath: fixPath,
		})
		if err == nil {
			t.Fatalf("invalid pack passed: %+v", report)
		}
		assertNamedCellFailed(t, report, CellSchemaValidation)
	})

	t.Run("missing companion fixtures fail closed", func(t *testing.T) {
		dir := t.TempDir()
		packPath := filepath.Join(dir, "ec2_uses_profile.yaml")
		if err := os.WriteFile(packPath, packBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(t.TempDir())
		report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{PackPath: packPath})
		if err == nil {
			t.Fatalf("missing fixtures passed: %+v", report)
		}
		if !strings.Contains(err.Error(), "companion fixtures") && !strings.Contains(report.Checks[0].Error, "companion fixtures") {
			t.Fatalf("missing fixtures error = %v checks=%+v, want companion fixtures failure", err, report.Checks)
		}
	})
}

func TestPackModeRejectsFixturesForOtherPacks(t *testing.T) {
	srcRoot, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	packPath := filepath.Join(dir, "s3_logs_to.yaml")
	src, err := os.ReadFile(filepath.Join(srcRoot, "packs", "aws", "s3_logs_to.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	ec2Pack := filepath.Join(dir, "ec2_uses_profile.yaml")
	ec2Bytes, err := os.ReadFile(filepath.Join(srcRoot, "packs", "aws", "ec2_uses_profile.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ec2Pack, ec2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	otherFixtures := filepath.Join(dir, "other.fixtures.yaml")
	if err := os.WriteFile(otherFixtures, []byte(externalEC2Fixtures(ec2Pack)), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		PackPath:     packPath,
		FixturesPath: otherFixtures,
	})
	if err == nil {
		t.Fatalf("-pack s3_logs_to with ec2-only fixtures passed: %+v", report)
	}
	for _, cell := range []string{CellPositiveAdmission, CellNegativeSuppression, CellAmbiguousAbstention, CellDeterminism, CellRetractionLifecycle} {
		assertNamedCellFailed(t, report, cell)
	}
}

func TestPackModeEvaluatesCLIPackNotNameMatchedFixturePack(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "packs", "aws", "ec2_uses_profile.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	mutated := strings.Replace(string(src), "confidence: 0.95", "confidence: 0.10", 1)
	if mutated == string(src) {
		t.Fatal("could not mutate confidence: 0.95")
	}
	if !strings.Contains(mutated, "name: ec2_uses_profile") {
		t.Fatal("mutated pack lost metadata.name ec2_uses_profile")
	}
	dir := t.TempDir()
	mutatedPath := filepath.Join(dir, "ec2_uses_profile.yaml")
	if err := os.WriteFile(mutatedPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		PackPath:     mutatedPath,
		FixturesPath: root,
	})
	if err == nil {
		t.Fatalf("low-confidence -pack passed against name-matched bundled fixtures: %+v", report)
	}
	assertNamedCellFailed(t, report, CellPositiveAdmission)
	assertNamedCellFailed(t, report, CellRetractionLifecycle)
}

func TestRetractionLifecycleRejectsUnregisteredEdgeTypes(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("USES_INSTANCE_PROFILE", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join(root, "packs", "aws", "ec2_uses_profile.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		packYAML := strings.Replace(string(src), "label: USES_PROFILE", "label: USES_INSTANCE_PROFILE", 1)
		if !strings.Contains(packYAML, "label: USES_INSTANCE_PROFILE") {
			t.Fatal("could not emit unregistered USES_INSTANCE_PROFILE edge")
		}
		dir := t.TempDir()
		packPath := filepath.Join(dir, "ec2_uses_profile.yaml")
		fixPath := filepath.Join(dir, "ec2_uses_profile.fixtures.yaml")
		if err := os.WriteFile(packPath, []byte(packYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixPath, []byte(externalEC2Fixtures(packPath)), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
			PackPath:     packPath,
			FixturesPath: fixPath,
		})
		if err == nil {
			t.Fatalf("unregistered USES_INSTANCE_PROFILE pack passed: %+v", report)
		}
		assertNamedCellFailed(t, report, CellRetractionLifecycle)
	})

	t.Run("INSTANCE_PROFILE_ASSUMES_ROLE", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join(root, "packs", "aws", "iam_instance_profile_role.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		packYAML := strings.Replace(string(src), "label: HAS_ROLE", "label: INSTANCE_PROFILE_ASSUMES_ROLE", 1)
		if !strings.Contains(packYAML, "label: INSTANCE_PROFILE_ASSUMES_ROLE") {
			t.Fatal("could not emit unregistered INSTANCE_PROFILE_ASSUMES_ROLE edge")
		}
		dir := t.TempDir()
		packPath := filepath.Join(dir, "iam_instance_profile_role.yaml")
		fixPath := filepath.Join(dir, "iam_instance_profile_role.fixtures.yaml")
		if err := os.WriteFile(packPath, []byte(packYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixPath, []byte(externalIAMProfileRoleFixtures(packPath)), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
			PackPath:     packPath,
			FixturesPath: fixPath,
		})
		if err == nil {
			t.Fatalf("unregistered INSTANCE_PROFILE_ASSUMES_ROLE pack passed: %+v", report)
		}
		assertNamedCellFailed(t, report, CellRetractionLifecycle)
	})
}

func TestRetractionLifecycleRejectsUnregisteredNodeLabel(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "packs", "all_outputs.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	packYAML := strings.Replace(string(src), "label: CloudResource", "label: UnregisteredConformanceNode", 1)
	if !strings.Contains(packYAML, "label: UnregisteredConformanceNode") {
		t.Fatal("could not emit unregistered node label")
	}
	dir := t.TempDir()
	packPath := filepath.Join(dir, "all_outputs.yaml")
	fixPath := filepath.Join(dir, "all_outputs.fixtures.yaml")
	fixturesYAML := strings.ReplaceAll(
		externalEC2Fixtures(packPath),
		"ec2_uses_profile:f4caeaa9f5833b4c4fb78b4477afb270",
		"all_outputs:ef43038575d423de9ae0d2963c087db0",
	)
	if err := os.WriteFile(fixPath, []byte(fixturesYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	// Positive control: the unmutated all_outputs pack passes all 6 cells with the same fixtures.
	if err := os.WriteFile(packPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		PackPath:     packPath,
		FixturesPath: fixPath,
	}); err != nil {
		t.Fatalf("unmutated all_outputs control failed: %v (%+v)", err, report)
	}

	// Negative check: mutating the node label to an unregistered label fails retraction-lifecycle on ValidateLabel.
	if err := os.WriteFile(packPath, []byte(packYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
		PackPath:     packPath,
		FixturesPath: fixPath,
	})
	if err == nil {
		t.Fatalf("unregistered node label pack passed: %+v", report)
	}
	assertNamedCellFailed(t, report, CellRetractionLifecycle)
	foundLabelErr := false
	for _, c := range report.Checks {
		if c.Name == CellRetractionLifecycle && strings.Contains(c.Error, "UnregisteredConformanceNode") {
			foundLabelErr = true
			break
		}
	}
	if !foundLabelErr {
		t.Fatalf("retraction-lifecycle failed without naming unregistered label UnregisteredConformanceNode: %+v", report.Checks)
	}
}

func TestFixturesWithoutPackFailsClosed(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{FixturesPath: root})
	if err == nil {
		t.Fatalf("-fixtures without -pack passed: %+v", report)
	}
	if !strings.Contains(err.Error(), "-fixtures requires -pack") {
		t.Fatalf("error = %v, want -fixtures requires -pack", err)
	}
}

func TestRetractionLifecycleRejectsWrongExpectedKey(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	dir := copyCorpus(t, root)
	mutateCorpus(t, dir, func(raw string) string {
		old := "expected_retracted_keys:"
		if !strings.Contains(raw, old) {
			t.Fatal("retraction corpus missing expected_retracted_keys")
		}
		return strings.Replace(raw, "ec2_uses_profile:f4caeaa9f5833b4c4fb78b4477afb270", "ec2_uses_profile:deadbeefdeadbeefdeadbeefdeadbeef", 1)
	})
	assertCellFailed(t, dir, CellRetractionLifecycle)
}

func TestRetractionLifecycleRejectsSiblingTouch(t *testing.T) {
	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatal(err)
	}
	dir := copyCorpus(t, root)
	mutateCorpus(t, dir, func(raw string) string {
		old := "sibling_left_id: inst-2"
		if !strings.Contains(raw, old) {
			t.Fatal("retraction corpus missing sibling_left_id inst-2")
		}
		return strings.Replace(raw, old, "sibling_left_id: inst-1", 1)
	})
	assertCellFailed(t, dir, CellRetractionLifecycle)
}

func assertNamedCellFailed(t *testing.T, report SuiteReport, cell string) {
	t.Helper()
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

func externalEC2Fixtures(packPath string) string {
	return `schema_version: 1
positive:
  - id: ec2-uses-profile
    pack: ` + packPath + `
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
    expect_intent_kinds: [edge, admission_decision]
negative:
  - id: missing-profile
    pack: ` + packPath + `
    facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
    expect_state: missing_evidence
ambiguous:
  - id: colliding-profiles
    pack: ` + packPath + `
    facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
      - id: prof-a
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
      - id: prof-b
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
    expect_reason: index_ambiguous
retraction:
  - id: sibling-instance-retract
    pack: ` + packPath + `
    initial_facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
      - id: inst-2
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-2
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/api
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
      - id: prof-2
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/api
          roles: []
    remaining_facts:
      - id: inst-1
        kind: aws_ec2_instance
        scope_id: acct
        tombstone: true
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-1
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/web
      - id: inst-2
        kind: aws_ec2_instance
        scope_id: acct
        attributes:
          arn: arn:aws:ec2:us-east-1:111122223333:instance/i-2
          iam_instance_profile_arn: arn:aws:iam::111122223333:instance-profile/api
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles: []
      - id: prof-2
        kind: aws_iam_instance_profile
        scope_id: acct
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/api
          roles: []
    retract_left_id: inst-1
    sibling_left_id: inst-2
    expected_retracted_keys:
      - ec2_uses_profile:f4caeaa9f5833b4c4fb78b4477afb270
`
}

func externalIAMProfileRoleFixtures(packPath string) string {
	return `schema_version: 1
positive:
  - id: iam-profile-role
    pack: ` + packPath + `
    facts:
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles:
            - arn: arn:aws:iam::111122223333:role/web
      - id: role-1
        kind: aws_iam_role
        scope_id: global
        attributes:
          arn: arn:aws:iam::111122223333:role/web
    expect_intent_kinds: [edge, admission_decision]
negative:
  - id: missing-role
    pack: ` + packPath + `
    facts:
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles:
            - arn: arn:aws:iam::111122223333:role/web
    expect_state: missing_evidence
ambiguous:
  - id: colliding-roles
    pack: ` + packPath + `
    facts:
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: g
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles:
            - arn: arn:aws:iam::111122223333:role/web
      - id: role-a
        kind: aws_iam_role
        scope_id: g
        attributes:
          arn: arn:aws:iam::111122223333:role/web
      - id: role-b
        kind: aws_iam_role
        scope_id: g
        attributes:
          arn: arn:aws:iam::111122223333:role/web
    expect_reason: index_ambiguous
retraction:
  - id: sibling-profile-retract
    pack: ` + packPath + `
    initial_facts:
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles:
            - arn: arn:aws:iam::111122223333:role/web
      - id: prof-2
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/api
          roles:
            - arn: arn:aws:iam::111122223333:role/api
      - id: role-1
        kind: aws_iam_role
        scope_id: global
        attributes:
          arn: arn:aws:iam::111122223333:role/web
      - id: role-2
        kind: aws_iam_role
        scope_id: global
        attributes:
          arn: arn:aws:iam::111122223333:role/api
    remaining_facts:
      - id: prof-1
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        tombstone: true
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/web
          roles:
            - arn: arn:aws:iam::111122223333:role/web
      - id: prof-2
        kind: aws_iam_instance_profile
        scope_id: us-east-1
        attributes:
          arn: arn:aws:iam::111122223333:instance-profile/api
          roles:
            - arn: arn:aws:iam::111122223333:role/api
      - id: role-1
        kind: aws_iam_role
        scope_id: global
        attributes:
          arn: arn:aws:iam::111122223333:role/web
      - id: role-2
        kind: aws_iam_role
        scope_id: global
        attributes:
          arn: arn:aws:iam::111122223333:role/api
    retract_left_id: prof-1
    sibling_left_id: prof-2
    expected_retracted_keys:
      - iam_instance_profile_role:a91a9eb553876b452bb09036d7af61ae
`
}

func TestAssertRetractFencesRejectsMissingCypherFence(t *testing.T) {
	baseParams := map[string]any{
		"rule_pack":       "demo_pack",
		"evidence_source": correlationDSLWriterEvidence,
		"scope_ids":       []string{correlationDSLWriterScope},
	}
	cases := []struct {
		name   string
		prefix string
		cypher string
		wantOK bool
	}{
		{
			name:   "edge_complete",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source\n  AND rel.rule_pack = $rule_pack\nDELETE rel",
			wantOK: true,
		},
		{
			name:   "edge_missing_source_id_anchor",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source\n  AND rel.rule_pack = $rule_pack\nDELETE rel",
		},
		{
			name:   "edge_missing_evidence_fence",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.rule_pack = $rule_pack\nDELETE rel",
		},
		{
			name:   "edge_missing_scope_fence",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.evidence_source = $evidence_source\n  AND rel.rule_pack = $rule_pack\nDELETE rel",
		},
		{
			name:   "edge_missing_rule_pack_fence",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source\nDELETE rel",
		},
		{
			// A legacy-adopting coalesce fence is not the strict rule_pack
			// conjunct the runner certifies for writers called without an
			// adoption opt-in.
			name:   "edge_coalesce_rule_pack_fence",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  AND rel.evidence_source = $evidence_source\n  AND coalesce(rel.rule_pack, $rule_pack) = $rule_pack\nDELETE rel",
		},
		{
			name:   "edge_or_evidence_fence",
			cypher: "MATCH (source)-[rel:USES_PROFILE]->(dst)\nWHERE source.uid IN $source_ids\n  AND rel.scope_id IN $scope_ids\n  OR rel.evidence_source = $evidence_source\n  AND rel.rule_pack = $rule_pack\nDELETE rel",
		},
		{
			name:   "node_complete",
			cypher: "UNWIND $rows AS row\nMATCH (n:CloudResource {uid: row.uid})\nWHERE n.scope_id IN $scope_ids\n  AND n.evidence_source = $evidence_source\n  AND n.rule_pack = $rule_pack\nDETACH DELETE n",
			wantOK: true,
		},
		{
			name:   "node_missing_match_id_anchor",
			cypher: "MATCH (n:CloudResource)\nWHERE n.scope_id IN $scope_ids\n  AND n.evidence_source = $evidence_source\n  AND n.rule_pack = $rule_pack\nDETACH DELETE n",
		},
		{
			name:   "node_missing_evidence_fence",
			cypher: "UNWIND $rows AS row\nMATCH (n:CloudResource {uid: row.uid})\nWHERE n.scope_id IN $scope_ids\n  AND n.rule_pack = $rule_pack\nDETACH DELETE n",
		},
		{
			name:   "node_or_scope_fence",
			cypher: "UNWIND $rows AS row\nMATCH (n:CloudResource {uid: row.uid})\nWHERE n.scope_id IN $scope_ids\n  OR n.evidence_source = $evidence_source\n  AND n.rule_pack = $rule_pack\nDETACH DELETE n",
		},
		{
			name:   "property_complete",
			prefix: "kms_",
			cypher: "MATCH (n:CloudResource)\nWHERE n.uid IN $node_ids\n  AND n.kms_scope_id IN $scope_ids\n  AND n.kms_evidence_source = $evidence_source\n  AND n.kms_rule_pack = $rule_pack\nREMOVE n.kms_state",
			wantOK: true,
		},
		{
			name:   "property_missing_node_id_anchor",
			prefix: "kms_",
			cypher: "MATCH (n:CloudResource)\nWHERE n.kms_scope_id IN $scope_ids\n  AND n.kms_evidence_source = $evidence_source\n  AND n.kms_rule_pack = $rule_pack\nREMOVE n.kms_state",
		},
		{
			name:   "property_missing_rule_pack_fence",
			prefix: "kms_",
			cypher: "MATCH (n:CloudResource)\nWHERE n.uid IN $node_ids\n  AND n.kms_scope_id IN $scope_ids\n  AND n.kms_evidence_source = $evidence_source\nREMOVE n.kms_state",
		},
		{
			name:   "property_or_rule_pack_fence",
			prefix: "kms_",
			cypher: "MATCH (n:CloudResource)\nWHERE n.uid IN $node_ids\n  AND n.kms_scope_id IN $scope_ids\n  AND n.kms_evidence_source = $evidence_source\n  OR n.kms_rule_pack = $rule_pack\nREMOVE n.kms_state",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := assertRetractFences(sourcecypher.Statement{
				Operation:  sourcecypher.OperationCanonicalRetract,
				Cypher:     tc.cypher,
				Parameters: baseParams,
			}, "demo_pack", tc.prefix)
			if tc.wantOK && err != nil {
				t.Fatalf("assertRetractFences() error = %v, want nil", err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("assertRetractFences() = nil for %s, want failure on dropped Cypher fence", tc.name)
			}
		})
	}
}

func TestRunCorrelationDSLPreservesErrorCauseAndTranslatesFlags(t *testing.T) {
	t.Parallel()

	missingPack := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	_, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{PackPath: missingPack})
	if err == nil {
		t.Fatal("RunCorrelationDSL(missing pack) = nil, want error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RunCorrelationDSL(missing pack) error = %v, want errors.Is(err, os.ErrNotExist)", err)
	}

	lonelyPack := filepath.Join(t.TempDir(), "lonely.yaml")
	if err := os.WriteFile(lonelyPack, []byte("api_version: correlation-pack/v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{PackPath: lonelyPack})
	if err == nil {
		t.Fatal("RunCorrelationDSL(no companion fixtures) = nil, want error")
	}
	if !strings.Contains(err.Error(), "pass -fixtures") || strings.Contains(err.Error(), "pass FixturesPath") {
		t.Fatalf("RunCorrelationDSL(no companion fixtures) error = %q, want translated 'pass -fixtures'", err.Error())
	}
	if len(rep.Checks) == 0 || !strings.Contains(rep.Checks[0].Error, "pass -fixtures") {
		t.Fatalf("report check error = %+v, want translated 'pass -fixtures'", rep.Checks)
	}
}

func TestRunCorrelationDSLPreservesCanceledContextCause(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep, err := RunCorrelationDSL(ctx, CorrelationDSLOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunCorrelationDSL(canceled context) error = %v, want errors.Is(err, context.Canceled)", err)
	}
	if rep.Passed() {
		t.Fatalf("report = %+v, want a canceled run not to pass", rep)
	}
}
