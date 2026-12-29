// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"strings"
	"testing"
	"time"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
)

func TestContentWriterUpsertsRepositoryRefs(t *testing.T) {
	t.Parallel()

	db := &pgfake.ExecQueryer{Routes: contentFakeRoutes(), FallbackRoutes: contentFakeFallbackRoutes()}
	writer := NewContentWriter(withTransactions(db))
	writer.Now = func() time.Time { return time.Date(2026, 6, 1, 9, 5, 0, 0, time.UTC) }
	observedAt := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)

	result, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID:       "repo-1",
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
		RepositoryRefs: []contentpkg.RepositoryRef{
			{
				Name:       "main",
				Kind:       "branch",
				HeadSHA:    "abc123",
				Default:    true,
				ObservedAt: observedAt,
			},
			{
				Name:       "release",
				Kind:       "branch",
				HeadSHA:    "def456",
				ObservedAt: observedAt,
			},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if got, want := result.RepositoryRefCount, 2; got != want {
		t.Fatalf("RepositoryRefCount = %d, want %d", got, want)
	}
	assertExecCountWithFingerprintReaps(t, db, 2, 0, 0, "stale ref delete + ref upsert")
	if !strings.Contains(db.Execs[0].Query, "DELETE FROM repository_refs") {
		t.Fatalf("first query = %q, want repository_refs stale delete", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[1].Query, "INSERT INTO repository_refs") {
		t.Fatalf("second query = %q, want repository_refs upsert", db.Execs[1].Query)
	}
	if !fakeExecArgsContain(db.Execs[1].Args, "main") || !fakeExecArgsContain(db.Execs[1].Args, "def456") {
		t.Fatalf("repository ref upsert args = %#v, want branch names and heads", db.Execs[1].Args)
	}
}
