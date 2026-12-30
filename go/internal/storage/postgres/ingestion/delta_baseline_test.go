// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func deltaBaselineInputScope() scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID: "scope-7319", SourceSystem: "git", ScopeKind: scope.KindRepository,
		CollectorKind: scope.CollectorGit, PartitionKey: "repo-7319",
	}
}

func deltaBaselineInputGeneration(isDelta bool, baseline string) scope.ScopeGeneration {
	at := time.Date(2026, time.September, 28, 1, 0, 0, 0, time.UTC)
	return scope.ScopeGeneration{
		GenerationID: "gen-d", ScopeID: "scope-7319", ObservedAt: at, IngestedAt: at,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		SourceCommitSHA: "D", IsDelta: isDelta, DeltaBaselineCommitSHA: baseline,
	}
}

// TestValidateGenerationInputRequiresDeltaBaseline pins the one write choke
// point (#7319): every writer of a delta generation must record the commit it
// diffed from, and only a delta may carry one.
func TestValidateGenerationInputRequiresDeltaBaseline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		isDelta      bool
		sourceCommit string
		baseline     string
		wantErr      string
	}{
		{name: "delta with baseline", isDelta: true, sourceCommit: "D", baseline: "A"},
		{name: "unfenced filesystem delta without source commit", isDelta: true, sourceCommit: "", baseline: ""},
		{name: "full without baseline", sourceCommit: "D"},
		{name: "delta without baseline", isDelta: true, sourceCommit: "D", wantErr: "delta_baseline_commit_sha"},
		{name: "delta with blank baseline", isDelta: true, sourceCommit: "D", baseline: "  ", wantErr: "delta_baseline_commit_sha"},
		{name: "full with baseline", sourceCommit: "D", baseline: "A", wantErr: "delta_baseline_commit_sha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gen := deltaBaselineInputGeneration(tc.isDelta, tc.baseline)
			gen.SourceCommitSHA = tc.sourceCommit
			err := backfill.ValidateGenerationInput(deltaBaselineInputScope(), gen)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("backfill.ValidateGenerationInput() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("backfill.ValidateGenerationInput() = %v, want error naming %q", err, tc.wantErr)
			}
		})
	}
}

// TestUpsertScopeGenerationWritesDeltaBaseline proves the baseline reaches the
// row on insert and on the pending-row conflict update, and a full generation
// writes NULL.
func TestUpsertScopeGenerationWritesDeltaBaseline(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"delta_baseline_commit_sha", "delta_baseline_commit_sha = EXCLUDED.delta_baseline_commit_sha"} {
		if !strings.Contains(upsertScopeGenerationQuery, want) {
			t.Fatalf("upsertScopeGenerationQuery missing %q:\n%s", want, upsertScopeGenerationQuery)
		}
	}
	for _, tc := range []struct {
		name     string
		isDelta  bool
		baseline string
		want     any
	}{
		{name: "delta", isDelta: true, baseline: "A", want: "A"},
		{name: "full", want: nil},
	} {
		fake := &recordingExecQueryer{result: projectorRowsAffectedResult{rowsAffected: 1}}
		if err := upsertScopeGeneration(context.Background(), fake, deltaBaselineInputGeneration(tc.isDelta, tc.baseline)); err != nil {
			t.Fatalf("%s: upsertScopeGeneration() = %v", tc.name, err)
		}
		args := fake.execs[0].args
		// $11 is delta_baseline_commit_sha; $12 is the #7978 payload.
		if got := args[10]; got != tc.want {
			t.Fatalf("%s: baseline arg = %#v, want %#v", tc.name, got, tc.want)
		}
	}
}

// TestUpsertScopeGenerationWritesDeltaUnionBase proves the #8780 union-base
// commit reaches the row on insert and on the pending-row conflict update,
// and a full generation writes NULL.
func TestUpsertScopeGenerationWritesDeltaUnionBase(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"delta_union_base_commit_sha", "delta_union_base_commit_sha = EXCLUDED.delta_union_base_commit_sha"} {
		if !strings.Contains(upsertScopeGenerationQuery, want) {
			t.Fatalf("upsertScopeGenerationQuery missing %q:\n%s", want, upsertScopeGenerationQuery)
		}
	}
	delta := deltaBaselineInputGeneration(true, "A")
	delta.DeltaUnionBaseCommitSHA = "F"
	for _, tc := range []struct {
		name       string
		generation scope.ScopeGeneration
		want       any
	}{
		{name: "delta", generation: delta, want: "F"},
		{name: "legacy delta", generation: deltaBaselineInputGeneration(true, "A"), want: nil},
		{name: "full", generation: deltaBaselineInputGeneration(false, ""), want: nil},
	} {
		fake := &recordingExecQueryer{result: projectorRowsAffectedResult{rowsAffected: 1}}
		if err := upsertScopeGeneration(context.Background(), fake, tc.generation); err != nil {
			t.Fatalf("%s: upsertScopeGeneration() = %v", tc.name, err)
		}
		// $13 is delta_union_base_commit_sha.
		if args := fake.execs[0].args; len(args) < 13 || args[12] != tc.want {
			t.Fatalf("%s: union base arg = %#v, want %#v", tc.name, args, tc.want)
		}
	}
}
