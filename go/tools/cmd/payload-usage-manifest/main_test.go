// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/reporoot"

	"github.com/eshu-hq/eshu/go/tools/internal/payloadusage"
)

// repoRoot resolves the repository root via reporoot, so the
// CLI-level tests below exercise the real checked-in reducer/factschema
// directories rather than synthetic fixtures.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := reporoot.Root()
	if err != nil {
		t.Fatalf("reporoot.Root() error = %v", err)
	}
	return root
}

// TestRunGenerateAgainstRealRepoProducesNonTrivialManifest proves the CLI's
// generate mode, run against this repository's real go/internal/reducer and
// pinned eshu-sdk/factschema module, produces valid, non-trivial JSON for at
// least one real fact kind — issue #4573's "runs against the real AWS/IAM/
// security-group handlers ... produces a non-trivial, correct manifest"
// acceptance criterion, exercised through the actual CLI entry point rather
// than only the library's own tests.
func TestRunGenerateAgainstRealRepoProducesNonTrivialManifest(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run([]string{"-repo-root", repoRoot(t), "-mode", "generate"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run() error = %v, stderr = %s", err, stderr.String())
	}

	var manifest struct {
		Kinds []struct {
			FactKind       string `json:"fact_kind"`
			DeclaredFields []any  `json:"declared_fields"`
			UsedFields     []any  `json:"used_fields"`
		} `json:"kinds"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &manifest); err != nil {
		t.Fatalf("generate output is not valid JSON: %v\noutput:\n%s", err, stdout.String())
	}
	if len(manifest.Kinds) != 174 {
		t.Fatalf("len(Kinds) = %d, want 174 (186 prior minus 12 query-only fact kinds whose readers moved out of eshu core when go/internal/query was retired, #13261)", len(manifest.Kinds))
	}

	var foundNonTrivial bool
	for _, k := range manifest.Kinds {
		if len(k.UsedFields) > 3 {
			foundNonTrivial = true
		}
	}
	if !foundNonTrivial {
		t.Error("no fact kind had more than 3 used fields; expected at least one real, non-trivial usage set")
	}
}

// TestRunGateAgainstRealRepoPasses proves the CLI's gate mode is currently
// green against the real repository state and prints a summary line, not
// just an empty success.
func TestRunGateAgainstRealRepoPasses(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run([]string{"-repo-root", repoRoot(t), "-mode", "gate"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run() error = %v, stdout = %s, stderr = %s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "no undeclared field usage found") {
		t.Errorf("gate stdout = %q, want a summary line reporting clean status", stdout.String())
	}
}

// TestRunGateFailsOnUndeclaredField proves the CLI-level gate mode fails and
// prints the specific handler/kind/field when a checked-in schema is missing
// a field a real handler reads. This exercises the exact scenario issue
// #4573 requires as the failing-first fixture, but through the CLI's -mode
// gate flag rather than the library API directly (see
// go/tools/cmd/payload-usage-manifest/payload_usage_manifest_test.go and
// go/tools/internal/payloadusage/load_test.go for the library-level equivalents).
func TestRunGateFailsOnUndeclaredField(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	modDir, err := payloadusage.ResolveFactschemaDir(root)
	if err != nil {
		t.Fatalf("ResolveFactschemaDir() error = %v", err)
	}
	schemaSrc := filepath.Join(modDir, "schema")
	tmpSchemaDir := t.TempDir()
	copySchemaDir(t, schemaSrc, tmpSchemaDir)

	// Break the aws_resource schema: drop the "resource_type" property that
	// every migrated aws_resource consumer reads via resource.ResourceType.
	brokenPath := filepath.Join(tmpSchemaDir, "aws_resource.v1.schema.json")
	breakSchemaField(t, brokenPath, "resource_type")

	var stdout, stderr bytes.Buffer
	err = run([]string{
		"-repo-root", root,
		"-schema-dir", tmpSchemaDir,
		"-mode", "gate",
	}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("run() error = nil, want a gate failure; stdout = %s", stdout.String())
	}
	out := stdout.String()
	for _, want := range []string{"FactKindAWSResource", "ResourceType", "aws_resource_materialization.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("gate failure output = %q, want it to contain %q", out, want)
		}
	}
	if !strings.Contains(err.Error(), "contract violation(s) found") {
		t.Errorf("gate failure err = %q, want category-neutral closing error", err.Error())
	}
}

// TestRunGateFailsOnCorrelationPackViolationWithNeutralSummary proves a
// correlation-pack contract failure reports a category-neutral closing error
// rather than claiming a Go handler read an undeclared field.
func TestRunGateFailsOnCorrelationPackViolationWithNeutralSummary(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	bundledPath := filepath.Join(root, "go", "internal", "correlation", "pack", "bundled", "aws", "s3_logs_to.yaml")
	raw, err := os.ReadFile(bundledPath)
	if err != nil {
		t.Fatalf("read bundled pack: %v", err)
	}
	tmpPacks := t.TempDir()
	broken := strings.ReplaceAll(string(raw), "fact.attributes.logging_target_bucket", "fact.attributes.logging_target_bucket_typo")
	if err := os.WriteFile(filepath.Join(tmpPacks, "s3_logs_to.yaml"), []byte(broken), 0o600); err != nil {
		t.Fatalf("write broken pack: %v", err)
	}

	var stdout, stderr bytes.Buffer
	err = run([]string{
		"-repo-root", root,
		"-packs-dir", tmpPacks,
		"-mode", "gate",
	}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("run() error = nil, want a gate failure; stdout = %s", stdout.String())
	}
	if !strings.Contains(err.Error(), "contract violation(s) found") {
		t.Errorf("gate failure err = %q, want category-neutral closing error", err.Error())
	}
	if strings.Contains(err.Error(), "handler(s) read a payload field") {
		t.Errorf("gate failure err = %q, must not blame Go handlers for a pack violation", err.Error())
	}
}

// TestRunHelpDocumentsModes proves -help documents both modes, per the
// factschema-diff --help precedent this command mirrors.
func TestRunHelpDocumentsModes(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run([]string{"-help"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("run([-help]) error = nil, want flag.ErrHelp")
	}
	helpOut := stderr.String()
	for _, want := range []string{"generate", "gate", "Contract System v1", "loader-dir", "relationships-dir", "replay-dir"} {
		if !strings.Contains(helpOut, want) {
			t.Errorf("-help output = %q, want it to mention %q", helpOut, want)
		}
	}
}

func copySchemaDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read schema src dir: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, entry.Name())) //nolint:gosec // test fixture, path from os.ReadDir of a fixed src dir.
		if err != nil {
			t.Fatalf("read schema file %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dst, entry.Name()), data, 0o600); err != nil {
			t.Fatalf("write schema file %s: %v", entry.Name(), err)
		}
	}
}

// breakSchemaField removes fieldName from a JSON Schema file's "properties"
// and "required" arrays in place, simulating a schema that regressed behind
// a handler that still reads the field.
func breakSchemaField(t *testing.T, path, fieldName string) {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // test fixture, path built from a t.TempDir() copy.
	if err != nil {
		t.Fatalf("read schema %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse schema %s: %v", path, err)
	}
	if props, ok := doc["properties"].(map[string]any); ok {
		delete(props, fieldName)
	}
	if required, ok := doc["required"].([]any); ok {
		var kept []any
		for _, r := range required {
			if s, ok := r.(string); ok && s == fieldName {
				continue
			}
			kept = append(kept, r)
		}
		doc["required"] = kept
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("encode broken schema: %v", err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write broken schema %s: %v", path, err)
	}
}
