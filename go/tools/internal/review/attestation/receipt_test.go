// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReceiptSchemaV1KeyOrderIsStable pins the v1 JSON key order. Moving the
// receipt type must not change a single byte of what capture writes.
func TestReceiptSchemaV1KeyOrderIsStable(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(Receipt{SchemaVersion: SchemaVersion})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var ordered []string
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	if _, err := decoder.Token(); err != nil {
		t.Fatalf("open object: %v", err)
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			t.Fatalf("key: %v", err)
		}
		ordered = append(ordered, key.(string))
		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			t.Fatalf("value: %v", err)
		}
	}
	want := []string{
		"schema_version", "captured_at", "repository_sha256", "worktree_sha256",
		"base_ref", "base_commit", "base_tree", "merge_base", "head_ref",
		"head_commit", "head_tree", "binary_diff_sha256", "raw_diff_sha256",
		"commit_range_sha256", "status_sha256", "submodules_sha256",
		"claims_sha256", "review_packet_sha256", "verdict_sha256", "worktree_clean",
	}
	if strings.Join(ordered, ",") != strings.Join(want, ",") {
		t.Fatalf("v1 key order drifted:\n got %v\nwant %v", ordered, want)
	}
	if SchemaVersion != "eshu.review-attestation.v1" {
		t.Fatalf("SchemaVersion = %q", SchemaVersion)
	}
}

func TestReadReceiptReportsAMissingFileWithItsPath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nope", "receipt.json")

	_, err := ReadReceipt(path)
	var missing *MissingReceiptError
	if !errors.As(err, &missing) {
		t.Fatalf("error = %v, want *MissingReceiptError", err)
	}
	if missing.Path != path || !strings.Contains(err.Error(), path) {
		t.Fatalf("error must name %q: %v", path, err)
	}
}

func TestReadReceiptRejectsUnknownFieldsAndOtherSchemas(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	unknown := filepath.Join(dir, "unknown.json")
	writeFile(t, unknown, `{"schema_version":"eshu.review-attestation.v1","extra":1}`)
	if _, err := ReadReceipt(unknown); err == nil {
		t.Fatal("unknown field must be rejected")
	}
	other := filepath.Join(dir, "other.json")
	writeFile(t, other, `{"schema_version":"eshu.review-attestation.v2"}`)
	if _, err := ReadReceipt(other); err == nil || !strings.Contains(err.Error(), "unsupported review receipt schema") {
		t.Fatalf("other schema error = %v", err)
	}
}

func TestWriteReceiptIsPrivateAndRoundTrips(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a", "b", "receipt.json")
	want := Receipt{SchemaVersion: SchemaVersion, HeadCommit: "abc", WorktreeClean: true}

	if err := WriteReceipt(path, want); err != nil {
		t.Fatalf("WriteReceipt: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("stat = %v, %v; want mode 600", info, err)
	}
	got, err := ReadReceipt(path)
	if err != nil || got != want {
		t.Fatalf("round trip = %+v, %v; want %+v", got, err, want)
	}
}
