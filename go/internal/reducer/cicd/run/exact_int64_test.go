// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package run

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
)

// TestReadStoredRowsPreservesExactInt64 proves a numeric artifact_digest
// above 2^53 in a stored correlation payload renders exactly through
// PayloadStr instead of the float64 scientific form a plain json.Unmarshal
// produces, so stored-row targeting keys stay stable.
func TestReadStoredRowsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	fakeDB := &verdictDB{stored: map[string]storedFact{
		"fact-exact": {payload: []byte(`{"artifact_digest":9007199254740993,"image_ref":"img","repository_id":"repo-1"}`)},
	}}
	tx, err := fakeDB.Begin(context.Background())
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	stored, err := readStoredCICDRunCorrelationRows(
		context.Background(), tx, "stored-by-id", []string{"fact-exact"},
	)
	if err != nil {
		t.Fatalf("readStoredCICDRunCorrelationRows() error = %v", err)
	}
	row, ok := stored["fact-exact"]
	if !ok {
		t.Fatalf("stored rows = %v, want fact-exact present", stored)
	}
	if row.artifactDigest != "9007199254740993" {
		t.Fatalf("artifactDigest = %q, want %q", row.artifactDigest, "9007199254740993")
	}
}

// TestWriteWithVerdictExactInt64DigestUnchanged proves the new-row payload
// decode in writeWithVerdict renders a numeric artifact_digest above 2^53
// identically to the stored-row decode: byte-identical payloads hash to
// the same completion digest, so the write is (correctly) not a change.
// Through a float64 decode either side would render 9007199254740992 and
// still match itself, so this also relies on the stored-row exact pin in
// TestReadStoredRowsPreservesExactInt64 to discriminate.
func TestWriteWithVerdictExactInt64DigestUnchanged(t *testing.T) {
	t.Parallel()

	payload := `{"artifact_digest":9007199254740993,"image_ref":"img","repository_id":"repo-1"}`
	d := &verdictDB{stored: map[string]storedFact{
		"fact-exact": {payload: []byte(payload)},
	}}
	w := PostgresCICDRunCorrelationWriter{Beginner: d}
	write := gateWrite("prod")
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	rows := []factwrite.Row{{
		FactID: "fact-exact", ScopeID: write.ScopeID, GenerationID: write.GenerationID,
		FactKind: CICDRunCorrelationFactKind, StableFactKey: "stable-exact",
		CollectorKind: "ci_cd_run", SourceConfidence: facts.SourceConfidenceInferred,
		SourceSystem: write.SourceSystem, SourceFactKey: write.IntentID,
		ObservedAt: now, IngestedAt: now, Payload: payload,
	}}
	changed, _, err := w.writeWithVerdict(context.Background(), write, rows)
	if err != nil {
		t.Fatalf("writeWithVerdict() error = %v", err)
	}
	if changed {
		t.Fatal("writeWithVerdict() changed = true, want false for a byte-identical payload")
	}
	if !d.committed {
		t.Fatal("writeWithVerdict() did not commit, want committed transaction")
	}
}
