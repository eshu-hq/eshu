// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAPIHTTPDisabledFromEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{"empty disables", "", false},
		{"zero disables", "0", false},
		{"true word disables", "true", false},
		{"padded one disables", " 1 ", false},
		{"newline one disables", "1\n", false},
		{"one enables", "1", true},
		{"other value disables", "yes", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotKey string
			getenv := func(key string) string {
				gotKey = key
				return tc.value
			}
			if got := apiHTTPDisabledFromEnv(getenv); got != tc.want {
				t.Fatalf("apiHTTPDisabledFromEnv(%q) = %v, want %v", tc.value, got, tc.want)
			}
			if gotKey != "ESHU_CORE_API_HTTP_DISABLED" {
				t.Fatalf("read key = %q, want ESHU_CORE_API_HTTP_DISABLED", gotKey)
			}
		})
	}
	t.Run("nil getenv disables", func(t *testing.T) {
		t.Parallel()
		if got := apiHTTPDisabledFromEnv(nil); got {
			t.Fatal("apiHTTPDisabledFromEnv(nil) = true, want false")
		}
	})
}

func TestCoreProbeMetricsMux(t *testing.T) {
	t.Parallel()

	wire := startCoreWireServer(t, coreWireFailClass22, "unused")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	rawDB, err := openCorePostgres(context.Background(), func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return wire.dsn
		}
		return ""
	}, logger)
	if err != nil {
		t.Fatalf("openCorePostgres() error = %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })

	metricsCalled := false
	metricsHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		metricsCalled = true
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "# TYPE test_metric counter\ntest_metric 1\n")
	})
	mux := newCoreProbeMetricsMux(rawDB, metricsHandler)

	t.Run("GET /health returns 200 JSON matching core shape", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /health = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
			t.Fatalf("GET /health Content-Type = %q, want application/json; charset=utf-8", got)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /health body: %v (raw=%q)", err, rec.Body.String())
		}
		if body["status"] != "ok" || len(body) != 1 {
			t.Fatalf("GET /health body = %v, want {status:ok}", body)
		}
	})

	t.Run("GET /readyz returns 200 when Postgres ping succeeds", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /readyz = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("GET /readyz Content-Type = %q, want application/json", got)
		}
		if got := rec.Header().Get("Retry-After"); got != "" {
			t.Fatalf("GET /readyz Retry-After = %q, want empty", got)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz body: %v", err)
		}
		if body["service"] != "eshu-core-api" || body["probe"] != "readyz" || body["status"] != "ok" {
			t.Fatalf("GET /readyz body = %v, want {service:eshu-core-api,probe:readyz,status:ok}", body)
		}
		if _, hasErr := body["error"]; hasErr {
			t.Fatalf("GET /readyz healthy body unexpectedly carries error: %v", body)
		}
	})

	t.Run("GET /metrics serves prometheus handler when non-nil", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK || !metricsCalled {
			t.Fatalf("GET /metrics = %d called=%v, want 200 called=true", rec.Code, metricsCalled)
		}
	})

	t.Run("GET /metrics returns 404 when prometheus handler is nil", func(t *testing.T) {
		noMetrics := newCoreProbeMetricsMux(rawDB, nil)
		rec := httptest.NewRecorder()
		noMetrics.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /metrics (nil handler) = %d, want 404", rec.Code)
		}
	})

	t.Run("all API and unknown routes return 404", func(t *testing.T) {
		blocked := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/"},
			{http.MethodGet, "/healthz"},
			{http.MethodGet, "/api/v0/status"},
			{http.MethodGet, "/api/v0/repositories"},
			{http.MethodGet, "/api/v1/repositories"},
			{http.MethodPost, "/api/v0/admin/backfill"},
			{http.MethodPost, "/api/v0/auth/local/login"},
			{http.MethodGet, "/api/v0/openapi.json"},
		}
		for _, tc := range blocked {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
			}
		}
	})

	t.Run("GET /readyz returns 503 when Postgres ping fails", func(t *testing.T) {
		failingDB, openErr := openCorePostgres(context.Background(), func(key string) string {
			if key == "ESHU_POSTGRES_DSN" {
				return wire.dsn
			}
			return ""
		}, logger)
		if openErr != nil {
			t.Fatalf("openCorePostgres() error = %v", openErr)
		}
		if closeErr := failingDB.Close(); closeErr != nil {
			t.Fatalf("failingDB.Close() error = %v", closeErr)
		}
		failingMux := newCoreProbeMetricsMux(failingDB, nil)
		rec := httptest.NewRecorder()
		failingMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz (closed DB) = %d, want 503", rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("GET /readyz Content-Type = %q, want application/json", got)
		}
		if got := rec.Header().Get("Retry-After"); got != "" {
			t.Fatalf("GET /readyz Retry-After = %q, want empty", got)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz body: %v", err)
		}
		if body["service"] != "eshu-core-api" || body["probe"] != "readyz" || body["status"] != "error" {
			t.Fatalf("GET /readyz error body = %v, want {service:eshu-core-api,probe:readyz,status:error}", body)
		}
		if errMsg, _ := body["error"].(string); errMsg == "" {
			t.Fatalf("GET /readyz error body missing error message: %v", body)
		}
	})

	t.Run("GET /readyz returns 503 when Postgres DB is nil", func(t *testing.T) {
		nilMux := newCoreProbeMetricsMux(nil, nil)
		rec := httptest.NewRecorder()
		nilMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz (nil DB) = %d, want 503", rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != "" {
			t.Fatalf("GET /readyz Retry-After = %q, want empty", got)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz body: %v", err)
		}
		if body["error"] != "postgres: handle not configured" {
			t.Fatalf("GET /readyz nil DB error = %q, want %q", body["error"], "postgres: handle not configured")
		}
	})
}

func TestServeHTTPDisabledEndToEnd(t *testing.T) {
	wire := startCoreWireServer(t, coreWireFailClass22, "unused")
	var logs lockedBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	env := map[string]string{
		"ESHU_CORE_API_HTTP_DISABLED": "1",
		"ESHU_POSTGRES_DSN":           wire.dsn,
		"ESHU_AUTH_BOOTSTRAP_MODE":    "disabled",
	}
	getenv := func(key string) string { return env[key] }

	errCh := make(chan error, 1)
	go func() {
		errCh <- serve(ctx, getenv, logger, "127.0.0.1:0")
	}()

	var listenAddr string
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for listenAddr == "" {
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) != nil {
				continue
			}
			if entry["event_name"] == "runtime.server.listening" {
				if disabled, _ := entry["api_http_disabled"].(bool); !disabled {
					t.Fatalf("startup log missing api_http_disabled=true: %s", line)
				}
				if addr, _ := entry["addr"].(string); addr != "" {
					listenAddr = addr
				}
			}
		}
		if listenAddr != "" {
			break
		}
		select {
		case err := <-errCh:
			t.Fatalf("serve() exited early: %v\nlogs:\n%s", err, logs.String())
		case <-deadline.C:
			cancel()
			t.Fatalf("server never logged runtime.server.listening; logs:\n%s", logs.String())
		case <-tick.C:
		}
	}

	baseURL := "http://" + listenAddr
	client := &http.Client{Timeout: 5 * time.Second}

	for _, tc := range []struct {
		method   string
		path     string
		wantCode int
	}{
		{http.MethodGet, "/health", http.StatusOK},
		{http.MethodHead, "/health", http.StatusOK},
		{http.MethodGet, "/readyz", http.StatusOK},
		{http.MethodHead, "/readyz", http.StatusOK},
		{http.MethodGet, "/metrics", http.StatusOK},
		{http.MethodGet, "/", http.StatusNotFound},
		{http.MethodGet, "/api/v0/status", http.StatusNotFound},
		{http.MethodGet, "/api/v0/repositories", http.StatusNotFound},
		{http.MethodGet, "/api/v1/repositories", http.StatusNotFound},
		{http.MethodPost, "/api/v0/admin/backfill", http.StatusNotFound},
	} {
		req, err := http.NewRequestWithContext(ctx, tc.method, baseURL+tc.path, nil)
		if err != nil {
			t.Fatalf("NewRequest(%s %s): %v", tc.method, tc.path, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s request failed: %v", tc.method, tc.path, err)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.wantCode {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.wantCode)
		}
		if tc.method == http.MethodHead && len(bodyBytes) != 0 {
			t.Errorf("%s %s returned non-empty body (%d bytes), want empty", tc.method, tc.path, len(bodyBytes))
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serve() shutdown error = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve() did not return after ctx cancel")
	}
}

func TestServeHTTPDisabledWiresBackgroundAndCommitDuties(t *testing.T) {
	wire := startCoreWireServer(t, coreWireFailClass22, "unused")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("bootstrap seed validation", func(t *testing.T) {
		env := map[string]string{
			"ESHU_CORE_API_HTTP_DISABLED": "1",
			"ESHU_POSTGRES_DSN":           wire.dsn,
			"ESHU_AUTH_BOOTSTRAP_MODE":    "invalid",
		}
		err := serve(context.Background(), func(key string) string { return env[key] }, logger, "127.0.0.1:0")
		if err == nil || !strings.Contains(err.Error(), "seed initial admin:") {
			t.Fatalf("serve() with invalid bootstrap mode = %v, want seed initial admin error", err)
		}
	})

	t.Run("oidc session refresh validation", func(t *testing.T) {
		env := map[string]string{
			"ESHU_CORE_API_HTTP_DISABLED":             "1",
			"ESHU_POSTGRES_DSN":                       wire.dsn,
			"ESHU_AUTH_BOOTSTRAP_MODE":                "disabled",
			"ESHU_AUTH_OIDC_SESSION_REFRESH_ENABLED":  "true",
			"ESHU_AUTH_OIDC_SESSION_REFRESH_INTERVAL": "0s",
		}
		err := serve(context.Background(), func(key string) string { return env[key] }, logger, "127.0.0.1:0")
		if err == nil || !strings.Contains(err.Error(), "configure oidc session refresh:") {
			t.Fatalf("serve() with invalid oidc refresh interval = %v, want configure oidc session refresh error", err)
		}
	})

	t.Run("commit listener validation", func(t *testing.T) {
		env := map[string]string{
			"ESHU_CORE_API_HTTP_DISABLED": "1",
			"ESHU_POSTGRES_DSN":           wire.dsn,
			"ESHU_AUTH_BOOTSTRAP_MODE":    "disabled",
			"ESHU_COMMIT_LISTEN":          "127.0.0.1:8089",
		}
		err := serve(context.Background(), func(key string) string { return env[key] }, logger, "127.0.0.1:0")
		if err == nil || !strings.Contains(err.Error(), "commit listener ESHU_COMMIT_LISTEN requires") {
			t.Fatalf("serve() with partial commit listener = %v, want commit listener validation error", err)
		}
	})
}

func TestServeDefaultModeUnchangedWhenHTTPDisabledNotOne(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	for _, tc := range []struct {
		name string
		val  string
	}{
		{"unset", ""},
		{"zero", "0"},
		{"true", "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				"ESHU_CORE_API_HTTP_DISABLED": tc.val,
			}
			err := serve(context.Background(), func(key string) string { return env[key] }, logger, "127.0.0.1:0")
			if err == nil || !strings.Contains(err.Error(), "requires the pinned Neo4j backend") {
				t.Fatalf("serve(ESHU_CORE_API_HTTP_DISABLED=%q) = %v, want default coreRuntimeConfig Neo4j error", tc.val, err)
			}
		})
	}
}
