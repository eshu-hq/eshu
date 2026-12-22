// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Generation-ID observed_at pin (#10823 S3, proof-only).
//
// The git collector's generation_id must turn on the observation instant:
// two snapshots of the same repository taken 1ns apart are different
// generations, so a later observation can never reuse an earlier
// generation's identity (and its resolved rows can never be mistaken for
// the earlier set). The chain is resolveRepositories, which derives the
// run's sourceRunID from batch.ObservedAt (RFC3339Nano, so nanoseconds
// survive), and buildGeneration, which derives GenerationID from that
// source_run_id. buildGeneration also receives observedAt directly and
// stamps it on the generation, but the ID sensitivity flows through the
// source run ID — this test drives the real two-step production chain so a
// change that drops observed_at from either step fails here.

// generationIDForObservedAt runs the production chain for one repository
// observed at observedAt and returns the resulting generation_id.
func generationIDForObservedAt(t *testing.T, source *GitSource, repoPath string, observedAt time.Time) string {
	t.Helper()
	_, _, sourceRunID, err := source.resolveRepositories(SelectionBatch{
		ObservedAt:   observedAt,
		Repositories: []SelectedRepository{{RepoPath: repoPath}},
	})
	if err != nil {
		t.Fatalf("resolveRepositories(%v): %v", observedAt, err)
	}
	generation := buildGeneration("git:s3-observed-at", sourceRunID, repoPath, observedAt, "", "", false)
	if generation.ObservedAt != observedAt {
		t.Fatalf("buildGeneration stamped ObservedAt=%v, want the observedAt it was passed (%v)",
			generation.ObservedAt, observedAt)
	}
	return generation.GenerationID
}

func TestGitGenerationIDTurnsOnObservedAtNanosecond(t *testing.T) {
	t.Parallel()

	repoPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoPath, "README.md"), []byte("# s3\n"), 0o600); err != nil {
		t.Fatalf("seed repository file: %v", err)
	}
	source := &GitSource{Component: "git-collector"}
	base := time.Date(2026, 11, 17, 12, 0, 0, 123456789, time.UTC)

	same := generationIDForObservedAt(t, source, repoPath, base)
	if again := generationIDForObservedAt(t, source, repoPath, base); again != same {
		t.Fatalf("same observed_at produced different generation_ids: %q vs %q (the ID must stay deterministic)", same, again)
	}
	shifted := generationIDForObservedAt(t, source, repoPath, base.Add(1*time.Nanosecond))
	if shifted == same {
		t.Fatalf("observed_at + 1ns produced the same generation_id %q; observed_at must turn the ID", same)
	}
	if earlier := generationIDForObservedAt(t, source, repoPath, base.Add(-1*time.Nanosecond)); earlier == same || earlier == shifted {
		t.Fatalf("observed_at - 1ns produced %q, want distinct from both %q and %q", earlier, same, shifted)
	}
}

// TestGitGenerationIDObservedAtWiring pins the production wiring the
// dynamic proof depends on: resolveRepositories formats batch.ObservedAt
// at nanosecond precision into the source run ID, and buildGeneration
// derives GenerationID from that source_run_id. A refactor that drops
// either link fails here even before the dynamic test's verdict matters.
func TestGitGenerationIDObservedAtWiring(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	src, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "source_processing.go"))
	if err != nil {
		t.Fatalf("read source_processing.go: %v", err)
	}
	for _, want := range []string{
		`"observed_at":           batch.ObservedAt.UTC().Format(time.RFC3339Nano)`,
		`"source_run_id": sourceRunID`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("source_processing.go lost %q; generation_id may no longer turn on observed_at", want)
		}
	}

	builder, err := os.ReadFile(filepath.Join(filepath.Dir(thisFile), "fact_builder.go"))
	if err != nil {
		t.Fatalf("read fact_builder.go: %v", err)
	}
	// buildStreamingGenerationWithContext passes its observedAt argument
	// through to buildGeneration; the production caller
	// (snapshotOneRepository) passes the batch observation instant.
	if !strings.Contains(string(builder), "generation := buildGeneration(") {
		t.Error("fact_builder.go no longer builds the generation through buildGeneration")
	}
	if !strings.Contains(string(src), "generation := buildStreamingGenerationWithContext(") {
		t.Error("source_processing.go no longer builds generations through buildStreamingGenerationWithContext")
	}
}
