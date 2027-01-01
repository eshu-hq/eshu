// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestRelationshipReferenceCandidateKeyRowsTokenizeAcceptedPayload(t *testing.T) {
	t.Parallel()

	rows, err := factkeys.RelationshipReferenceCandidateKeyRowsStrict([]facts.Envelope{{
		FactID:       "fact-1",
		ScopeID:      "git-repository-scope:github.com/acme/app",
		GenerationID: "gen-1",
		FactKind:     "content",
		ObservedAt:   time.Unix(1, 0).UTC(),
		Payload: map[string]any{
			"repo_id":       "github.com/acme/app",
			"artifact_type": "github_actions_workflow",
			"relative_path": ".github/workflows/deploy.yaml",
			"content":       "uses: github.com/acme/app-config/.github/workflows/deploy.yaml@main",
		},
	}})
	if err != nil {
		t.Fatalf("RelationshipReferenceCandidateKeyRowsStrict() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("RelationshipReferenceCandidateKeyRowsStrict() returned %d rows, want 1", len(rows))
	}
	row := rows[0]
	if row.FactID != "fact-1" || row.ScopeID != "git-repository-scope:github.com/acme/app" || row.GenerationID != "gen-1" {
		t.Fatalf("row identity = %#v", row)
	}
	if row.SourceRepoID != "github.com/acme/app" {
		t.Fatalf("SourceRepoID = %q, want github.com/acme/app", row.SourceRepoID)
	}
	if !strings.Contains(row.ReferenceKey, "|github.com|acme|app-config|") {
		t.Fatalf("ReferenceKey %q missing target repo token stream", row.ReferenceKey)
	}
	if !strings.Contains(row.ReferenceKey, "|github.com|acme|app|") {
		t.Fatalf("ReferenceKey %q missing source repo token stream for SQL self-exclusion", row.ReferenceKey)
	}
}

func TestRelationshipReferenceCandidateKeyRowsSkipTombstonesAndUnsupportedKinds(t *testing.T) {
	t.Parallel()

	rows, err := factkeys.RelationshipReferenceCandidateKeyRowsStrict([]facts.Envelope{
		{
			FactID:       "tombstone",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "content",
			IsTombstone:  true,
			Payload:      map[string]any{"repo_id": "repo-a", "content": "repo-b"},
		},
		{
			FactID:       "repository",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "repository",
			Payload:      map[string]any{"repo_id": "repo-a", "name": "repo-b"},
		},
	})
	if err != nil {
		t.Fatalf("RelationshipReferenceCandidateKeyRowsStrict() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("RelationshipReferenceCandidateKeyRowsStrict() = %#v, want no rows", rows)
	}
}

func TestRefreshRelationshipReferenceCandidateKeysDeletesAcceptedFactIDsBeforeInsert(t *testing.T) {
	t.Parallel()

	database := &relationshipReferenceExecRecorder{}
	err := refreshRelationshipReferenceCandidateKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-live",
			ScopeID:      "git-repository-scope:github.com/acme/app",
			GenerationID: "gen-1",
			FactKind:     "content",
			ObservedAt:   time.Unix(1, 0).UTC(),
			Payload: map[string]any{
				"repo_id": "github.com/acme/app",
				"content": "uses github.com/acme/platform",
			},
		},
		{
			FactID:       "fact-tombstone",
			ScopeID:      "git-repository-scope:github.com/acme/app",
			GenerationID: "gen-1",
			FactKind:     "content",
			IsTombstone:  true,
			Payload:      map[string]any{"repo_id": "github.com/acme/app"},
		},
		{
			FactID:       "fact-repository",
			ScopeID:      "git-repository-scope:github.com/acme/app",
			GenerationID: "gen-1",
			FactKind:     "repository",
			Payload:      map[string]any{"repo_id": "github.com/acme/app"},
		},
	})
	if err != nil {
		t.Fatalf("refreshRelationshipReferenceCandidateKeys() error = %v, want nil", err)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[0].query, "DELETE FROM relationship_reference_candidate_keys") {
		t.Fatalf("first exec query = %q, want delete", database.execs[0].query)
	}
	deleted, ok := database.execs[0].args[0].(array.StringArray)
	if !ok {
		t.Fatalf("delete arg type = %T, want array.StringArray", database.execs[0].args[0])
	}
	wantDeleted := []string{"fact-live", "fact-tombstone", "fact-repository"}
	for i, want := range wantDeleted {
		if i >= len(deleted) || deleted[i] != want {
			t.Fatalf("deleted fact ids = %v, want %v", []string(deleted), wantDeleted)
		}
	}
	if !strings.Contains(database.execs[1].query, "INSERT INTO relationship_reference_candidate_keys") {
		t.Fatalf("second exec query = %q, want insert", database.execs[1].query)
	}
	if got, want := len(database.execs[1].args), columnsPerRelationshipReferenceCandidateKeyRow; got != want {
		t.Fatalf("insert args = %d, want one candidate row (%d args)", got, want)
	}
	if got, want := database.execs[1].args[0], "fact-live"; got != want {
		t.Fatalf("insert fact_id = %v, want %q", got, want)
	}
	if got, want := database.execs[1].args[3], "github.com/acme/app"; got != want {
		t.Fatalf("insert source_repo_id = %v, want %q", got, want)
	}
	referenceKey, ok := database.execs[1].args[4].(string)
	if !ok {
		t.Fatalf("insert reference key type = %T, want string", database.execs[1].args[4])
	}
	if !strings.Contains(referenceKey, "|github.com|acme|platform|") {
		t.Fatalf("insert reference key %q missing target repo token stream", referenceKey)
	}
}

func TestRefreshRelationshipReferenceCandidateKeysDeletesOnlyWhenNoCandidatesRemain(t *testing.T) {
	t.Parallel()

	database := &relationshipReferenceExecRecorder{}
	err := refreshRelationshipReferenceCandidateKeys(context.Background(), database, []facts.Envelope{
		{
			FactID:       "fact-tombstone",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "content",
			IsTombstone:  true,
			Payload:      map[string]any{"repo_id": "repo-a"},
		},
		{
			FactID:       "fact-retyped",
			ScopeID:      "scope",
			GenerationID: "gen",
			FactKind:     "repository",
			Payload:      map[string]any{"repo_id": "repo-a"},
		},
	})
	if err != nil {
		t.Fatalf("refreshRelationshipReferenceCandidateKeys() error = %v, want nil", err)
	}
	if got, want := len(database.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[0].query, "DELETE FROM relationship_reference_candidate_keys") {
		t.Fatalf("exec query = %q, want delete", database.execs[0].query)
	}
	deleted := database.execs[0].args[0].(array.StringArray)
	wantDeleted := []string{"fact-tombstone", "fact-retyped"}
	for i, want := range wantDeleted {
		if i >= len(deleted) || deleted[i] != want {
			t.Fatalf("deleted fact ids = %v, want %v", []string(deleted), wantDeleted)
		}
	}
}

func TestScanRelationshipReferenceMarkersHandlesInMemoryTypedShapesAndMapKeys(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		check   func(t *testing.T, row factkeys.RelationshipReferenceCandidateKeyRow)
	}{
		{
			name: "typed string slice with kind application",
			payload: map[string]any{
				"lines": []string{"apiVersion: argoproj.io/v1alpha1", "kind: Application"},
			},
			check: func(t *testing.T, row factkeys.RelationshipReferenceCandidateKeyRow) {
				if !row.UMKindApplication {
					t.Fatalf("UMKindApplication = false, want true for []string")
				}
			},
		},
		{
			name: "typed map[string]string with artifact_type argocd and map key",
			payload: map[string]any{
				"meta": map[string]string{
					"artifact_type":     "ArgoCD",
					"kind: Application": "yes",
				},
			},
			check: func(t *testing.T, row factkeys.RelationshipReferenceCandidateKeyRow) {
				if !row.UMArtifactArgoCD || !row.UMKindApplication {
					t.Fatalf("got UMArtifactArgoCD=%v UMKindApplication=%v, want true/true",
						row.UMArtifactArgoCD, row.UMKindApplication)
				}
			},
		},
		{
			name: "typed []map[string]any buckets prior to jsonb round-trip",
			payload: map[string]any{
				"parsed_file_data": map[string]any{
					"argocd_applications":    []map[string]any{{"name": "app-1"}},
					"argocd_applicationsets": []map[string]any{{"name": "set-1"}},
					"flux_git_repositories":  []map[string]any{{"url": "https://github.com/acme/app"}},
				},
			},
			check: func(t *testing.T, row factkeys.RelationshipReferenceCandidateKeyRow) {
				if !row.UMArgoCDApplications || !row.UMArgoCDApplicationsets || !row.UMFluxGitRepositories || !row.FluxGitNonEmpty {
					t.Fatalf("got apps=%v appsets=%v flux=%v fluxNonEmpty=%v, want all true",
						row.UMArgoCDApplications, row.UMArgoCDApplicationsets, row.UMFluxGitRepositories, row.FluxGitNonEmpty)
				}
			},
		},
		{
			name: "map[string]any key containing kind: application",
			payload: map[string]any{
				"kind: Application": true,
			},
			check: func(t *testing.T, row factkeys.RelationshipReferenceCandidateKeyRow) {
				if !row.UMKindApplication {
					t.Fatalf("UMKindApplication = false, want true for map[string]any key")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row, ok, err := deriveRelationshipReferenceCandidateKeyRow(facts.Envelope{
				FactID:       "f-typed",
				ScopeID:      "git-repository-scope:repo-a",
				GenerationID: "gen-1",
				FactKind:     "file",
				Payload:      tc.payload,
			})
			if err != nil || !ok {
				t.Fatalf("deriveRelationshipReferenceCandidateKeyRow() = (%+v, %v, %v), want ok", row, ok, err)
			}
			tc.check(t, row)
		})
	}
}

type relationshipReferenceExecRecorder struct {
	execs []relationshipReferenceExecCall
}

type relationshipReferenceExecCall struct {
	query string
	args  []any
}

func (r *relationshipReferenceExecRecorder) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execs = append(r.execs, relationshipReferenceExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	return nil, nil
}

func (r *relationshipReferenceExecRecorder) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("relationshipReferenceExecRecorder.QueryContext must not be called")
}
