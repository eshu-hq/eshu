// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"testing"
	"time"
)

type recordingReadModelWriter struct {
	upserted     [][]ReconciliationReadModelRow
	prunedScopes []string
	prunedGens   []string
	upsertErr    error
	pruneErr     error
}

func (r *recordingReadModelWriter) UpsertSecurityAlertReconciliationRows(_ context.Context, rows []ReconciliationReadModelRow) error {
	cp := make([]ReconciliationReadModelRow, len(rows))
	copy(cp, rows)
	r.upserted = append(r.upserted, cp)
	return r.upsertErr
}

func (r *recordingReadModelWriter) PruneSupersededSecurityAlertReconciliations(_ context.Context, scopeID, generationID string) error {
	r.prunedScopes = append(r.prunedScopes, scopeID)
	r.prunedGens = append(r.prunedGens, generationID)
	return r.pruneErr
}

func TestPostgresSecurityAlertReconciliationWriterMirrorsReadModel(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 30, 1, 30, 0, 0, time.UTC)
	db := &fakeWorkloadIdentityExecer{}
	readModel := &recordingReadModelWriter{}
	writer := PostgresSecurityAlertReconciliationWriter{
		DB:        db,
		ReadModel: readModel,
		Now:       func() time.Time { return fixedNow },
	}

	write := SecurityAlertReconciliationWrite{
		IntentID:     "intent-rm-1",
		ScopeID:      "security-alert:github:acme",
		GenerationID: "gen-2",
		SourceSystem: "github_dependabot",
		Decisions: []SecurityAlertReconciliationDecision{
			{
				Provider:                  "github_dependabot",
				ProviderAlertID:           "alert-99",
				ProviderAlertNumber:       99,
				ProviderRepositoryID:      "security-alert:github:acme/api",
				ProviderAlertScopeID:      "security-alert:github:acme/api",
				ProviderAlertGenerationID: "gen-override",
				RepositoryID:              "repository:r_abc",
				PackageID:                 "npm:lodash",
				ProviderState:             "open",
				Status:                    SecurityAlertReconciliationMatched,
				CVEIDs:                    []string{"CVE-2026-2", "CVE-2026-1", "CVE-2026-1"},
				GHSAIDs:                   []string{"GHSA-z", "GHSA-a"},
			},
		},
	}

	res, err := writer.WriteSecurityAlertReconciliations(context.Background(), write)
	if err != nil {
		t.Fatalf("WriteSecurityAlertReconciliations() error = %v", err)
	}
	if res.FactsWritten != 1 {
		t.Fatalf("FactsWritten = %d, want 1", res.FactsWritten)
	}
	if len(readModel.upserted) != 1 || len(readModel.upserted[0]) != 1 {
		t.Fatalf("readModel.upserted = %+v, want 1 call with 1 row", readModel.upserted)
	}
	got := readModel.upserted[0][0]
	wantFactID := securityAlertReconciliationFactID(write, write.Decisions[0])
	if got.ScopeID != "security-alert:github:acme/api" || got.GenerationID != "gen-override" {
		t.Fatalf("scope/gen = (%q, %q), want override", got.ScopeID, got.GenerationID)
	}
	if got.PayloadScopeID != "security-alert:github:acme/api" {
		t.Fatalf("PayloadScopeID = %q, want security-alert:github:acme/api", got.PayloadScopeID)
	}
	if got.FactID != wantFactID || got.ProviderAlertNumber != "99" {
		t.Fatalf("fact/number = (%q, %q), want (%q, 99)", got.FactID, got.ProviderAlertNumber, wantFactID)
	}
	if got.SourceFreshness != "active" || got.CollectionCoverageState != "complete" {
		t.Fatalf("defaults = (%q, %q), want (active, complete)", got.SourceFreshness, got.CollectionCoverageState)
	}
	if len(got.CVEIDs) != 2 || got.CVEIDs[0] != "CVE-2026-1" || got.CVEIDs[1] != "CVE-2026-2" {
		t.Fatalf("CVEIDs = %v, want sorted unique", got.CVEIDs)
	}
	if !got.ObservedAt.Equal(fixedNow) || !got.IngestedAt.Equal(fixedNow) {
		t.Fatalf("timestamps = (%v, %v), want %v", got.ObservedAt, got.IngestedAt, fixedNow)
	}
}

func TestPostgresSecurityAlertReconciliationWriterPrunesEmptyAndWrapsErrors(t *testing.T) {
	t.Parallel()

	t.Run("empty decisions prune superseded generation", func(t *testing.T) {
		t.Parallel()
		readModel := &recordingReadModelWriter{}
		writer := PostgresSecurityAlertReconciliationWriter{
			DB:        &fakeWorkloadIdentityExecer{},
			ReadModel: readModel,
		}
		_, err := writer.WriteSecurityAlertReconciliations(context.Background(), SecurityAlertReconciliationWrite{
			IntentID:     "intent-empty",
			ScopeID:      "security-alert:github:acme",
			GenerationID: "gen-3",
			SourceSystem: "github_dependabot",
		})
		if err != nil {
			t.Fatalf("WriteSecurityAlertReconciliations(empty) error = %v", err)
		}
		if len(readModel.upserted) != 0 {
			t.Fatalf("unexpected upserts on empty decisions: %+v", readModel.upserted)
		}
		if len(readModel.prunedScopes) != 1 || readModel.prunedScopes[0] != "security-alert:github:acme" || readModel.prunedGens[0] != "gen-3" {
			t.Fatalf("pruned = (%v, %v), want ([security-alert:github:acme], [gen-3])", readModel.prunedScopes, readModel.prunedGens)
		}
	})

	t.Run("upsert error wraps cause", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("upsert read model failed")
		writer := PostgresSecurityAlertReconciliationWriter{
			DB:        &fakeWorkloadIdentityExecer{},
			ReadModel: &recordingReadModelWriter{upsertErr: sentinel},
		}
		_, err := writer.WriteSecurityAlertReconciliations(context.Background(), SecurityAlertReconciliationWrite{
			IntentID:     "intent-err",
			ScopeID:      "s1",
			GenerationID: "g1",
			SourceSystem: "github_dependabot",
			Decisions: []SecurityAlertReconciliationDecision{{
				Provider:        "github_dependabot",
				ProviderAlertID: "a1",
				Status:          SecurityAlertReconciliationMatched,
			}},
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("prune error wraps cause", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("prune read model failed")
		writer := PostgresSecurityAlertReconciliationWriter{
			DB:        &fakeWorkloadIdentityExecer{},
			ReadModel: &recordingReadModelWriter{pruneErr: sentinel},
		}
		_, err := writer.WriteSecurityAlertReconciliations(context.Background(), SecurityAlertReconciliationWrite{
			IntentID:     "intent-prune-err",
			ScopeID:      "s1",
			GenerationID: "g1",
			SourceSystem: "github_dependabot",
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want wrapped %v", err, sentinel)
		}
	})

	t.Run("empty decisions skip prune when scope or generation is blank", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			scope string
			gen   string
		}{
			{name: "blank scope", scope: "", gen: "g1"},
			{name: "blank generation", scope: "s1", gen: ""},
		} {
			readModel := &recordingReadModelWriter{}
			writer := PostgresSecurityAlertReconciliationWriter{
				DB:        &fakeWorkloadIdentityExecer{},
				ReadModel: readModel,
			}
			if _, err := writer.WriteSecurityAlertReconciliations(context.Background(), SecurityAlertReconciliationWrite{
				IntentID:     "intent-blank",
				ScopeID:      tc.scope,
				GenerationID: tc.gen,
				SourceSystem: "github_dependabot",
			}); err != nil {
				t.Fatalf("%s: unexpected error = %v", tc.name, err)
			}
			if len(readModel.prunedScopes) != 0 {
				t.Fatalf("%s: prunedScopes = %v, want empty", tc.name, readModel.prunedScopes)
			}
		}
	})
}
