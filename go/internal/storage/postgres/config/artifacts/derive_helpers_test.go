// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/config/artifacts"
)

// testExtractorVersion is the extractor version the live derive proofs run.
const testExtractorVersion = 7

// newLiveDeriver returns a Deriver over db with both start-up checks passed.
func newLiveDeriver(t *testing.T, db *sql.DB, extractorVersion int) *artifacts.Deriver {
	t.Helper()
	deriver, err := artifacts.NewDeriver(postgres.SQLDB{DB: db}, artifacts.DeriverConfig{
		ExtractorVersion: extractorVersion,
		Encoding:         artifacts.Encoding{ServerEncoding: "UTF8", Supported: true},
		Fence:            artifacts.Fence{Supported: true},
	})
	if err != nil {
		t.Fatalf("NewDeriver() error = %v", err)
	}
	return deriver
}

// putFile upserts one content_files row in its own transaction, so the fence
// bumps the repository's version at its COMMIT.
func putFile(ctx context.Context, t *testing.T, db *sql.DB, repoID, relativePath, body string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, language, indexed_at)
VALUES ($1, $2, $3, md5($3), 1, NULL, now())
ON CONFLICT (repo_id, relative_path) DO UPDATE
SET content = EXCLUDED.content, content_hash = EXCLUDED.content_hash`, repoID, relativePath, body); err != nil {
		t.Fatalf("put %s:%s: %v", repoID, relativePath, err)
	}
}

// storedRows returns the stored rows of a repository in a stable order.
func storedRows(ctx context.Context, t *testing.T, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, repoID string,
) []artifacts.Row {
	t.Helper()
	rows, err := q.QueryContext(ctx, `
SELECT raw_path, relative_path, evidence_kind, name_scoped FROM config_artifact_paths
WHERE repo_id = $1 ORDER BY raw_path COLLATE "C", relative_path COLLATE "C", evidence_kind`, repoID)
	if err != nil {
		t.Fatalf("read stored rows of %s: %v", repoID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []artifacts.Row
	for rows.Next() {
		var row artifacts.Row
		if err := rows.Scan(&row.RawPath, &row.RelativePath, &row.EvidenceKind, &row.NameScoped); err != nil {
			t.Fatalf("scan stored row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read stored rows of %s: %v", repoID, err)
	}
	return out
}

// liveState is a repository's state row, nil fields for NULL.
type liveState struct {
	ContentVersion   *int64
	ExtractorVersion int
	RowCount         *int
	FailureCount     int
	LastErrorClass   *string
	FilesListed      int
}

// stateOf returns the state row of a repository, or nil.
func stateOf(ctx context.Context, t *testing.T, db *sql.DB, repoID string) *liveState {
	t.Helper()
	var state liveState
	err := db.QueryRowContext(ctx, `
SELECT content_version, extractor_version, row_count, failure_count, last_error_class, files_listed
FROM config_artifact_repo_state WHERE repo_id = $1`, repoID).Scan(
		&state.ContentVersion, &state.ExtractorVersion, &state.RowCount, &state.FailureCount,
		&state.LastErrorClass, &state.FilesListed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatalf("read state of %s: %v", repoID, err)
	}
	return &state
}

// newLiveDeriverDatabase is the production pool adapter over db.
func newLiveDeriverDatabase(db *sql.DB) artifacts.Database {
	return postgres.SQLDB{DB: db}
}
