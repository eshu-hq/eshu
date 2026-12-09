// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

var testDriverSeq uint64

type recordedExec struct {
	query string
	args  []driver.Value
}

type fakeScriptDriver struct {
	cols     []string
	rows     [][]driver.Value
	err      error
	recorded *[]recordedExec
}

func (d *fakeScriptDriver) Open(string) (driver.Conn, error) {
	return &fakeScriptConn{driver: d}, nil
}

type fakeScriptConn struct {
	driver *fakeScriptDriver
}

func (c *fakeScriptConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("Prepare not implemented")
}
func (c *fakeScriptConn) Close() error              { return nil }
func (c *fakeScriptConn) Begin() (driver.Tx, error) { return nil, errors.New("Begin not implemented") }

func (c *fakeScriptConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c *fakeScriptConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	vals := make([]driver.Value, len(args))
	for i, a := range args {
		vals[i] = a.Value
	}
	*c.driver.recorded = append(*c.driver.recorded, recordedExec{query: query, args: vals})
	if c.driver.err != nil {
		return nil, c.driver.err
	}
	return &fakeScriptRows{cols: c.driver.cols, rows: c.driver.rows}, nil
}

type fakeScriptRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *fakeScriptRows) Columns() []string { return r.cols }
func (r *fakeScriptRows) Close() error      { return nil }
func (r *fakeScriptRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func openScriptedStore(t *testing.T, cols []string, rows [][]driver.Value, queryErr error) (*Store, *[]recordedExec) {
	t.Helper()
	recorded := &[]recordedExec{}
	name := fmt.Sprintf("deployconfig_fake_%d", atomic.AddUint64(&testDriverSeq, 1))
	sql.Register(name, &fakeScriptDriver{cols: cols, rows: rows, err: queryErr, recorded: recorded})
	dbHandle, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = dbHandle.Close() })
	return NewStore(pgstatus.NewSQLReadStore(dbHandle)), recorded
}

func TestStoreListClearsSourceCacheAndHonorsTolerantProviders(t *testing.T) {
	cols := []string{
		"entity_id", "repo_id", "relative_path", "entity_type", "entity_name",
		"start_line", "end_line", "language", "source_cache", "metadata",
	}
	rows := [][]driver.Value{
		{
			"ent-1",
			"repository:orders",
			"templates/app.properties.j2",
			"Variable",
			"secret_reference:future_12309_kms:master",
			int64(12),
			int64(12),
			"deploy_config",
			"RAW_DB_SOURCE_LEAK_MUST_BE_CLEARED",
			[]byte(`{"config_kind":"secret_reference","provider":"future_12309_kms","key_name":"master","ref_path":"kms/master","source_cache_withheld":true,"password":"LEAK_META_PASSWORD","secret":"LEAK_META_SECRET","token":"LEAK_META_TOKEN","source_cache":"LEAK_META_BODY","content_body":"LEAK_META_CONTENT","Password":"LEAK_MIXED"}`),
		},
	}

	store, recorded := openScriptedStore(t, cols, rows, nil)
	page, err := store.List(context.Background(), Filter{
		RepoIDs: []string{"repository:orders"},
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("Store.List: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("len(page.Items) = %d, want 1", len(page.Items))
	}
	item := page.Items[0]
	if item.SourceCache != "" {
		t.Fatalf("item.SourceCache = %q, want empty even when DB row returned non-empty source_cache", item.SourceCache)
	}
	if item.ConfigKind != "secret_reference" {
		t.Fatalf("item.ConfigKind = %q, want secret_reference", item.ConfigKind)
	}
	for _, want := range []struct {
		key string
		val any
	}{
		{"config_kind", "secret_reference"},
		{"provider", "future_12309_kms"},
		{"key_name", "master"},
		{"ref_path", "kms/master"},
		{"source_cache_withheld", true},
	} {
		if got := item.Metadata[want.key]; got != want.val {
			t.Fatalf("item.Metadata[%q] = %v, want %v", want.key, got, want.val)
		}
	}
	for _, forbidden := range []string{
		"password",
		"secret",
		"token",
		"source_cache",
		"content_body",
		"Password",
	} {
		if val, exists := item.Metadata[forbidden]; exists {
			t.Fatalf("item.Metadata retained forbidden key %q = %v", forbidden, val)
		}
	}
	if len(*recorded) != 1 {
		t.Fatalf("recorded queries = %d, want 1", len(*recorded))
	}
	q := (*recorded)[0].query
	for _, wantSQL := range []string{
		"'' AS source_cache",
		"entity_type = 'Variable'",
		"metadata->>'config_kind' IN ('datasource', 'jndi_resource', 'servlet_declaration', 'secret_reference')",
		"repo_id = $1",
		"ORDER BY repo_id ASC, relative_path ASC, start_line ASC, entity_id ASC",
	} {
		if !strings.Contains(q, wantSQL) {
			t.Errorf("SQL missing %q:\n%s", wantSQL, q)
		}
	}
	multiQ, _ := buildListQuery(Filter{RepoIDs: []string{"repository:orders", "repository:payments"}, Limit: 50}, 50)
	if !strings.Contains(multiQ, "repo_id = ANY(") {
		t.Errorf("multi-repo SQL missing repo_id = ANY(:\n%s", multiQ)
	}
}

func TestStoreListEmptyScopeShortCircuitsWithoutSQL(t *testing.T) {
	store, recorded := openScriptedStore(t, nil, nil, nil)
	page, err := store.List(context.Background(), Filter{
		AllowAllRepos: false,
		RepoIDs:       nil,
		Limit:         10,
	})
	if err != nil {
		t.Fatalf("Store.List empty scope: %v", err)
	}
	if len(page.Items) != 0 || page.Truncated {
		t.Fatalf("expected empty non-truncated page, got %+v", page)
	}
	if len(*recorded) != 0 {
		t.Fatalf("expected 0 SQL queries for empty scope, got %d", len(*recorded))
	}
}

func TestStoreListPaginationBoundsAndFilters(t *testing.T) {
	cols := []string{
		"entity_id", "repo_id", "relative_path", "entity_type", "entity_name",
		"start_line", "end_line", "language", "source_cache", "metadata",
	}
	rows := [][]driver.Value{
		{"e1", "repository:a", "WEB-INF/web.xml", "Variable", "servlet_declaration:A", int64(3), int64(3), "deploy_config", "", []byte(`{"config_kind":"servlet_declaration","servlet_name":"A"}`)},
		{"e2", "repository:a", "WEB-INF/web.xml", "Variable", "servlet_declaration:B", int64(8), int64(8), "deploy_config", "", []byte(`{"config_kind":"servlet_declaration","servlet_name":"B"}`)},
	}

	store, recorded := openScriptedStore(t, cols, rows, nil)
	page, err := store.List(context.Background(), Filter{
		AllowAllRepos: true,
		ConfigKind:    "datasource",
		Provider:      "vault",
		JNDIName:      "jdbc/App",
		Host:          "db.internal",
		Limit:         1,
		After: &Cursor{
			RepoID:       "repository:0",
			RelativePath: "a.xml",
			StartLine:    1,
			EntityID:     "e0",
		},
	})
	if err != nil {
		t.Fatalf("Store.List: %v", err)
	}
	if len(page.Items) != 1 || !page.Truncated || page.NextCursor == nil {
		t.Fatalf("expected 1 truncated row with NextCursor, got %+v", page)
	}
	if page.NextCursor.EntityID != "e1" || page.NextCursor.StartLine != 3 {
		t.Fatalf("unexpected NextCursor: %+v", page.NextCursor)
	}
	q := (*recorded)[0].query
	for _, wantSQL := range []string{
		"metadata->>'config_kind' = $",
		"metadata->>'provider' = $",
		"metadata->>'jndi_name' = $",
		"metadata->>'host' = $",
		"(repo_id, relative_path, start_line, entity_id) > ($",
	} {
		if !strings.Contains(q, wantSQL) {
			t.Errorf("filtered SQL missing %q:\n%s", wantSQL, q)
		}
	}
}

func TestStoreListReturnsErrorOnMalformedMetadataJSON(t *testing.T) {
	cols := []string{
		"entity_id", "repo_id", "relative_path", "entity_type", "entity_name",
		"start_line", "end_line", "language", "source_cache", "metadata",
	}
	rows := [][]driver.Value{
		{"e-bad", "repository:a", "WEB-INF/web.xml", "Variable", "datasource:bad", int64(1), int64(1), "deploy_config", "", []byte("{not-json")},
	}
	store, _ := openScriptedStore(t, cols, rows, nil)
	if _, err := store.List(context.Background(), Filter{RepoIDs: []string{"repository:a"}, Limit: 10}); err == nil {
		t.Fatal("expected error for malformed metadata JSON, got nil")
	}
}
