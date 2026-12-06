// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// failDriver is a stdlib-only database/sql driver whose every statement
// fails, so a non-nil *sql.DB handle exists without a live Postgres.
type failDriver struct{}

func (failDriver) Open(string) (driver.Conn, error) { return failConn{}, nil }

type failConn struct{}

func (failConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("fixture: no database") }
func (failConn) Close() error                        { return nil }
func (failConn) Begin() (driver.Tx, error)           { return nil, errors.New("fixture: no database") }

func init() { sql.Register("authfail", failDriver{}) }

func writeRegistry(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"tokens":[]}`), 0o600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return path
}

// TestBuildScopedTokenChainEnforcementTruthTable pins how core computes
// enforcement: an API key, a file registry, or an OIDC bearer resolver each
// turn enforcement on; none leaves it off.
func TestBuildScopedTokenChainEnforcementTruthTable(t *testing.T) {
	t.Parallel()
	registry := writeRegistry(t)
	database, err := sql.Open("authfail", "")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cases := []struct {
		name         string
		env          map[string]string
		apiKey       string
		db           *sql.DB
		httpClient   *http.Client
		wantEnforced bool
		wantResolver bool
	}{
		{name: "nothing configured", wantEnforced: false, wantResolver: false},
		{name: "api key only", apiKey: "k", wantEnforced: true, wantResolver: false},
		{
			name:         "file registry only",
			env:          map[string]string{"ESHU_SCOPED_TOKENS_FILE": registry},
			wantEnforced: true, wantResolver: true,
		},
		{
			name:         "oidc bearer only",
			env:          map[string]string{"ESHU_AUTH_RESOURCE_URI": "https://api.example.test"},
			db:           database,
			httpClient:   &http.Client{Timeout: time.Second},
			wantEnforced: true, wantResolver: true,
		},
		{
			name:         "database alone chains identity resolver without enforcing",
			db:           database,
			wantEnforced: false, wantResolver: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
				Getenv:     func(key string) string { return tc.env[key] },
				DB:         tc.db,
				APIKey:     tc.apiKey,
				HTTPClient: tc.httpClient,
			})
			if err != nil {
				t.Fatalf("BuildScopedTokenChain err = %v, want nil", err)
			}
			if got.EnforcementConfigured != tc.wantEnforced {
				t.Errorf("EnforcementConfigured = %v, want %v", got.EnforcementConfigured, tc.wantEnforced)
			}
			if (got.Resolver != nil) != tc.wantResolver {
				t.Errorf("Resolver non-nil = %v, want %v", got.Resolver != nil, tc.wantResolver)
			}
		})
	}
}

func TestBuildScopedTokenChainNilGetenvReadsAsEmpty(t *testing.T) {
	t.Parallel()
	got, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{})
	if err != nil {
		t.Fatalf("BuildScopedTokenChain(zero deps) err = %v, want nil", err)
	}
	if got.EnforcementConfigured || got.Resolver != nil {
		t.Fatalf("zero deps = %+v, want unenforced with no resolver", got)
	}
}

func TestBuildScopedTokenChainFailsClosedOnBadConfig(t *testing.T) {
	t.Parallel()
	_, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			if key == "ESHU_SCOPED_TOKENS_FILE" {
				return filepath.Join(t.TempDir(), "missing.json")
			}
			return ""
		},
	})
	if err == nil || !strings.Contains(err.Error(), "resolve scoped token registry") {
		t.Fatalf("unreadable registry err = %v, want resolve scoped token registry", err)
	}

	_, err = BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
		Getenv: func(key string) string {
			if key == "ESHU_AUTH_RESOURCE_URI" {
				return "https://api.example.test"
			}
			return ""
		},
	})
	if err == nil || !strings.Contains(err.Error(), "construct oidc bearer resolver") {
		t.Fatalf("oidc bearer without DB err = %v, want construct oidc bearer resolver", err)
	}
}

// TestBuildScopedTokenChainStoreDownReturns503AndWiresTelemetry is the #11802
// regression test for core/auth: BuildScopedTokenChain must wire WithTelemetry
// onto the Postgres identity resolver and return a retryable 503 with
// Retry-After (never 401) for both bounded and unbounded Postgres pools when
// connections are refused.
func TestBuildScopedTokenChainStoreDownReturns503AndWiresTelemetry(t *testing.T) {
	t.Parallel()

	for _, boundedPool := range []bool{false, true} {
		name := "unbounded_pool"
		if boundedPool {
			name = "bounded_pool"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("Listen() error = %v", err)
			}
			addr := ln.Addr().String()
			_ = ln.Close()

			cfg, err := pgx.ParseConfig("postgres://eshu@" + addr + "/eshu?sslmode=disable")
			if err != nil {
				t.Fatalf("ParseConfig() error = %v", err)
			}
			var dbPool *sql.DB
			if boundedPool {
				dbPool = sql.OpenDB(boundederr.NewConnector(stdlib.GetConnector(*cfg)))
			} else {
				dbPool = stdlib.OpenDB(*cfg)
			}
			t.Cleanup(func() { _ = dbPool.Close() })

			reader := sdkmetric.NewManualReader()
			instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))

			chain, err := BuildScopedTokenChain(context.Background(), ScopedTokenDeps{
				DB:          dbPool,
				Instruments: instruments,
				Logger:      logger,
			})
			if err != nil {
				t.Fatalf("BuildScopedTokenChain() error = %v", err)
			}

			handler := query.AuthMiddlewareWithScopedTokensGovernanceAuditAndEnforcement(
				"",
				chain.Resolver,
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					t.Fatal("downstream handler reached while identity store is down")
				}),
				nil,
				true,
			)
			req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories", nil)
			req.Header.Set("Authorization", "Bearer some-issued-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
			}
			wantRetryAfter := strconv.Itoa(querycontract.BackendUnavailableRetryAfterSeconds)
			if got := rec.Header().Get("Retry-After"); got != wantRetryAfter {
				t.Fatalf("Retry-After = %q, want %q", got, wantRetryAfter)
			}
			if !strings.Contains(logs.String(), `"event_name":"auth.identity_store.unavailable"`) {
				t.Fatalf("logs = %s, want auth.identity_store.unavailable", logs.String())
			}

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("collect metrics: %v", err)
			}
			var total int64
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != "eshu_dp_auth_identity_store_unavailable_total" {
						continue
					}
					sum, ok := m.Data.(metricdata.Sum[int64])
					if !ok {
						t.Fatalf("%s data = %T, want Sum[int64]", m.Name, m.Data)
					}
					for _, pt := range sum.DataPoints {
						total += pt.Value
					}
				}
			}
			if total != 1 {
				t.Fatalf("eshu_dp_auth_identity_store_unavailable_total = %d, want 1", total)
			}
		})
	}
}
