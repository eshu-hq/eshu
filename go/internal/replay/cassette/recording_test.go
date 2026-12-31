// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cassette_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
)

// TestCommittedRecordingLoadsAndReplays proves a pseudonymized recording
// round-trips through LoadFile and replays every scope and fact through
// cassette.Source, preserving PseudonymKeyFingerprint, and that the committed
// digest-pinned vulnerability recording loads and replays cleanly.
func TestCommittedRecordingLoadsAndReplays(t *testing.T) {
	t.Parallel()

	payload, ok := fixturepack.ValidPayload("aws_resource")
	if !ok {
		t.Fatal("fixturepack missing valid payload for aws_resource")
	}
	observed := time.Date(2026, 6, 25, 0, 0, 0, 0, time.UTC)
	recorded := cassette.File{
		Collector:               "aws_cloud",
		SchemaVersion:           cassette.SchemaVersionV1,
		PseudonymKeyFingerprint: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Scopes: []cassette.Scope{
			{
				ScopeID:       "aws:123456789012:us-east-1",
				SourceSystem:  "aws_cloud",
				ScopeKind:     "cloud_account_region",
				CollectorKind: "aws_cloud",
				GenerationID:  "recorded-aws-gen1",
				ObservedAt:    observed,
				Facts: []cassette.Fact{
					{
						FactKind:         "aws_resource",
						StableFactKey:    "aws:123456789012:us-east-1:resource:1",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "aws_cloud",
						FencingToken:     1,
						SourceConfidence: "observed",
						Payload:          payload,
					},
					{
						FactKind:         "aws_resource",
						StableFactKey:    "aws:123456789012:us-east-1:resource:2",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "aws_cloud",
						FencingToken:     1,
						SourceConfidence: "observed",
						Payload:          payload,
					},
				},
			},
			{
				ScopeID:       "aws:123456789012:us-west-2",
				SourceSystem:  "aws_cloud",
				ScopeKind:     "cloud_account_region",
				CollectorKind: "aws_cloud",
				GenerationID:  "recorded-aws-gen2",
				ObservedAt:    observed,
				Facts: []cassette.Fact{
					{
						FactKind:         "aws_resource",
						StableFactKey:    "aws:123456789012:us-west-2:resource:1",
						SchemaVersion:    "1.0.0",
						CollectorKind:    "aws_cloud",
						FencingToken:     1,
						SourceConfidence: "observed",
						Payload:          payload,
					},
				},
			},
		},
	}

	raw, err := json.Marshal(recorded)
	if err != nil {
		t.Fatalf("marshal recorded cassette: %v", err)
	}
	path := filepath.Join(t.TempDir(), "recorded-pseudonymized.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write recorded cassette: %v", err)
	}

	file, err := cassette.LoadFile(path)
	if err != nil {
		t.Fatalf("load recording: %v", err)
	}
	if file.PseudonymKeyFingerprint != recorded.PseudonymKeyFingerprint {
		t.Fatalf("PseudonymKeyFingerprint = %q, want %q", file.PseudonymKeyFingerprint, recorded.PseudonymKeyFingerprint)
	}
	assertCassetteReplaysExactCounts(t, path, len(recorded.Scopes), 3)

	// Also verify the committed digest-pinned vulnerability recording loads
	// and replays cleanly end to end.
	pinnedPath := filepath.Join("..", "..", "..", "..", "testdata", "cassettes", "vulnerabilityintelligence", "vuln-collector-nvd.json")
	pinnedFile, err := cassette.LoadFile(pinnedPath)
	if err != nil {
		t.Fatalf("load pinned recording %s: %v", pinnedPath, err)
	}
	wantPinnedFacts := 0
	for _, scope := range pinnedFile.Scopes {
		wantPinnedFacts += len(scope.Facts)
	}
	if len(pinnedFile.Scopes) == 0 || wantPinnedFacts == 0 {
		t.Fatalf("pinned recording %s had %d scopes and %d facts, want non-empty", pinnedPath, len(pinnedFile.Scopes), wantPinnedFacts)
	}
	assertCassetteReplaysExactCounts(t, pinnedPath, len(pinnedFile.Scopes), wantPinnedFacts)
}

func assertCassetteReplaysExactCounts(t *testing.T, path string, wantScopes, wantFacts int) {
	t.Helper()

	src, err := cassette.NewSource(path)
	if err != nil {
		t.Fatalf("new source %s: %v", path, err)
	}
	replayed, replayedFacts := 0, 0
	for {
		gen, ok, err := src.Next(t.Context())
		if err != nil {
			t.Fatalf("replay %s: %v", path, err)
		}
		if !ok {
			break
		}
		replayed++
		for range gen.Facts {
			replayedFacts++
		}
		if replayed > wantScopes {
			break
		}
	}
	if replayed != wantScopes || replayedFacts != wantFacts {
		t.Fatalf("%s: replayed %d scopes and %d facts, want %d scopes and %d facts", path, replayed, replayedFacts, wantScopes, wantFacts)
	}
}
