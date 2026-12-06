// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var getFileContentsColumns = []string{
	"repo_id", "relative_path", "commit_sha", "content", "content_hash", "line_count", "language", "artifact_type",
}

// TestContentReaderGetFileContentsIssuesOneStatement pins the statement shape:
// one query, the repository and the distinct paths as bind values in that
// order, the GetFileContent column list, and `= ANY` equality rather than a
// pattern. An empty input issues none.
func TestContentReaderGetFileContentsIssuesOneStatement(t *testing.T) {
	t.Parallel()

	db := openContentReaderTestDB(t, []contentReaderQueryResult{{
		columns: getFileContentsColumns,
		rows: [][]driver.Value{
			{"repo-1", "b.yaml", "abc", "b: 1\n", "h-b", int64(1), "yaml", "config"},
			{"repo-1", "a b.tf", "", "x", "h-a", int64(1), "", ""},
		},
		queryContainsInOrder: []string{
			"SELECT repo_id, relative_path, coalesce(commit_sha, '')",
			"content, content_hash, line_count",
			"FROM content_files",
			"WHERE repo_id = $1 AND relative_path = ANY($2::text[])",
		},
		wantArgs: []driver.Value{"repo-1", `{"b.yaml","a b.tf"}`},
	}})
	reader := NewContentReader(db)

	files, err := reader.GetFileContents(context.Background(), "repo-1", []string{"b.yaml", "a b.tf", "b.yaml"})
	if err != nil {
		t.Fatalf("GetFileContents() error = %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("rows = %d, want 2", len(files))
	}
	byPath := map[string]FileContent{}
	for _, file := range files {
		byPath[file.RelativePath] = file
	}
	if got := byPath["b.yaml"]; got.Content != "b: 1\n" || got.CommitSHA != "abc" || got.Language != "yaml" || got.ArtifactType != "config" || got.LineCount != 1 {
		t.Fatalf("b.yaml row = %+v", got)
	}
	if got := byPath["a b.tf"]; got.Content != "x" || got.RepoID != "repo-1" {
		t.Fatalf("a b.tf row = %+v", got)
	}

	// No queued answer is left for an empty input: it must not reach the driver.
	empty, err := reader.GetFileContents(context.Background(), "repo-1", nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty input = %v, %v, want no rows and no error", empty, err)
	}
}

// TestContentReaderGetFileContentsReturnsNoRowsOnFailure proves an error from
// the query or the scan never comes back as a partial result.
func TestContentReaderGetFileContentsReturnsNoRowsOnFailure(t *testing.T) {
	t.Parallel()

	t.Run("query error", func(t *testing.T) {
		t.Parallel()
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			queryContains: []string{"relative_path = ANY"},
			err:           context.DeadlineExceeded,
		}})
		files, err := NewContentReader(db).GetFileContents(context.Background(), "repo-1", []string{"a"})
		if err == nil || !strings.Contains(err.Error(), "get file contents") || files != nil {
			t.Fatalf("files=%v err=%v, want no rows and a wrapped error", files, err)
		}
	})
	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: getFileContentsColumns,
			rows: [][]driver.Value{
				{"repo-1", "a", "", "ok", "h", int64(1), "", ""},
				{"repo-1", "b", "", "bad", "h", "not-a-number", "", ""},
			},
			queryContains: []string{"relative_path = ANY"},
		}})
		files, err := NewContentReader(db).GetFileContents(context.Background(), "repo-1", []string{"a", "b"})
		if err == nil || files != nil {
			t.Fatalf("files=%v err=%v, want no rows and a scan error", files, err)
		}
	})
}

// rowsErrStore answers every query with one valid row and then a row-iteration
// error, the failure database/sql reports through Rows.Err after Next
// returns false.
type rowsErrStore struct {
	db.ReadStore
	err error
}

func (s rowsErrStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &rowsErrRows{err: s.err}, nil
}

type rowsErrRows struct {
	served bool
	err    error
}

func (r *rowsErrRows) Next() bool {
	if r.served {
		return false
	}
	r.served = true
	return true
}

func (r *rowsErrRows) Scan(dest ...any) error {
	values := []any{"repo-1", "a", "", "ok", "h", 1, "", ""}
	for i, target := range dest {
		switch ptr := target.(type) {
		case *string:
			*ptr = values[i].(string)
		case *int:
			*ptr = values[i].(int)
		}
	}
	return nil
}

func (r *rowsErrRows) Err() error   { return r.err }
func (r *rowsErrRows) Close() error { return nil }

// TestContentReaderGetFileContentsRowsErrorReturnsNoRows proves a failure that
// surfaces only after the last row (a dropped connection mid-result) fails the
// call and returns no rows, so a truncated result is never read as complete.
func TestContentReaderGetFileContentsRowsErrorReturnsNoRows(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection reset mid result")
	reader := NewContentReaderWithReadStore(rowsErrStore{err: boom})
	files, err := reader.GetFileContents(context.Background(), "repo-1", []string{"a", "b"})
	if !errors.Is(err, boom) || files != nil {
		t.Fatalf("files=%v err=%v, want no rows and the iteration error", files, err)
	}
}

type narrowRowsErrStore struct {
	db.ReadStore
	values []any
	err    error
}

func (s narrowRowsErrStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &narrowRowsErrRows{values: s.values, err: s.err}, nil
}

type narrowRowsErrRows struct {
	served bool
	values []any
	err    error
}

func (r *narrowRowsErrRows) Next() bool {
	if r.served {
		return false
	}
	r.served = true
	return true
}

func (r *narrowRowsErrRows) Scan(dest ...any) error {
	for i, target := range dest {
		if ptr, ok := target.(*string); ok {
			*ptr = r.values[i].(string)
		}
	}
	return nil
}

func (r *narrowRowsErrRows) Err() error   { return r.err }
func (r *narrowRowsErrRows) Close() error { return nil }

func TestContentReaderListRepoFilePaths(t *testing.T) {
	t.Parallel()

	t.Run("issues narrow index-only path query", func(t *testing.T) {
		t.Parallel()
		db := openContentReaderTestDB(t, []contentReaderQueryResult{
			{
				columns: []string{"relative_path"},
				rows:    [][]driver.Value{{"a/main.tf"}, {"b/vars.tf"}},
				queryContainsInOrder: []string{
					"SELECT relative_path",
					"FROM content_files",
					"WHERE repo_id = $1",
					"ORDER BY relative_path",
					"LIMIT $2",
				},
				wantArgs: []driver.Value{"repo-1", int64(10001)},
			},
			{
				columns:  []string{"relative_path"},
				rows:     [][]driver.Value{{"a/main.tf"}},
				wantArgs: []driver.Value{"repo-1", int64(500)},
			},
		})
		reader := NewContentReader(db)
		paths, err := reader.ListRepoFilePaths(context.Background(), "repo-1", 10001)
		if err != nil {
			t.Fatalf("ListRepoFilePaths() error = %v", err)
		}
		if len(paths) != 2 || paths[0] != "a/main.tf" || paths[1] != "b/vars.tf" {
			t.Fatalf("paths = %v, want [a/main.tf b/vars.tf]", paths)
		}
		// Non-positive limit defaults to 500 matching ListRepoFiles.
		defPaths, err := reader.ListRepoFilePaths(context.Background(), "repo-1", 0)
		if err != nil || len(defPaths) != 1 || defPaths[0] != "a/main.tf" {
			t.Fatalf("default limit paths = (%v, %v), want ([a/main.tf], nil)", defPaths, err)
		}
	})

	t.Run("fails closed on query, scan, and rows errors", func(t *testing.T) {
		t.Parallel()
		dbErr := openContentReaderTestDB(t, []contentReaderQueryResult{{
			queryContains: []string{"SELECT relative_path"},
			err:           context.DeadlineExceeded,
		}})
		if paths, err := NewContentReader(dbErr).ListRepoFilePaths(context.Background(), "repo-1", 10); err == nil || paths != nil {
			t.Fatalf("query error = (%v, %v), want (nil, error)", paths, err)
		}

		dbScan := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns:       []string{"relative_path"},
			rows:          [][]driver.Value{{nil}},
			queryContains: []string{"SELECT relative_path"},
		}})
		if paths, err := NewContentReader(dbScan).ListRepoFilePaths(context.Background(), "repo-1", 10); err == nil || paths != nil {
			t.Fatalf("scan error = (%v, %v), want (nil, error)", paths, err)
		}

		boom := errors.New("stream reset")
		paths, err := NewContentReaderWithReadStore(narrowRowsErrStore{
			values: []any{"a.tf"},
			err:    boom,
		}).ListRepoFilePaths(context.Background(), "repo-1", 10)
		if !errors.Is(err, boom) || paths != nil {
			t.Fatalf("rows.Err = (%v, %v), want (nil, boom)", paths, err)
		}
	})
}

func TestContentReaderGetFileBodies(t *testing.T) {
	t.Parallel()

	t.Run("issues narrow two-column batch query and skips empty", func(t *testing.T) {
		t.Parallel()
		db := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns: []string{"relative_path", "content"},
			rows: [][]driver.Value{
				{"b.yaml", "b: 1\n"},
				{"a b.tf", "x"},
			},
			queryContainsInOrder: []string{
				"SELECT relative_path, content",
				"FROM content_files",
				"WHERE repo_id = $1 AND relative_path = ANY($2::text[])",
			},
			wantArgs: []driver.Value{"repo-1", `{"b.yaml","a b.tf"}`},
		}})
		reader := NewContentReader(db)

		files, err := reader.GetFileBodies(context.Background(), "repo-1", []string{"b.yaml", "a b.tf", "b.yaml"})
		if err != nil {
			t.Fatalf("GetFileBodies() error = %v", err)
		}
		if len(files) != 2 {
			t.Fatalf("rows = %d, want 2", len(files))
		}
		byPath := map[string]FileContent{}
		for _, file := range files {
			byPath[file.RelativePath] = file
		}
		if got := byPath["b.yaml"]; got.RepoID != "repo-1" || got.Content != "b: 1\n" {
			t.Fatalf("b.yaml row = %+v", got)
		}
		if got := byPath["a b.tf"]; got.RepoID != "repo-1" || got.Content != "x" {
			t.Fatalf("a b.tf row = %+v", got)
		}

		empty, err := reader.GetFileBodies(context.Background(), "repo-1", nil)
		if err != nil || len(empty) != 0 {
			t.Fatalf("empty input = (%v, %v), want (nil, nil)", empty, err)
		}
	})

	t.Run("fails closed on query, scan, and rows errors", func(t *testing.T) {
		t.Parallel()
		dbErr := openContentReaderTestDB(t, []contentReaderQueryResult{{
			queryContains: []string{"SELECT relative_path, content"},
			err:           context.DeadlineExceeded,
		}})
		if files, err := NewContentReader(dbErr).GetFileBodies(context.Background(), "repo-1", []string{"a"}); err == nil || files != nil {
			t.Fatalf("query error = (%v, %v), want (nil, error)", files, err)
		}

		dbScan := openContentReaderTestDB(t, []contentReaderQueryResult{{
			columns:       []string{"relative_path", "content"},
			rows:          [][]driver.Value{{"a", nil}},
			queryContains: []string{"SELECT relative_path, content"},
		}})
		if files, err := NewContentReader(dbScan).GetFileBodies(context.Background(), "repo-1", []string{"a"}); err == nil || files != nil {
			t.Fatalf("scan error = (%v, %v), want (nil, error)", files, err)
		}

		boom := errors.New("connection reset")
		files, err := NewContentReaderWithReadStore(narrowRowsErrStore{
			values: []any{"a.tf", "body"},
			err:    boom,
		}).GetFileBodies(context.Background(), "repo-1", []string{"a.tf"})
		if !errors.Is(err, boom) || files != nil {
			t.Fatalf("rows.Err = (%v, %v), want (nil, boom)", files, err)
		}
	})
}

func TestContentReaderGetFileLinesRangeBoundaries(t *testing.T) {
	t.Parallel()

	const body = "l1\nl2\nl3\nl4\nl5"
	for _, tc := range []struct {
		name               string
		startLine, endLine int
		wantContent        string
		wantLineCount      int
	}{
		{"normal range", 2, 4, "l2\nl3\nl4", 3},
		{"single line", 3, 3, "l3", 1},
		{"end equals start minus 1", 5, 4, "", 0},
		{"end equals start minus 2", 5, 3, "", 0},
		{"start 5 end 2", 5, 2, "", 0},
		{"start 5 end 1", 5, 1, "", 0},
		{"start past eof", 6, 10, "", 0},
		{"start past eof inverted", 9, 2, "", 0},
		{"end zero reads to eof", 3, 0, "l3\nl4\nl5", 3},
		{"start zero clamps to 1", 0, 2, "l1\nl2", 2},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlDB := openContentReaderTestDB(t, []contentReaderQueryResult{{
				columns: getFileContentsColumns,
				rows: [][]driver.Value{
					{"repository:r_1", "src/app.go", "abc123", body, "h-1", int64(5), "go", ""},
				},
			}})

			got, err := NewContentReader(sqlDB).GetFileLines(context.Background(), "repository:r_1", "src/app.go", tc.startLine, tc.endLine)
			if err != nil {
				t.Fatalf("GetFileLines(%d, %d) error = %v", tc.startLine, tc.endLine, err)
			}
			if got == nil {
				t.Fatalf("GetFileLines(%d, %d) = nil, want FileContent", tc.startLine, tc.endLine)
			}
			if got.Content != tc.wantContent || got.LineCount != tc.wantLineCount {
				t.Fatalf("GetFileLines(%d, %d) = (content=%q, line_count=%d), want (%q, %d)",
					tc.startLine, tc.endLine, got.Content, got.LineCount, tc.wantContent, tc.wantLineCount)
			}
		})
	}
}

func TestNewCoreServeMuxFileLinesInvertedRangeReturnsEmpty(t *testing.T) {
	t.Parallel()

	sqlDB := openContentReaderTestDB(t, []contentReaderQueryResult{{
		columns: getFileContentsColumns,
		rows: [][]driver.Value{
			{"repository:r_1", "src/app.go", "abc123", "l1\nl2\nl3\nl4\nl5", "h-1", int64(5), "go", ""},
		},
	}})
	mux, err := NewCoreServeMux(CoreServeDeps{
		DB:      sqlDB,
		Profile: ProfileLocalAuthoritative,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux() error = %v", err)
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/content/files/lines",
		bytes.NewBufferString(`{"repo_id":"repository:r_1","relative_path":"src/app.go","start_line":5,"end_line":2}`),
	)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var got struct {
		Content   string `json:"content"`
		LineCount int    `json:"line_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v; body = %s", err, rec.Body.String())
	}
	if got.Content != "" || got.LineCount != 0 {
		t.Fatalf("response = %+v, want empty content with line_count 0", got)
	}
}
