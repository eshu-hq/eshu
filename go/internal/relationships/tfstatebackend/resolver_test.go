// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type stubQuery struct {
	rows []TerraformBackendRow
	err  error
}

func (s *stubQuery) ListTerraformBackendsByLocator(
	_ context.Context, _ string, _ string,
) ([]TerraformBackendRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make([]TerraformBackendRow, len(s.rows))
	copy(out, s.rows)
	return out, nil
}

func TestResolverReturnsErrNoConfigRepoOwnsBackend(t *testing.T) {
	t.Parallel()

	r := NewResolver(&stubQuery{})
	_, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
	if !errors.Is(err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("err = %v, want ErrNoConfigRepoOwnsBackend", err)
	}
}

func TestResolverReturnsErrAmbiguousBackendOwner(t *testing.T) {
	t.Parallel()

	rows := []TerraformBackendRow{
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@1",
			CommitID:         "aaa",
			CommitObservedAt: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
		{
			RepoID:           "repo-b",
			ScopeID:          "repo:repo-b@1",
			CommitID:         "bbb",
			CommitObservedAt: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
	}
	r := NewResolver(&stubQuery{rows: rows})
	_, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
	if !errors.Is(err, ErrAmbiguousBackendOwner) {
		t.Fatalf("err = %v, want ErrAmbiguousBackendOwner", err)
	}
}

// TestResolverAmbiguousOwnerExposesCandidateRows proves the ambiguous-owner
// error carries every competing candidate row so a caller (the config-vs-state
// drift handler in particular) can record their identities as
// provenance-only evidence rather than dropping them once errors.Is confirms
// the ambiguous case. Before this, ErrAmbiguousBackendOwner was a bare
// sentinel with no way to recover which repos were competing.
func TestResolverAmbiguousOwnerExposesCandidateRows(t *testing.T) {
	t.Parallel()

	rows := []TerraformBackendRow{
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@1",
			CommitID:         "aaa",
			CommitObservedAt: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
		{
			RepoID:           "repo-b",
			ScopeID:          "repo:repo-b@1",
			CommitID:         "bbb",
			CommitObservedAt: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
	}
	r := NewResolver(&stubQuery{rows: rows})
	_, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")

	var ambiguous *AmbiguousBackendOwnerError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("errors.As(err, *AmbiguousBackendOwnerError) = false, err = %v", err)
	}
	if got, want := len(ambiguous.Candidates), 2; got != want {
		t.Fatalf("len(Candidates) = %d, want %d", got, want)
	}
	// errors.Is must still see through to the bare sentinel: every existing
	// caller (aws_cloud_runtime_drift_evidence.go, incident_repository_
	// correlation_loader.go) matches on ErrAmbiguousBackendOwner directly.
	if !errors.Is(err, ErrAmbiguousBackendOwner) {
		t.Fatalf("errors.Is(err, ErrAmbiguousBackendOwner) = false, want true")
	}
}

func TestResolverSingleOwnerReturnsLatestByObservedAt(t *testing.T) {
	t.Parallel()

	older := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	rows := []TerraformBackendRow{
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@1",
			CommitID:         "aaa",
			CommitObservedAt: older,
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@2",
			CommitID:         "bbb",
			CommitObservedAt: newer,
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
	}
	r := NewResolver(&stubQuery{rows: rows})
	anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if anchor.CommitID != "bbb" {
		t.Fatalf("CommitID = %q, want %q (latest by observed_at)", anchor.CommitID, "bbb")
	}
}

func TestResolverSingleOwnerTieBreaksByCommitIDAscending(t *testing.T) {
	t.Parallel()

	tied := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	// Provide rows out of order; the resolver must pick the lexicographically
	// SMALLEST commit_id when observed_at ties, per the design doc tie-break
	// (deterministic, no LWW).
	rows := []TerraformBackendRow{
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@z",
			CommitID:         "zzz",
			CommitObservedAt: tied,
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
		{
			RepoID:           "repo-a",
			ScopeID:          "repo:repo-a@a",
			CommitID:         "aaa",
			CommitObservedAt: tied,
			BackendKind:      "s3",
			LocatorHash:      "hash-1",
		},
	}
	r := NewResolver(&stubQuery{rows: rows})
	anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if anchor.CommitID != "aaa" {
		t.Fatalf("CommitID = %q, want %q (lex ascending tie-break)", anchor.CommitID, "aaa")
	}
}

// TestResolverSingleOwnerPreservesLocatorDefaulted proves
// ResolveConfigCommitForBackend's `return CommitAnchor(winner), nil` — a
// direct positional struct conversion, per the doc comment on
// TerraformBackendRow.LocatorDefaulted requiring the two structs to stay in
// identical field order — actually carries LocatorDefaulted through from the
// winning TerraformBackendRow into the returned CommitAnchor (issue #5594).
// No other test in the repo exercises this specific conversion path: the
// collector-level test (backend_config_local_test.go) only proves the
// candidate's own LocatorDefaulted is set correctly before it ever reaches
// the resolver, and the reducer-level test
// (terraform_config_state_drift_defaulted_locator_test.go) hand-builds a
// CommitAnchor directly rather than calling ResolveConfigCommitForBackend, so
// a field reordering between CommitAnchor and TerraformBackendRow that broke
// the positional conversion (silently mapping LocatorDefaulted onto the wrong
// field, or vice versa, since the conversion compiles as long as the field
// types line up positionally) would go undetected without this test.
func TestResolverSingleOwnerPreservesLocatorDefaulted(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	for _, defaulted := range []bool{true, false} {
		t.Run(fmt.Sprintf("defaulted=%v", defaulted), func(t *testing.T) {
			t.Parallel()

			rows := []TerraformBackendRow{
				{
					RepoID:           "repo-a",
					ScopeID:          "repo:repo-a@1",
					CommitID:         "aaa",
					CommitObservedAt: observedAt,
					BackendKind:      "local",
					LocatorHash:      "hash-1",
					LocatorDefaulted: defaulted,
				},
			}
			r := NewResolver(&stubQuery{rows: rows})
			anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "local", "hash-1")
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if anchor.LocatorDefaulted != defaulted {
				t.Fatalf("anchor.LocatorDefaulted = %v, want %v", anchor.LocatorDefaulted, defaulted)
			}
		})
	}
}

func TestResolverRejectsBlankInputs(t *testing.T) {
	t.Parallel()

	r := NewResolver(&stubQuery{})
	if _, err := r.ResolveConfigCommitForBackend(context.Background(), "", "hash"); err == nil {
		t.Fatal("blank backend kind: err = nil, want non-nil")
	}
	if _, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", ""); err == nil {
		t.Fatal("blank locator hash: err = nil, want non-nil")
	}
}

func TestResolverWithoutQueryReturnsErrNoConfigRepoOwnsBackend(t *testing.T) {
	t.Parallel()

	r := NewResolver(nil)
	_, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
	if !errors.Is(err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("err = %v, want ErrNoConfigRepoOwnsBackend", err)
	}
}

type stubBatchQuery struct {
	stubQuery
	batchCalls int
	lastKeys   []BackendLocatorKey
	grouped    map[BackendLocatorKey][]TerraformBackendRow
}

func (s *stubBatchQuery) ListTerraformBackendsByLocators(
	_ context.Context,
	keys []BackendLocatorKey,
) (map[BackendLocatorKey][]TerraformBackendRow, error) {
	s.batchCalls++
	s.lastKeys = append([]BackendLocatorKey(nil), keys...)
	if s.err != nil {
		return nil, s.err
	}
	return s.grouped, nil
}

func TestResolverBatchResolveConfigCommitsForBackends(t *testing.T) {
	t.Parallel()

	k1 := BackendLocatorKey{BackendKind: "s3", LocatorHash: "h1"}
	k2 := BackendLocatorKey{BackendKind: "gcs", LocatorHash: "h2"}
	k3 := BackendLocatorKey{BackendKind: "s3", LocatorHash: "h3"}
	obs := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	q := &stubBatchQuery{
		grouped: map[BackendLocatorKey][]TerraformBackendRow{
			k1: {{RepoID: "repo-a", ScopeID: "repo:a", CommitID: "gen-a", CommitObservedAt: obs, BackendKind: "s3", LocatorHash: "h1"}},
			k2: {
				{RepoID: "repo-a", ScopeID: "repo:a", CommitID: "gen-a", CommitObservedAt: obs, BackendKind: "gcs", LocatorHash: "h2"},
				{RepoID: "repo-b", ScopeID: "repo:b", CommitID: "gen-b", CommitObservedAt: obs, BackendKind: "gcs", LocatorHash: "h2"},
			},
		},
	}
	r := NewResolver(q)
	res, err := r.ResolveConfigCommitsForBackends(context.Background(), []BackendLocatorKey{
		k3, k1, {BackendKind: " s3 ", LocatorHash: " h1 "}, k2,
	})
	if err != nil {
		t.Fatalf("ResolveConfigCommitsForBackends error = %v", err)
	}
	if q.batchCalls != 1 {
		t.Fatalf("batchCalls = %d, want 1", q.batchCalls)
	}
	if len(q.lastKeys) != 3 {
		t.Fatalf("deduped keys = %d, want 3", len(q.lastKeys))
	}
	if res[k1].Err != nil || res[k1].Anchor.ScopeID != "repo:a" {
		t.Fatalf("k1 resolution = %+v, want repo:a", res[k1])
	}
	if !errors.Is(res[k2].Err, ErrAmbiguousBackendOwner) {
		t.Fatalf("k2 err = %v, want ErrAmbiguousBackendOwner", res[k2].Err)
	}
	if !errors.Is(res[k3].Err, ErrNoConfigRepoOwnsBackend) {
		t.Fatalf("k3 err = %v, want ErrNoConfigRepoOwnsBackend", res[k3].Err)
	}
	empty, err := r.ResolveConfigCommitsForBackends(context.Background(), nil)
	if err != nil || len(empty) != 0 || q.batchCalls != 1 {
		t.Fatalf("empty batch = (%v, %v), batchCalls=%d", empty, err, q.batchCalls)
	}
	if _, err := r.ResolveConfigCommitsForBackends(context.Background(), []BackendLocatorKey{{BackendKind: "", LocatorHash: "h"}}); err == nil {
		t.Fatal("blank backend kind in batch: got nil, want error")
	}
}

func TestResolverPreservesUniqueBackendUIDAndRejectsDuplicateWinningBlocks(t *testing.T) {
	t.Parallel()

	older := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 5, 11, 12, 0, 0, 0, time.UTC)

	t.Run("unique backend uid in winning commit supersedes older commit", func(t *testing.T) {
		t.Parallel()
		rows := []TerraformBackendRow{
			{
				RepoID:           "repo-mono",
				ScopeID:          "repository:repo-mono",
				CommitID:         "gen-old",
				CommitObservedAt: older,
				BackendKind:      "s3",
				LocatorHash:      "hash-1",
				BackendUID:       "backend-uid-old",
			},
			{
				RepoID:           "repo-mono",
				ScopeID:          "repository:repo-mono",
				CommitID:         "gen-new",
				CommitObservedAt: newer,
				BackendKind:      "s3",
				LocatorHash:      "hash-1",
				BackendUID:       "backend-uid-new",
			},
		}
		r := NewResolver(&stubQuery{rows: rows})
		anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if anchor.BackendUID != "backend-uid-new" {
			t.Fatalf("anchor.BackendUID = %q, want %q", anchor.BackendUID, "backend-uid-new")
		}
	})

	t.Run("duplicate identical backends in winning commit clear BackendUID", func(t *testing.T) {
		t.Parallel()
		rows := []TerraformBackendRow{
			{
				RepoID:           "repo-mono",
				ScopeID:          "repository:repo-mono",
				CommitID:         "gen-new",
				CommitObservedAt: newer,
				BackendKind:      "s3",
				LocatorHash:      "hash-1",
				BackendUID:       "backend-uid-a",
			},
			{
				RepoID:           "repo-mono",
				ScopeID:          "repository:repo-mono",
				CommitID:         "gen-new",
				CommitObservedAt: newer,
				BackendKind:      "s3",
				LocatorHash:      "hash-1",
				BackendUID:       "backend-uid-b",
			},
		}
		r := NewResolver(&stubQuery{rows: rows})
		anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if anchor.RepoID != "repo-mono" {
			t.Fatalf("anchor.RepoID = %q, want repo-mono", anchor.RepoID)
		}
		if anchor.BackendUID != "" {
			t.Fatalf("anchor.BackendUID = %q, want empty on ambiguous winning backends", anchor.BackendUID)
		}
	})

	for _, tc := range []struct {
		name string
		uids [2]string
	}{
		{name: "mixed winning blocks uid then blank clear BackendUID", uids: [2]string{"backend-uid-a", ""}},
		{name: "mixed winning blocks blank then uid clear BackendUID", uids: [2]string{"", "backend-uid-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := []TerraformBackendRow{
				{
					RepoID:           "repo-mono",
					ScopeID:          "repository:repo-mono",
					CommitID:         "gen-new",
					CommitObservedAt: newer,
					BackendKind:      "s3",
					LocatorHash:      "hash-1",
					BackendUID:       tc.uids[0],
				},
				{
					RepoID:           "repo-mono",
					ScopeID:          "repository:repo-mono",
					CommitID:         "gen-new",
					CommitObservedAt: newer,
					BackendKind:      "s3",
					LocatorHash:      "hash-1",
					BackendUID:       tc.uids[1],
				},
			}
			r := NewResolver(&stubQuery{rows: rows})
			anchor, err := r.ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if anchor.RepoID != "repo-mono" {
				t.Fatalf("anchor.RepoID = %q, want repo-mono", anchor.RepoID)
			}
			if anchor.BackendUID != "" {
				t.Fatalf("anchor.BackendUID = %q, want empty on mixed winning blocks %v", anchor.BackendUID, tc.uids)
			}
		})
	}
}

func TestResolverPreservesUniqueBackendRelativePath(t *testing.T) {
	t.Parallel()
	newer := time.Date(2026, 5, 11, 12, 0, 0, 0, time.UTC)
	row := func(relPath string) TerraformBackendRow {
		return TerraformBackendRow{
			RepoID: "repo-mono", ScopeID: "repository:repo-mono", CommitID: "gen-new",
			CommitObservedAt: newer, BackendKind: "s3", LocatorHash: "hash-1",
			BackendUID: "backend-uid-1", BackendRelativePath: relPath,
		}
	}
	cases := []struct {
		name string
		rows []TerraformBackendRow
		want string
	}{
		{name: "unique path preserved", rows: []TerraformBackendRow{row("environments/qa/backend.tf")}, want: "environments/qa/backend.tf"},
		{name: "agreeing duplicate rows preserved", rows: []TerraformBackendRow{row("environments/qa/backend.tf"), row("environments/qa/backend.tf")}, want: "environments/qa/backend.tf"},
		{name: "conflicting paths cleared", rows: []TerraformBackendRow{row("environments/qa/backend.tf"), row("environments/prod/backend.tf")}, want: ""},
		{name: "blank path cleared", rows: []TerraformBackendRow{row("")}, want: ""},
		{name: "path then blank cleared", rows: []TerraformBackendRow{row("environments/qa/backend.tf"), row("  ")}, want: ""},
		{name: "blank then path cleared", rows: []TerraformBackendRow{row(""), row("environments/qa/backend.tf")}, want: ""},
		{name: "dot path cleared", rows: []TerraformBackendRow{row(".")}, want: ""},
		{name: "windows separators normalized", rows: []TerraformBackendRow{row(`environments\qa\backend.tf`)}, want: "environments/qa/backend.tf"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			anchor, err := NewResolver(&stubQuery{rows: tc.rows}).ResolveConfigCommitForBackend(context.Background(), "s3", "hash-1")
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if anchor.BackendRelativePath != tc.want {
				t.Fatalf("BackendRelativePath = %q, want %q", anchor.BackendRelativePath, tc.want)
			}
			if anchor.BackendUID != "backend-uid-1" && len(tc.rows) == 1 {
				t.Fatalf("BackendUID = %q, want backend-uid-1 (conversion field order)", anchor.BackendUID)
			}
		})
	}
}
