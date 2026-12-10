// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func testDistFS() fstest.MapFS {
	modTime := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	return fstest.MapFS{
		"index.html": {
			Data:    []byte("<!doctype html><html><body>eshu-console</body></html>"),
			ModTime: modTime,
		},
		"favicon.svg": {
			Data:    []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"),
			ModTime: modTime,
		},
		"assets/app-abc123.js": {
			Data:    []byte("console.log('eshu');"),
			ModTime: modTime,
		},
	}
}

func TestNewHandlerRejectsMissingOrEmptyIndex(t *testing.T) {
	t.Parallel()

	if _, err := NewHandler(nil, nil); err == nil {
		t.Fatal("expected error for nil distFS")
	}
	if _, err := NewHandler(fstest.MapFS{}, nil); err == nil {
		t.Fatal("expected error when index.html is missing")
	}
	if _, err := NewHandler(fstest.MapFS{"index.html": {Data: nil}}, nil); err == nil {
		t.Fatal("expected error when index.html is empty")
	}
}

func TestServerProbes(t *testing.T) {
	t.Parallel()

	handler, err := NewHandler(testDistFS(), nil)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	for _, probe := range []string{"/healthz", "/readyz"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req := httptest.NewRequest(method, probe, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s: status = %d, want 200", method, probe, rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != cacheControlNoStore {
				t.Fatalf("%s %s: Cache-Control = %q, want %q", method, probe, got, cacheControlNoStore)
			}
			assertSecurityHeaders(t, rec.Header())

			if method == http.MethodGet && strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
				t.Fatalf("GET %s: body = %q", probe, rec.Body.String())
			}
			if method == http.MethodHead && rec.Body.Len() != 0 {
				t.Fatalf("HEAD %s: expected empty body, got %q", probe, rec.Body.String())
			}
		}
	}
}

func TestServerStaticAssetsAndCaching(t *testing.T) {
	t.Parallel()

	handler, err := NewHandler(testDistFS(), nil)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	t.Run("hashed asset gets immutable cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheControlImmutable {
			t.Fatalf("Cache-Control = %q, want %q", got, cacheControlImmutable)
		}
		if got := rec.Body.String(); got != "console.log('eshu');" {
			t.Fatalf("body = %q", got)
		}
		assertSecurityHeaders(t, rec.Header())
	})

	t.Run("root static file gets bounded cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheControlStaticFile {
			t.Fatalf("Cache-Control = %q, want %q", got, cacheControlStaticFile)
		}
	})

	t.Run("missing hashed asset returns 404 instead of index", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/missing-chunk.js", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheControlNoStore {
			t.Fatalf("Cache-Control = %q, want %q", got, cacheControlNoStore)
		}
		if strings.Contains(rec.Body.String(), "eshu-console") {
			t.Fatalf("expected 404 body, not index.html: %q", rec.Body.String())
		}
	})
}

func TestServerSPAFallbackAndReservedAPIPrefixes(t *testing.T) {
	t.Parallel()

	handler, err := NewHandler(testDistFS(), nil)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	spaRoutes := []string{
		"/",
		"/index.html",
		"/dashboard",
		"/repositories/acme/example.com",
		"/vulnerabilities/CVE-2026-1234",
		"/../etc/passwd",
	}
	for _, route := range spaRoutes {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, want 200", route, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != cacheControlNoCache {
			t.Fatalf("GET %s: Cache-Control = %q, want %q", route, got, cacheControlNoCache)
		}
		if !strings.Contains(rec.Body.String(), "eshu-console") {
			t.Fatalf("GET %s: expected index.html body, got %q", route, rec.Body.String())
		}
		assertSecurityHeaders(t, rec.Header())
	}

	apiRoutes := []string{
		"/api",
		"/api/v0/status",
		"/eshu-api",
		"/eshu-api/api/v0/status",
	}
	for _, route := range apiRoutes {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s: status = %d, want 404", route, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "eshu-console") {
			t.Fatalf("GET %s: API prefix must never fall back to index.html", route)
		}
	}
}

func TestServerRejectsUnsupportedMethods(t *testing.T) {
	t.Parallel()

	handler, err := NewHandler(testDistFS(), nil)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /: status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q, want %q", got, "GET, HEAD")
	}
}

func TestParseConfig(t *testing.T) {
	t.Parallel()

	cfg, err := parseConfig(nil, io.Discard)
	if err != nil {
		t.Fatalf("default parseConfig: %v", err)
	}
	if cfg.addr != defaultListenAddr || cfg.distDir != defaultDistDir {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	if _, err := parseConfig([]string{"-addr", "  "}, io.Discard); err == nil {
		t.Fatal("expected error for blank -addr")
	}
	if _, err := parseConfig([]string{"-dist", ""}, io.Discard); err == nil {
		t.Fatal("expected error for blank -dist")
	}
}

func TestRunServesAndShutsDownGracefully(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><html>ok</html>"), 0o600); err != nil {
		t.Fatalf("write index.html: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addrCh := make(chan net.Addr, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- run(ctx, config{addr: "127.0.0.1:0", distDir: dir}, nil, func(a net.Addr) {
			addrCh <- a
		})
	}()

	var bound net.Addr
	select {
	case bound = <-addrCh:
	case err := <-errCh:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for listener")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+bound.String()+"/readyz", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"ok"`)) {
		t.Fatalf("unexpected /readyz response: %d %q", resp.StatusCode, string(body))
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("run returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	checks := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
	}
	for k, want := range checks {
		if got := h.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
}
