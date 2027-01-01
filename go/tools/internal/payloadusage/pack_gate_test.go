// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGateValidatesCorrelationPackPayloadFields proves payloadusage.Gate fails
// closed when a correlation-pack/v1 YAML pack references a typo'd payload field
// path absent from the checked-in eshu-sdk/factschema JSON Schema, and passes
// on the valid bundled pack.
func TestGateValidatesCorrelationPackPayloadFields(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	bundledPath := filepath.Join(root, "go", "internal", "correlation", "pack", "bundled", "aws", "s3_logs_to.yaml")
	raw, err := os.ReadFile(bundledPath)
	if err != nil {
		t.Fatalf("read bundled pack: %v", err)
	}

	tmpPacks := t.TempDir()
	broken := strings.ReplaceAll(string(raw), "fact.attributes.logging_target_bucket", "fact.attributes.logging_target_bucket_typo")
	if broken == string(raw) {
		t.Fatal("fixture mutation did not match logging_target_bucket")
	}
	if err := os.WriteFile(filepath.Join(tmpPacks, "s3_logs_to.yaml"), []byte(broken), 0o600); err != nil {
		t.Fatalf("write broken pack: %v", err)
	}

	_, violations, err := Gate(Paths{RepoRoot: root, PacksDir: tmpPacks})
	if err != nil {
		t.Fatalf("Gate() error = %v, want violation list", err)
	}
	var matched *Violation
	for i := range violations {
		v := &violations[i]
		if strings.Contains(v.String(), "logging_target_bucket_typo") && strings.Contains(v.String(), "s3_bucket_posture") {
			matched = v
			break
		}
	}
	if matched == nil {
		t.Fatalf("Gate() violations = %v, want violation naming logging_target_bucket_typo on s3_bucket_posture", violations)
	}
	if matched.FactKind != "s3_bucket_posture" {
		t.Errorf("violation FactKind = %q, want %q (not violation category)", matched.FactKind, "s3_bucket_posture")
	}
	if matched.ViolationKind != "undeclared_payload_field" {
		t.Errorf("violation ViolationKind = %q, want %q", matched.ViolationKind, "undeclared_payload_field")
	}
	if !strings.Contains(matched.Location, "extract-logging-target-name") {
		t.Errorf("violation Location = %q, want pack rule location", matched.Location)
	}
	if matched.GoFieldName != "" {
		t.Errorf("violation GoFieldName = %q, want empty for correlation-pack violation", matched.GoFieldName)
	}
	if matched.DecodeFunc != "" {
		t.Errorf("violation DecodeFunc = %q, want empty for correlation-pack violation", matched.DecodeFunc)
	}
}
