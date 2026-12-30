// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compound

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type recordingToxicComboWriter struct {
	signals         []HostRiskInput
	readErr         error
	writeErr        error
	retractErr      error
	retractScopeErr error
	calls           []string
	readHostUIDs    []string
	writtenRows     []map[string]any
	retractScopes   []string
	retractGen      string
	retractScopeIDs []string
}

func (w *recordingToxicComboWriter) ReadHostRiskSignals(_ context.Context, hostUIDs []string) ([]HostRiskInput, error) {
	w.calls = append(w.calls, "read")
	w.readHostUIDs = append([]string(nil), hostUIDs...)
	if w.readErr != nil {
		return nil, w.readErr
	}
	return w.signals, nil
}

func (w *recordingToxicComboWriter) WriteToxicCombinationFindings(
	_ context.Context,
	rows []map[string]any,
	_, _, _ string,
) error {
	w.calls = append(w.calls, "write")
	w.writtenRows = append(w.writtenRows, rows...)
	return w.writeErr
}

func (w *recordingToxicComboWriter) RetractToxicCombinationFindings(
	_ context.Context,
	scopeIDs []string,
	generationID, _ string,
) error {
	w.calls = append(w.calls, "retract_gen")
	w.retractScopes = append([]string(nil), scopeIDs...)
	w.retractGen = generationID
	return w.retractErr
}

func (w *recordingToxicComboWriter) RetractScopeToxicCombinationFindings(
	_ context.Context,
	scopeIDs []string,
	_ string,
) error {
	w.calls = append(w.calls, "retract_scope")
	w.retractScopeIDs = append([]string(nil), scopeIDs...)
	return w.retractScopeErr
}

func riskySignalFixture() HostRiskInput {
	return HostRiskInput{
		UID:                "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
		ResourceID:         "i-1",
		Name:               "web-1",
		AccountID:          "111122223333",
		Region:             "us-east-1",
		IMDSv2Required:     boolPtr(false),
		PublicIPAssociated: boolPtr(true),
		BroadIAMGrants:     []BroadIAMGrant{{RoleUID: "role-1", WildcardTier: "full_admin"}},
	}
}

func TestCommitToxicCombinations_CrossGenVsSameGenAndLogging(t *testing.T) {
	logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	})

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	t.Run("nil writer is safe no-op", func(t *testing.T) {
		if err := CommitToxicCombinations(context.Background(), nil, "scope-1", "gen-1", false, false, []string{"h1"}, now); err != nil {
			t.Fatalf("nil writer error = %v", err)
		}
	})

	t.Run("cross-gen writes before retract when skipRetract=false", func(t *testing.T) {
		w := &recordingToxicComboWriter{signals: []HostRiskInput{riskySignalFixture()}}
		err := CommitToxicCombinations(context.Background(), w, "scope-a", "gen-2", false, false, []string{"aws:111122223333:us-east-1:aws_ec2_instance:i-1"}, now)
		if err != nil {
			t.Fatalf("CommitToxicCombinations() error = %v", err)
		}
		wantCalls := []string{"read", "write", "retract_gen"}
		if !slices.Equal(w.calls, wantCalls) {
			t.Fatalf("calls = %v, want %v", w.calls, wantCalls)
		}
		if len(w.writtenRows) != 1 || w.retractGen != "gen-2" {
			t.Fatalf("written=%d retractGen=%q", len(w.writtenRows), w.retractGen)
		}
	})

	t.Run("same-gen refresh retracts scope BEFORE write", func(t *testing.T) {
		w := &recordingToxicComboWriter{signals: []HostRiskInput{riskySignalFixture()}}
		err := CommitToxicCombinations(context.Background(), w, "scope-a", "gen-2", false, true, []string{"aws:111122223333:us-east-1:aws_ec2_instance:i-1"}, now)
		if err != nil {
			t.Fatalf("CommitToxicCombinations() error = %v", err)
		}
		wantCalls := []string{"retract_scope", "read", "write"}
		if !slices.Equal(w.calls, wantCalls) {
			t.Fatalf("calls = %v, want %v", w.calls, wantCalls)
		}
	})

	t.Run("skipRetract=true skips retract even with zero hosts", func(t *testing.T) {
		w := &recordingToxicComboWriter{}
		err := CommitToxicCombinations(context.Background(), w, "scope-a", "gen-1", true, false, nil, now)
		if err != nil {
			t.Fatalf("CommitToxicCombinations() error = %v", err)
		}
		if len(w.calls) != 0 {
			t.Fatalf("expected 0 calls when skipRetract=true and empty hosts, got %v", w.calls)
		}
	})

	t.Run("cross-gen writes distinct scoped finding UIDs across scopes for same host", func(t *testing.T) {
		wA := &recordingToxicComboWriter{signals: []HostRiskInput{riskySignalFixture()}}
		wB := &recordingToxicComboWriter{signals: []HostRiskInput{riskySignalFixture()}}
		hostUID := "aws:111122223333:us-east-1:aws_ec2_instance:i-1"
		if err := CommitToxicCombinations(context.Background(), wA, "scope-a", "gen-1", false, false, []string{hostUID}, now); err != nil {
			t.Fatalf("CommitToxicCombinations(scope-a) error = %v", err)
		}
		if err := CommitToxicCombinations(context.Background(), wB, "scope-b", "gen-1", false, false, []string{hostUID}, now); err != nil {
			t.Fatalf("CommitToxicCombinations(scope-b) error = %v", err)
		}
		if len(wA.writtenRows) != 1 || len(wB.writtenRows) != 1 {
			t.Fatalf("expected 1 written finding per scope, got %d/%d", len(wA.writtenRows), len(wB.writtenRows))
		}
		if wA.writtenRows[0]["uid"] == wB.writtenRows[0]["uid"] {
			t.Fatalf("expected distinct scoped finding UIDs, both got %v", wA.writtenRows[0]["uid"])
		}
	})

	t.Run("propagates wrapped reader error", func(t *testing.T) {
		boom := errors.New("boom-read")
		w := &recordingToxicComboWriter{readErr: boom}
		err := CommitToxicCombinations(context.Background(), w, "scope-a", "gen-1", false, false, []string{"h1"}, now)
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want wrapped %v", err, boom)
		}
	})

	if !strings.Contains(logs.String(), "toxic combination phase 3 completed") {
		t.Fatalf("expected completion structured log, got %q", logs.String())
	}
}
