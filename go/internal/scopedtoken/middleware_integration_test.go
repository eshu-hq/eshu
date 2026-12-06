// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scopedtoken

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestScopedTokenRegistryEnforcesIsolationThroughMiddleware proves the full
// keystone path for #1852: a registry-resolved per-team token flows through
// query.AuthMiddlewareWithScopedTokensAndGovernanceAudit, lands a scoped
// AuthContext carrying only the team's grants on an allowlisted route, is
// refused on a not-yet-enabled scoped route, and never displaces shared-token
// or unauthenticated handling.
func TestScopedTokenRegistryEnforcesIsolationThroughMiddleware(t *testing.T) {
	t.Parallel()

	const teamToken = "team-payments-secret-token"
	path := writeRegistryFile(t, `{
      "version": 1,
      "tokens": [
        {
          "token_sha256": "`+tokenHash(teamToken)+`",
          "tenant_id": "team-payments",
          "workspace_id": "team-payments",
          "subject_class": "team_token",
          "all_scopes": false,
          "allowed_repository_ids": ["repo://acme/payments"]
        }
      ]
    }`)
	registry, err := LoadRegistryFromFile(path)
	if err != nil {
		t.Fatalf("LoadRegistryFromFile: %v", err)
	}

	var sawAuth query.AuthContext
	var sawAuthOK bool
	mux := http.NewServeMux()
	// /api/v0/repositories is an allowlisted scoped route.
	mux.HandleFunc("GET /api/v0/repositories", func(w http.ResponseWriter, r *http.Request) {
		sawAuth, sawAuthOK = query.AuthContextFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	// A route NOT on the scoped allowlist must be refused for scoped tokens.
	mux.HandleFunc("GET /api/v0/admin/secrets", func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("scoped token reached a non-allowlisted route")
		w.WriteHeader(http.StatusOK)
	})

	handler := query.AuthMiddlewareWithScopedTokensAndGovernanceAudit("shared-admin-key", registry, mux, nil)

	t.Run("scoped token lands scoped AuthContext on allowlisted route", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories", nil)
		req.Header.Set("Authorization", "Bearer "+teamToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got, want := rec.Code, http.StatusNoContent; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
		}
		if !sawAuthOK {
			t.Fatal("handler did not observe an AuthContext")
		}
		if sawAuth.Mode != query.AuthModeScoped {
			t.Fatalf("Mode = %q, want scoped", sawAuth.Mode)
		}
		if sawAuth.AllScopes {
			t.Fatal("AllScopes = true, want false for a team token")
		}
		if len(sawAuth.AllowedRepositoryIDs) != 1 || sawAuth.AllowedRepositoryIDs[0] != "repo://acme/payments" {
			t.Fatalf("AllowedRepositoryIDs = %#v, want [repo://acme/payments]", sawAuth.AllowedRepositoryIDs)
		}
	})

	t.Run("scoped token refused on non-allowlisted route", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/secrets", nil)
		req.Header.Set("Authorization", "Bearer "+teamToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got, want := rec.Code, http.StatusForbidden; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
		}
	})

	t.Run("unknown token is unauthenticated", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories", nil)
		req.Header.Set("Authorization", "Bearer not-a-real-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got, want := rec.Code, http.StatusUnauthorized; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
		}
	})

	t.Run("shared admin key keeps all-scope access", func(t *testing.T) {
		sawAuthOK = false
		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories", nil)
		req.Header.Set("Authorization", "Bearer shared-admin-key")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got, want := rec.Code, http.StatusNoContent; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
		}
		if !sawAuthOK || sawAuth.Mode != query.AuthModeShared || !sawAuth.AllScopes {
			t.Fatalf("shared key auth = %#v (ok=%v), want shared all-scope", sawAuth, sawAuthOK)
		}
	})
}

// TestPostgresIdentityResolverUnboundedPoolRefusedConnectReturns503AndTelemetry
// is the #11802 regression: when an unbounded Postgres pool (such as an
// external coreserve consumer passing a plain stdlib.OpenDB handle) hits a
// refused TCP connection, the middleware must answer retryable 503 with
// Retry-After (never 401) and increment the identity-store outage counter.
func TestPostgresIdentityResolverUnboundedPoolRefusedConnectReturns503AndTelemetry(t *testing.T) {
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
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))

	resolver := NewPostgresIdentityResolver(
		pgstatus.NewScopedAPITokenStore(pgstatus.SQLDB{DB: pool}),
	).WithTelemetry(logger, instruments)

	handler := query.AuthMiddlewareWithScopedTokensGovernanceAuditAndEnforcement(
		"",
		resolver,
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
	if got := rec.Header().Get("WWW-Authenticate"); got != "" {
		t.Fatalf("WWW-Authenticate = %q, want empty on 503 outage", got)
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
				class, _ := pt.Attributes.Value(telemetry.MetricDimensionFailureClass)
				if class.AsString() != "unavailable" {
					t.Fatalf("failure_class = %q, want unavailable", class.AsString())
				}
				total += pt.Value
			}
		}
	}
	if total != 1 {
		t.Fatalf("eshu_dp_auth_identity_store_unavailable_total = %d, want 1", total)
	}
}
