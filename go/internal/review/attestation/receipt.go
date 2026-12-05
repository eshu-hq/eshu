// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// SchemaVersion is the only receipt schema this package reads and writes.
const SchemaVersion = "eshu.review-attestation.v1"

// Receipt is the schema v1 record of one reviewed state. The field order is the
// JSON key order on disk and must not change; a new field is a new schema.
type Receipt struct {
	SchemaVersion     string `json:"schema_version"`
	CapturedAt        string `json:"captured_at"`
	RepositorySHA256  string `json:"repository_sha256"`
	WorktreeSHA256    string `json:"worktree_sha256"`
	BaseRef           string `json:"base_ref"`
	BaseCommit        string `json:"base_commit"`
	BaseTree          string `json:"base_tree"`
	MergeBase         string `json:"merge_base"`
	HeadRef           string `json:"head_ref"`
	HeadCommit        string `json:"head_commit"`
	HeadTree          string `json:"head_tree"`
	BinaryDiffSHA256  string `json:"binary_diff_sha256"`
	RawDiffSHA256     string `json:"raw_diff_sha256"`
	CommitRangeSHA256 string `json:"commit_range_sha256"`
	StatusSHA256      string `json:"status_sha256"`
	SubmodulesSHA256  string `json:"submodules_sha256"`
	ClaimsSHA256      string `json:"claims_sha256"`
	ReviewPacketSHA   string `json:"review_packet_sha256"`
	VerdictSHA256     string `json:"verdict_sha256"`
	WorktreeClean     bool   `json:"worktree_clean"`
}

// MissingReceiptError reports that no receipt exists at Path.
type MissingReceiptError struct {
	Path string
}

// Error names the path where a receipt was expected.
func (e *MissingReceiptError) Error() string {
	return fmt.Sprintf("no receipt at %s", e.Path)
}

// MismatchError reports the first binding that differs between a stored receipt
// and the current state.
type MismatchError struct {
	Field  string
	Before string
	After  string
}

// Error names the changed binding and what the review does next.
func (e *MismatchError) Error() string {
	return fmt.Sprintf("%s changed (%s -> %s), so the receipt is void and eshu-code-review names the review that follows", e.Field, ShortHash(e.Before), ShortHash(e.After))
}

// ReadReceipt decodes the receipt at path. A missing file is a
// *MissingReceiptError; unknown fields and other schemas are rejected.
func ReadReceipt(path string) (Receipt, error) {
	// #nosec G304,G703 -- the receipt path is the operator's own default or
	// explicit choice; this only reads and decodes it.
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Receipt{}, &MissingReceiptError{Path: path}
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("read review receipt: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var receipt Receipt
	if err := decoder.Decode(&receipt); err != nil {
		return Receipt{}, fmt.Errorf("decode review receipt: %w", err)
	}
	if receipt.SchemaVersion != SchemaVersion {
		return Receipt{}, fmt.Errorf("unsupported review receipt schema %q", receipt.SchemaVersion)
	}
	return receipt, nil
}

// WriteReceipt publishes the receipt atomically with mode 0600, creating the
// parent directory with mode 0700.
func WriteReceipt(path string, receipt Receipt) error {
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return fmt.Errorf("encode review receipt: %w", err)
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	// #nosec G703 -- the receipt path is the operator's own default or explicit
	// choice; mode 0700 limits a newly created directory to that operator.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create review receipt directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".review-attestation-*")
	if err != nil {
		return fmt.Errorf("create review receipt: %w", err)
	}
	tmpName := tmp.Name()
	// #nosec G703 -- tmpName is returned by os.CreateTemp in the receipt
	// directory, not constructed from untrusted input.
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod review receipt: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write review receipt: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close review receipt: %w", err)
	}
	// #nosec G703 -- source is the CreateTemp result; rename publishes atomically.
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("publish review receipt: %w", err)
	}
	return nil
}

// FirstChange returns the first binding that differs between a stored receipt
// and the current one, or nil when every binding matches. The order is the
// order the fields appear in the schema.
func FirstChange(stored, current Receipt) *MismatchError {
	fields := []struct {
		name   string
		before string
		after  string
	}{
		{"repository_sha256", stored.RepositorySHA256, current.RepositorySHA256},
		{"worktree_sha256", stored.WorktreeSHA256, current.WorktreeSHA256},
		{"base_ref", stored.BaseRef, current.BaseRef},
		{"base_commit", stored.BaseCommit, current.BaseCommit},
		{"base_tree", stored.BaseTree, current.BaseTree},
		{"merge_base", stored.MergeBase, current.MergeBase},
		{"head_ref", stored.HeadRef, current.HeadRef},
		{"head_commit", stored.HeadCommit, current.HeadCommit},
		{"head_tree", stored.HeadTree, current.HeadTree},
		{"binary_diff_sha256", stored.BinaryDiffSHA256, current.BinaryDiffSHA256},
		{"raw_diff_sha256", stored.RawDiffSHA256, current.RawDiffSHA256},
		{"commit_range_sha256", stored.CommitRangeSHA256, current.CommitRangeSHA256},
		{"status_sha256", stored.StatusSHA256, current.StatusSHA256},
		{"submodules_sha256", stored.SubmodulesSHA256, current.SubmodulesSHA256},
		{"claims_sha256", stored.ClaimsSHA256, current.ClaimsSHA256},
		{"review_packet_sha256", stored.ReviewPacketSHA, current.ReviewPacketSHA},
		{"verdict_sha256", stored.VerdictSHA256, current.VerdictSHA256},
	}
	for _, field := range fields {
		if field.before != field.after {
			return &MismatchError{Field: field.name, Before: field.before, After: field.after}
		}
	}
	return nil
}

// HashFile returns the hex SHA-256 of the file at path.
func HashFile(path string) (string, error) {
	// #nosec G304 -- the operator selects each reviewed input; this only reads
	// and hashes it.
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return hashBytes(raw), nil
}

func hashBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ShortHash shortens a commit hash to 12 characters for a message and leaves a
// shorter value alone.
func ShortHash(value string) string {
	if len(value) > 12 {
		return value[:12]
	}
	return value
}

var errDirtyWorktree = errors.New("working tree is not clean; a semantic review cannot bind mutable bytes")
