// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

const replaceScope = "git-repository-scope:repo-a"

// replaceMixedEvidence yields one resolved edge (repo-a to repo-b) and one
// source repository whose evidence stays below the admission threshold
// (repo-c), so a replace carries both a write row and a retract row.
func replaceMixedEvidence() *fakeEvidenceFactLoader {
	loader := replaceClaimEvidence()
	loader.facts = append(loader.facts, relationships.EvidenceFact{
		EvidenceKind: relationships.EvidenceKindTerraformConfigPath, RelationshipType: relationships.RelDeploysFrom,
		SourceRepoID: "repo-c", TargetRepoID: "repo-d", Confidence: 0.01,
	})
	return loader
}

func captureSlogAt(t *testing.T, level slog.Level) *logging.Buffer {
	t.Helper()
	return logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})
	})
}

// A failed empty-evidence replace keeps its cause reachable through
// errors.Is, so retry and dead-letter classification still sees it.
func TestCrossRepoResolutionEmptyEvidenceReplaceErrorWrapsCause(t *testing.T) {
	t.Parallel()

	replaceErr := errors.New("replace failed")
	writer := &replacingWriter{err: replaceErr}
	handler := CrossRepoRelationshipHandler{EvidenceLoader: &fakeEvidenceFactLoader{}, IntentWriter: writer, Persister: writer}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repository:r_reader", "gen-1"); !errors.Is(err, replaceErr) {
		t.Fatalf("Resolve() error = %v, want it to wrap %v", err, replaceErr)
	}
}

// The main path reports every intent row it handed the writer plus each
// retract row the replace synthesized for a pruned unit, so downstream replay
// (keyed on writes > 0) sees the synthesized retract as a write.
func TestCrossRepoResolutionCountsSynthesizedRetractRowsAsWrites(t *testing.T) {
	t.Parallel()

	writer := &replacingWriter{result: RepoDependencyGenerationReplaceResult{
		ReopenedRetractUnits: []string{"repository:synthesized-unit"},
	}}
	handler := CrossRepoRelationshipHandler{EvidenceLoader: replaceMixedEvidence(), IntentWriter: writer, Persister: writer}
	writes, _, err := handler.ResolveWithDigest(context.Background(), replaceScope, "gen-2")
	if err != nil {
		t.Fatalf("ResolveWithDigest() error = %v", err)
	}
	req := writer.replaces[0]
	if len(req.Rows) == 0 || len(req.RetractRows) == 0 {
		t.Fatalf("replace write rows = %d, retract rows = %d, want both non-empty", len(req.Rows), len(req.RetractRows))
	}
	if want := len(req.RetractRows) + len(req.Rows) + 1; writes != want {
		t.Fatalf("writes = %d, want %d (retract %d + write %d + 1 synthesized)",
			writes, want, len(req.RetractRows), len(req.Rows))
	}
}

// Both replace-failure logs report the count of withheld intents: the retract
// rows plus the write rows, never their difference. Log capture swaps the
// process default logger, so these subtests run sequentially.
func TestCrossRepoResolutionReplaceFailureLogsWithheldIntentCount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		message string
	}{
		{"claim_rejected", fmt.Errorf("lock claimant: %w", reducercontract.ErrExecutionClaimRejected), "cross-repo replace fenced"},
		{"replace_failed", errors.New("replace failed"), "cross-repo activation fenced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlogAt(t, slog.LevelWarn)
			writer := &replacingWriter{err: tc.err}
			handler := CrossRepoRelationshipHandler{EvidenceLoader: replaceMixedEvidence(), IntentWriter: writer, Persister: writer}
			if _, err := handler.Resolve(context.Background(), replaceScope, "gen-2"); !errors.Is(err, tc.err) {
				t.Fatalf("Resolve() error = %v, want %v", err, tc.err)
			}
			req := writer.replaces[0]
			if len(req.RetractRows) == 0 || len(req.Rows) == 0 {
				t.Fatalf("retract rows = %d, write rows = %d, want both non-empty", len(req.RetractRows), len(req.Rows))
			}
			want := fmt.Sprintf("withheld_intent_count=%d", len(req.RetractRows)+len(req.Rows))
			line := logLineContaining(logs.String(), tc.message)
			if !strings.Contains(line, want) {
				t.Fatalf("log line %q, want it to contain %q", line, want)
			}
		})
	}
}

// The pruned-rows log fires when the replace pruned intents, resolved rows, or
// candidates, in any combination, and stays silent when it pruned nothing.
func TestCrossRepoResolutionPrunedRowsLog(t *testing.T) {
	const message = "cross-repo resolution pruned same-generation rows"
	for _, tc := range []struct {
		name   string
		result RepoDependencyGenerationReplaceResult
		want   bool
	}{
		{"nothing_pruned", RepoDependencyGenerationReplaceResult{}, false},
		{"intents_only", RepoDependencyGenerationReplaceResult{PrunedIntents: 1}, true},
		{"resolved_only", RepoDependencyGenerationReplaceResult{PrunedResolved: 1}, true},
		{"candidates_only", RepoDependencyGenerationReplaceResult{PrunedCandidates: 1}, true},
		{"all_pruned", RepoDependencyGenerationReplaceResult{PrunedIntents: 1, PrunedResolved: 1, PrunedCandidates: 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSlogAt(t, slog.LevelInfo)
			writer := &replacingWriter{result: tc.result}
			handler := CrossRepoRelationshipHandler{EvidenceLoader: replaceClaimEvidence(), IntentWriter: writer, Persister: writer}
			if _, err := handler.Resolve(context.Background(), replaceScope, "gen-2"); err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			if got := strings.Contains(logs.String(), message); got != tc.want {
				t.Fatalf("pruned-rows log emitted = %t, want %t; logs = %q", got, tc.want, logs.String())
			}
		})
	}
}

// logLineContaining returns the first log line containing substr, or "".
func logLineContaining(logs, substr string) string {
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}
