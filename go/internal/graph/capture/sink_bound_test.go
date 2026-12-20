// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capture

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/backendconformance"
)

// TestSinkEnforcesMaxBytes pins the bounded-file contract (#12106): once
// the next record would push the recording past its byte cap, Append
// fails with ErrRecordingTooLarge instead of silently filling disk, the
// file never exceeds the cap, and Close surfaces the same error.
func TestSinkEnforcesMaxBytes(t *testing.T) {
	dir := t.TempDir()
	record := backendconformance.DifferentialRecord{
		Fingerprint: backendconformance.DifferentialFingerprint{Statement: "MATCH (n:Repository) RETURN n", Parameters: "null"},
		Backend:     "neo4j",
		RowCount:    2,
		Digest:      "aaa",
	}
	// Cap at one and a half encoded lines: the first record fits, the
	// second would cross the cap.
	line, err := json.Marshal(storedRecord{Record: record})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	capBytes := int64(len(line)+1) * 3 / 2
	sink, err := OpenDirWithMaxBytes(dir, "neo4j", "bound-test", capBytes)
	if err != nil {
		t.Fatalf("OpenDirWithMaxBytes() error = %v", err)
	}
	if err := sink.Append(record); err != nil {
		t.Fatalf("first Append() error = %v, want nil under the cap", err)
	}
	err = sink.Append(record)
	if !errors.Is(err, ErrRecordingTooLarge) {
		t.Fatalf("second Append() error = %v, want ErrRecordingTooLarge", err)
	}
	// Further appends keep failing closed with the same error.
	if err := sink.Append(record); !errors.Is(err, ErrRecordingTooLarge) {
		t.Fatalf("third Append() error = %v, want ErrRecordingTooLarge", err)
	}
	matches, globErr := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if globErr != nil {
		t.Fatalf("Glob() error = %v", globErr)
	}
	if len(matches) != 1 {
		t.Fatalf("Glob() files = %v, want one recording", matches)
	}
	info, statErr := os.Stat(matches[0])
	if statErr != nil {
		t.Fatalf("Stat() error = %v", statErr)
	}
	if info.Size() > capBytes {
		t.Fatalf("recording size = %d bytes, want <= cap %d", info.Size(), capBytes)
	}
	if err := sink.Close(); !errors.Is(err, ErrRecordingTooLarge) {
		t.Fatalf("Close() error = %v, want ErrRecordingTooLarge surfaced", err)
	}
	// The one admitted record still loads back: the cap truncates the
	// tail, it does not corrupt what fit.
	byBackend, loadErr := LoadDir(dir)
	if loadErr != nil {
		t.Fatalf("LoadDir() error = %v", loadErr)
	}
	if got := len(byBackend["neo4j"]); got != 1 {
		t.Fatalf("LoadDir() neo4j records = %d, want the 1 admitted record", got)
	}
}

// TestSinkDefaultCapIsBounded pins that the plain OpenDir path carries a
// finite default cap, so no caller can record unbounded by accident.
func TestSinkDefaultCapIsBounded(t *testing.T) {
	if DefaultMaxRecordingBytes <= 0 {
		t.Fatalf("DefaultMaxRecordingBytes = %d, want a positive bound", DefaultMaxRecordingBytes)
	}
	sink, err := OpenDir(t.TempDir(), "neo4j", "bound-test")
	if err != nil {
		t.Fatalf("OpenDir() error = %v", err)
	}
	if got := sink.MaxBytes(); got != DefaultMaxRecordingBytes {
		t.Fatalf("MaxBytes() = %d, want default %d", got, DefaultMaxRecordingBytes)
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
