// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func bareRetirementMaterialization() canonical.CanonicalMaterialization {
	return canonical.CanonicalMaterialization{
		ScopeID:      "scope:bare",
		GenerationID: "gen-2",
		RepoID:       "repository:bare",
		RepoPath:     "/bare",
		Repository: &canonical.RepositoryRow{
			RepoID: "repository:bare", Name: "bare", Path: "/bare",
			LocalPath: "/bare",
		},
	}
}

// The default writer keeps the attributed shape: the #5385 T4 cascade
// deletes first, then the path conflict with its pre-delete collection
// and RETURN dropped.
func TestCanonicalNodeWriterDefaultRetirementIsAttributed(t *testing.T) {
	t.Parallel()

	mat := bareRetirementMaterialization()
	wantParams := map[string]any{
		"repo_id":                                "repository:bare",
		"path":                                   "/bare",
		sourcecypher.StatementMetadataSummaryKey: "repository_cleanup lookup=path_conflict",
	}
	cleanup := NewCanonicalNodeWriter(nil, 500, nil).buildRepositoryCleanupStatements(mat)
	if len(cleanup) != 4 {
		t.Fatalf("cleanup statements = %d, want 4 (3 cascades + path conflict)", len(cleanup))
	}
	if !sourcecypher.IsRepositoryPathCleanupCypher(cleanup[3].Cypher) {
		t.Fatalf("default cleanup tail is not the attributed shape:\n%s", cleanup[3].Cypher)
	}
	for key, want := range wantParams {
		if cleanup[3].Parameters[key] != want {
			t.Fatalf("cleanup param %s = %#v, want %#v", key, cleanup[3].Parameters[key], want)
		}
	}
}
