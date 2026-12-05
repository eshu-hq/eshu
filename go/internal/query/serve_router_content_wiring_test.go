// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

var coreContentWiringDriverSeq uint64

type coreContentWiringScript struct {
	cancelUnscopedFileSteps   bool
	cancelUnscopedEntitySteps bool
	unscopedFileHits          [][]driver.Value
	snippetReReadErr          error
}

type coreContentWiringDriver struct {
	script *coreContentWiringScript
}

func (d *coreContentWiringDriver) Open(string) (driver.Conn, error) {
	return &coreContentWiringConn{script: d.script}, nil
}

type coreContentWiringConn struct {
	script *coreContentWiringScript
}

func (c *coreContentWiringConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("Prepare not implemented")
}

func (c *coreContentWiringConn) Close() error { return nil }

func (c *coreContentWiringConn) Begin() (driver.Tx, error) {
	return &coreContentWiringTx{}, nil
}

func (c *coreContentWiringConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &coreContentWiringTx{}, nil
}

func (c *coreContentWiringConn) CheckNamedValue(*driver.NamedValue) error { return nil }

func (c *coreContentWiringConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	q := strings.TrimSpace(query)
	switch {
	case strings.Contains(q, "set_config('statement_timeout'"):
		return &coreContentWiringRows{
			columns: []string{"set_config"},
			rows:    [][]driver.Value{{"1000ms"}},
		}, nil
	case strings.Contains(q, "eshu_require_content_substring_indexes_ready"),
		strings.Contains(q, "eshu_require_content_lower_trgm_index_ready"):
		return &coreContentWiringRows{columns: []string{"ready"}}, nil
	case strings.Contains(q, "content_hash) IN ("):
		if c.script.snippetReReadErr != nil {
			return nil, c.script.snippetReReadErr
		}
		return &coreContentWiringRows{columns: []string{"repo_id", "relative_path", "match_snippet", "match_line"}}, nil
	case strings.Contains(q, "COUNT(*)") && strings.Contains(q, "FROM content_files"):
		return &coreContentWiringRows{
			columns: []string{"count"},
			rows:    [][]driver.Value{{int64(0)}},
		}, nil
	case strings.Contains(q, "FROM content_files"):
		if c.script.cancelUnscopedFileSteps && strings.Contains(q, "'hit'") {
			return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		}
		if len(c.script.unscopedFileHits) > 0 && strings.Contains(q, "'hit'") {
			return &coreContentWiringRows{
				columns: []string{"row_kind", "repo_id", "relative_path", "commit_sha", "content", "content_hash", "line_count", "language", "artifact_type"},
				rows:    append([][]driver.Value(nil), c.script.unscopedFileHits...),
			}, nil
		}
		return &coreContentWiringRows{columns: []string{"repo_id"}}, nil
	case strings.Contains(q, "FROM content_entities"):
		if c.script.cancelUnscopedEntitySteps && strings.Contains(q, "'hit'") {
			return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		}
		return &coreContentWiringRows{columns: []string{"entity_id"}}, nil
	default:
		return &coreContentWiringRows{}, nil
	}
}

type coreContentWiringTx struct{}

func (t *coreContentWiringTx) Commit() error   { return nil }
func (t *coreContentWiringTx) Rollback() error { return nil }

type coreContentWiringRows struct {
	columns []string
	rows    [][]driver.Value
	pos     int
}

func (r *coreContentWiringRows) Columns() []string { return r.columns }
func (r *coreContentWiringRows) Close() error      { return nil }
func (r *coreContentWiringRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.pos])
	r.pos++
	return nil
}

func openCoreContentWiringTestDB(t *testing.T, script *coreContentWiringScript) *sql.DB {
	t.Helper()
	name := fmt.Sprintf("core-content-wiring-test-%d", atomic.AddUint64(&coreContentWiringDriverSeq, 1))
	sql.Register(name, &coreContentWiringDriver{script: script})
	database, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func TestBuildCoreRouterAppliesContentSearchBudgetFromEnv(t *testing.T) {
	t.Parallel()

	t.Run("configured budget is applied to ContentReader and served partial envelope", func(t *testing.T) {
		t.Parallel()

		script := &coreContentWiringScript{cancelUnscopedFileSteps: true}
		database := openCoreContentWiringTestDB(t, script)
		getenv := func(key string) string {
			if key == unscoped.EnvBudgetMS {
				return "1500"
			}
			return ""
		}

		router, err := BuildCoreRouter(CoreServeDeps{
			DB:      database,
			Profile: ProfileProduction,
			Getenv:  getenv,
		})
		if err != nil {
			t.Fatalf("BuildCoreRouter() error = %v", err)
		}
		cr, ok := router.Content.Content.(*ContentReader)
		if !ok {
			t.Fatalf("router.Content.Content = %T, want *ContentReader", router.Content.Content)
		}
		if cr.unscoped.budget != 1500*time.Millisecond {
			t.Fatalf("ContentReader unscoped budget = %v, want %v", cr.unscoped.budget, 1500*time.Millisecond)
		}

		mux, err := NewCoreServeMux(CoreServeDeps{
			DB:      database,
			Profile: ProfileProduction,
			Getenv:  getenv,
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err != nil {
			t.Fatalf("NewCoreServeMux() error = %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(`{"query":"render"}`))
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v0/content/files/search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data struct {
				Partial *struct {
					BudgetMS int64 `json:"budget_ms"`
				} `json:"partial"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode response: %v; body = %s", err, rec.Body.String())
		}
		if env.Data.Partial == nil {
			t.Fatalf("expected partial envelope, got body = %s", rec.Body.String())
		}
		if env.Data.Partial.BudgetMS != 1500 {
			t.Fatalf("data.partial.budget_ms = %d, want 1500", env.Data.Partial.BudgetMS)
		}
	})

	t.Run("nil or unset Getenv defaults safely without panicking", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			getenv func(string) string
		}{
			{name: "nil Getenv", getenv: nil},
			{name: "unset env var", getenv: func(string) string { return "" }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				database := openCoreContentWiringTestDB(t, &coreContentWiringScript{cancelUnscopedFileSteps: true})
				router, err := BuildCoreRouter(CoreServeDeps{
					DB:      database,
					Profile: ProfileProduction,
					Getenv:  tc.getenv,
				})
				if err != nil {
					t.Fatalf("BuildCoreRouter(%s) error = %v", tc.name, err)
				}
				cr, ok := router.Content.Content.(*ContentReader)
				if !ok {
					t.Fatalf("router.Content.Content = %T, want *ContentReader", router.Content.Content)
				}
				if cr.unscoped.budget != unscoped.DefaultBudget {
					t.Fatalf("ContentReader unscoped budget = %v, want %v", cr.unscoped.budget, unscoped.DefaultBudget)
				}

				mux, err := NewCoreServeMux(CoreServeDeps{
					DB:      database,
					Profile: ProfileProduction,
					Getenv:  tc.getenv,
					Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
				})
				if err != nil {
					t.Fatalf("NewCoreServeMux(%s) error = %v", tc.name, err)
				}
				req := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(`{"query":"render"}`))
				req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("POST /api/v0/content/files/search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
				}
				var env struct {
					Data struct {
						Partial *struct {
							BudgetMS int64 `json:"budget_ms"`
						} `json:"partial"`
					} `json:"data"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode response: %v; body = %s", err, rec.Body.String())
				}
				if env.Data.Partial == nil || env.Data.Partial.BudgetMS != unscoped.DefaultBudget.Milliseconds() {
					t.Fatalf("data.partial = %+v, want budget_ms=%d", env.Data.Partial, unscoped.DefaultBudget.Milliseconds())
				}
			})
		}
	})

	t.Run("invalid ESHU_CONTENT_SEARCH_BUDGET_MS fails closed", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			raw        string
			wantSyntax bool
		}{
			{raw: "not-an-int", wantSyntax: true},
			{raw: "50"},
			{raw: "10001"},
			{raw: "0"},
			{raw: "-100"},
		} {
			t.Run(tc.raw, func(t *testing.T) {
				t.Parallel()

				getenv := func(key string) string {
					if key == unscoped.EnvBudgetMS {
						return tc.raw
					}
					return ""
				}
				if _, err := BuildCoreRouter(CoreServeDeps{Profile: ProfileProduction, Getenv: getenv}); err == nil {
					t.Fatalf("BuildCoreRouter(%s=%q) error = nil, want error", unscoped.EnvBudgetMS, tc.raw)
				} else {
					if !strings.Contains(err.Error(), unscoped.EnvBudgetMS) {
						t.Errorf("BuildCoreRouter error = %v, want %s context", err, unscoped.EnvBudgetMS)
					}
					if tc.wantSyntax && !errors.Is(err, strconv.ErrSyntax) {
						t.Errorf("BuildCoreRouter error = %v, want wrapped strconv.ErrSyntax", err)
					}
				}
				if _, err := NewCoreServeMux(CoreServeDeps{Profile: ProfileProduction, Getenv: getenv}); err == nil {
					t.Fatalf("NewCoreServeMux(%s=%q) error = nil, want error", unscoped.EnvBudgetMS, tc.raw)
				} else {
					if !strings.Contains(err.Error(), unscoped.EnvBudgetMS) {
						t.Errorf("NewCoreServeMux error = %v, want %s context", err, unscoped.EnvBudgetMS)
					}
					if tc.wantSyntax && !errors.Is(err, strconv.ErrSyntax) {
						t.Errorf("NewCoreServeMux error = %v, want wrapped strconv.ErrSyntax", err)
					}
				}
			})
		}
	})
}

func TestNewCoreServeMuxRoutesContentSearchLogsToInjectedLogger(t *testing.T) {
	defaultLogs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	const secretPattern = "S3cr3t-P4tt3rn-CORE12069"
	script := &coreContentWiringScript{}
	database := openCoreContentWiringTestDB(t, script)

	var injectedBuf bytes.Buffer
	injectedLogger := slog.New(slog.NewJSONHandler(&injectedBuf, nil))

	mux, err := NewCoreServeMux(CoreServeDeps{
		DB:      database,
		Profile: ProfileProduction,
		Logger:  injectedLogger,
		Getenv: func(key string) string {
			if key == unscoped.EnvBudgetMS {
				return "1200"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux() error = %v", err)
	}

	// 1. content_search.unscoped_partial
	script.cancelUnscopedFileSteps = true
	req := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(`{"query":"render"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unscoped file search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	script.cancelUnscopedFileSteps = false

	// 2. content_search.unscoped_entity_partial
	script.cancelUnscopedEntitySteps = true
	req = httptest.NewRequest(http.MethodPost, "/api/v0/content/entities/search", strings.NewReader(`{"query":"render"}`))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unscoped entity search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	script.cancelUnscopedEntitySteps = false

	// 3. search snippet enrichment degraded to omission (with secret pattern inside driver error)
	script.unscopedFileHits = [][]driver.Value{{
		"hit", "repository:r_1", "a.go", "sha-1", "", "hash-1", int64(3), "go", "source",
	}}
	script.snippetReReadErr = &pgconn.PgError{
		Code:    "22021",
		Message: "invalid byte sequence for pattern " + secretPattern,
		Detail:  "raw bind value " + secretPattern,
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(fmt.Sprintf(`{"query":%q}`, secretPattern)))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("snippet-degraded file search status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	script.unscopedFileHits = nil
	script.snippetReReadErr = nil

	// 4. scoped_search_context_deadline (both file and entity scoped searches)
	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	req = httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", strings.NewReader(`{"repo_id":"repository:r_1","query":"render"}`)).WithContext(expiredCtx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	req = httptest.NewRequest(http.MethodPost, "/api/v0/content/entities/search", strings.NewReader(`{"repo_id":"repository:r_1","query":"render"}`)).WithContext(expiredCtx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	injectedOut := injectedBuf.String()
	defaultOut := defaultLogs.String()

	for _, want := range []string{
		`"event_name":"content_search.unscoped_partial"`,
		`"event_name":"content_search.unscoped_entity_partial"`,
		`"budget_ms":1200`,
		`"msg":"search snippet enrichment degraded to omission"`,
		`"error_class":"postgres_error"`,
		`"sqlstate":"22021"`,
		`"msg":"scoped_search_context_deadline"`,
		`"operation":"search_file_content_page"`,
		`"operation":"search_entity_content_page"`,
	} {
		if !strings.Contains(injectedOut, want) {
			t.Errorf("injected logger missing %s\ninjected logs:\n%s\ndefault logs:\n%s", want, injectedOut, defaultOut)
		}
	}

	for _, forbidden := range []string{
		"content_search.unscoped_partial",
		"content_search.unscoped_entity_partial",
		"search snippet enrichment degraded to omission",
		"scoped_search_context_deadline",
	} {
		if strings.Contains(defaultOut, forbidden) {
			t.Errorf("slog.Default() unexpectedly received %q\ndefault logs:\n%s", forbidden, defaultOut)
		}
	}

	if strings.Contains(injectedOut, secretPattern) {
		t.Errorf("injected logger leaked request pattern %q:\n%s", secretPattern, injectedOut)
	}
	if strings.Contains(defaultOut, secretPattern) {
		t.Errorf("slog.Default() leaked request pattern %q:\n%s", secretPattern, defaultOut)
	}
}
