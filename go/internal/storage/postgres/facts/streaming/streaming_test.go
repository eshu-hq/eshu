// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package streaming

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestFactIDOwnerConflictErrorAndRecord(t *testing.T) {
	t.Parallel()

	conflicts := []FactIDOwnerConflict{
		{
			FactID:               "fact-1",
			FactKind:             "repository",
			IncomingScopeID:      "scope-a",
			IncomingGenerationID: "gen-1",
			StoredScopeID:        "scope-b",
			StoredGenerationID:   "gen-0",
		},
		{
			FactID:               "fact-2",
			FactKind:             "file",
			IncomingScopeID:      "scope-a",
			IncomingGenerationID: "gen-2",
			StoredScopeID:        "scope-a",
			StoredGenerationID:   "gen-1",
		},
	}

	err := NewFactIDOwnerConflictError("scope-a", "gen-2", conflicts)
	if err.Count != 2 {
		t.Fatalf("Count = %d, want 2", err.Count)
	}
	if err.ByReason[telemetry.FactIDOwnerConflictReasonScope] != 1 {
		t.Fatalf("scope conflict count = %d, want 1", err.ByReason[telemetry.FactIDOwnerConflictReasonScope])
	}
	if err.ByReason[telemetry.FactIDOwnerConflictReasonGeneration] != 1 {
		t.Fatalf("generation conflict count = %d, want 1", err.ByReason[telemetry.FactIDOwnerConflictReasonGeneration])
	}
	if !strings.Contains(err.Error(), `first fact "fact-1"`) {
		t.Fatalf("Error() = %q, want first conflict fact ID", err.Error())
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	RecordFactIDOwnerConflict(context.Background(), nil, logger, "git", err)
	if !strings.Contains(buf.String(), "fact_id_owner_conflict") {
		t.Fatalf("log output %q missing conflict marker", buf.String())
	}
}

func TestGuardedFactValuesForNormalizationAndDomainError(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "fact-norm",
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      "file",
		StableFactKey: "file:a.go",
		SourceRef: facts.Ref{
			SourceSystem: "git",
			FactKey:      "a.go",
		},
		Payload: map[string]any{"relative_path": "a.go"},
	}

	got, err := GuardedFactValuesFor(env)
	if err != nil {
		t.Fatalf("GuardedFactValuesFor(valid) error = %v", err)
	}
	if got.SchemaVersion != "0.0.0" || got.CollectorKind != "git" || got.SourceConfidence != "unknown" {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if got.DomainFamily != "code" {
		t.Fatalf("DomainFamily = %q, want code", got.DomainFamily)
	}

	bad := env
	bad.FactKind = "unknown_unregistered_fact_kind"
	if _, err := GuardedFactValuesFor(bad); err == nil {
		t.Fatal("GuardedFactValuesFor(unknown kind) error = nil, want error")
	}
}
