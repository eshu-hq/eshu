// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"database/sql"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
)

type v1CaptureHandler struct {
	t        *testing.T
	wantPath string
}

func (h v1CaptureHandler) ServeHTTP(_ http.ResponseWriter, r *http.Request) {
	h.t.Helper()
	if r.URL.Path != h.wantPath {
		h.t.Fatalf("rewritten path = %q, want %q", r.URL.Path, h.wantPath)
	}
}

func v1Request(path string) *http.Request {
	return httptest.NewRequest(http.MethodGet, path, nil)
}

type v1HeaderRecorder struct {
	header http.Header
	code   int
}

func (w *v1HeaderRecorder) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *v1HeaderRecorder) Write(b []byte) (int, error) {
	return len(b), nil
}

func (w *v1HeaderRecorder) WriteHeader(code int) {
	w.code = code
}

type v1OKHandler struct{}

func (v1OKHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func TestRunVersionFlagPrintsAndExitsZero(t *testing.T) {
	t.Parallel()
	if got := run([]string{"--version"}, func(string) string { return "" }, os.Stderr); got != 0 {
		t.Fatalf("run --version = %d, want 0", got)
	}
}

func TestCoreShutdownTimeoutDefaultsToThirtySeconds(t *testing.T) {
	t.Parallel()
	if got := coreShutdownTimeout(nil); got.String() != "30s" {
		t.Fatalf("default shutdown timeout = %s, want 30s", got)
	}
	if got := coreShutdownTimeout(func(string) string { return "bogus" }); got.String() != "30s" {
		t.Fatalf("invalid shutdown timeout = %s, want 30s fallback", got)
	}
	if got := coreShutdownTimeout(func(string) string { return "5s" }); got.String() != "5s" {
		t.Fatalf("shutdown timeout = %s, want 5s", got)
	}
}

func TestReadCoreSunsetDateDefaultsPinned(t *testing.T) {
	t.Parallel()
	const want = "Thu, 01 Jul 2027 00:00:00 GMT"
	if got := readCoreSunsetDate(nil); got != want {
		t.Fatalf("default sunset = %q, want %q", got, want)
	}
	if got := readCoreSunsetDate(func(string) string { return "bogus" }); got != want {
		t.Fatalf("invalid sunset = %q, want %q", got, want)
	}
}

func TestV1PrefixAliasMiddlewareRewrites(t *testing.T) {
	t.Parallel()
	next := v1PrefixAliasMiddleware(v1CaptureHandler{t: t, wantPath: "/api/v0/repositories"})
	next.ServeHTTP(nil, v1Request("/api/v1/repositories"))
}

func TestCoreOuterMiddlewareV1CarriesNoDeprecation(t *testing.T) {
	t.Parallel()
	// The production outer chain must leave /api/v1/ responses free of
	// Deprecation/Sunset (v1 is the current spelling, not the deprecated
	// one) while /api/v0/ responses keep both headers. wrapCoreAPIMiddleware
	// is the exact chain serve() installs, so this pins the nesting order,
	// not the individual middlewares.
	v1Rec := &v1HeaderRecorder{}
	wrapCoreAPIMiddleware(v1CaptureHandler{t: t, wantPath: "/api/v0/repositories"}, "test-sunset").
		ServeHTTP(v1Rec, v1Request("/api/v1/repositories"))
	if got := v1Rec.Header().Get("Sunset"); got != "" {
		t.Fatalf("/api/v1/ Sunset = %q, want empty (rewrite runs inside the header middleware)", got)
	}
	if got := v1Rec.Header().Get("Deprecation"); got != "" {
		t.Fatalf("/api/v1/ Deprecation = %q, want empty", got)
	}

	v0Rec := &v1HeaderRecorder{}
	wrapCoreAPIMiddleware(v1OKHandler{}, "test-sunset").
		ServeHTTP(v0Rec, v1Request("/api/v0/repositories"))
	if got := v0Rec.Header().Get("Sunset"); got != "test-sunset" {
		t.Fatalf("/api/v0/ Sunset = %q, want test-sunset", got)
	}
	if got := v0Rec.Header().Get("Deprecation"); got != "true" {
		t.Fatalf("/api/v0/ Deprecation = %q, want true", got)
	}
}

func TestDeprecationHeadersMiddlewareSetsSunset(t *testing.T) {
	t.Parallel()
	rec := &v1HeaderRecorder{}
	deprecationHeadersMiddleware(v1OKHandler{}, "test-sunset").ServeHTTP(rec, v1Request("/api/v0/repositories"))
	if rec.Header().Get("Sunset") != "test-sunset" || rec.Header().Get("Deprecation") != "true" {
		t.Fatalf("deprecation headers = %v, want Sunset+Deprecation", rec.Header())
	}
	rec2 := &v1HeaderRecorder{}
	deprecationHeadersMiddleware(v1OKHandler{}, "test-sunset").ServeHTTP(rec2, v1Request("/other"))
	if rec2.Header().Get("Sunset") != "" {
		t.Fatalf("non-/api/v0/ path must not carry Sunset, got %v", rec2.Header())
	}
}

func TestCoreDeferredHandlerStartsWith503(t *testing.T) {
	t.Parallel()
	h := &coreDeferredHandler{}
	rec := &v1HeaderRecorder{code: 200}
	h.ServeHTTP(rec, v1Request("/api/v0/repositories"))
	if rec.code != 503 {
		t.Fatalf("unset deferred handler = %d, want 503", rec.code)
	}
}

func TestAdminProofExternalFromEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{"one enables", "1", true},
		{"padded one enables", " 1 ", true},
		{"empty disables", "", false},
		{"zero disables", "0", false},
		{"true word disables", "true", false},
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
			if got := adminProofExternalFromEnv(getenv); got != tc.want {
				t.Fatalf("adminProofExternalFromEnv(%q) = %v, want %v", tc.value, got, tc.want)
			}
			if gotKey != "ESHU_CORE_ADMIN_PROOF_EXTERNAL" {
				t.Fatalf("read key = %q, want ESHU_CORE_ADMIN_PROOF_EXTERNAL", gotKey)
			}
		})
	}
}

func TestSplitCoreEnvListSkipsBlanks(t *testing.T) {
	t.Parallel()
	got := splitCoreEnvList("a,, b ,")
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("splitCoreEnvList = %q, want [a b]", strings.Join(got, ","))
	}
}

// TestCoreMetricsMountIsIntentionallyUnfrozen pins /metrics as a deliberate
// carve-out: an infrastructure scrape endpoint mounted by the binary, never
// forwarded by the satellite, hence absent from the frozen served-method
// list by design rather than by drift. A nil handler mounts nothing.
func TestCoreMetricsMountIsIntentionallyUnfrozen(t *testing.T) {
	t.Parallel()
	served := false
	mux := http.NewServeMux()
	mountCoreMetrics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))(mux, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !served {
		t.Fatalf("/metrics = %d served=%v, want 200 served=true", rec.Code, served)
	}
	bare := http.NewServeMux()
	mountCoreMetrics(nil)(bare, nil)
	rec2 := httptest.NewRecorder()
	bare.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("/metrics with nil handler = %d, want 404 (unmounted)", rec2.Code)
	}
}

func TestResolveSupplyChainImpactWinnersReadStartupWarnOncePerProcess(t *testing.T) {
	t.Parallel()

	longBogus := strings.Repeat("invalid-value-", 20)
	for _, tc := range []struct {
		name       string
		env        string
		want       bool
		wantWarns  int
		wantReason string
	}{
		{name: "default unset", env: "", want: true, wantWarns: 0},
		{name: "explicit true", env: "true", want: true, wantWarns: 0},
		{name: "explicit false", env: "false", want: false, wantWarns: 1, wantReason: "explicit_false"},
		{name: "invalid non-empty", env: longBogus, want: false, wantWarns: 1, wantReason: "invalid_bool"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			getenv := func(key string) string {
				if key == query.SupplyChainImpactWinnersReadEnv {
					return tc.env
				}
				return ""
			}
			got := resolveSupplyChainImpactWinnersRead(getenv, logger)
			if got != tc.want {
				t.Fatalf("resolveSupplyChainImpactWinnersRead(%q) = %v, want %v", tc.env, got, tc.want)
			}
			// Mirror core-api startup: BuildCoreRouter also reads the env for
			// the supply-chain handler, and must NOT emit a duplicate WARN.
			if _, err := query.BuildCoreRouter(query.CoreServeDeps{
				Profile: query.ProfileProduction,
				Getenv:  getenv,
				Logger:  logger,
			}); err != nil {
				t.Fatalf("BuildCoreRouter: %v", err)
			}
			logs := buf.String()
			warnCount := strings.Count(logs, "supply_chain.impact.winners_read.disabled")
			if warnCount != tc.wantWarns {
				t.Fatalf("winners_read.disabled warn count = %d, want %d; logs=%q", warnCount, tc.wantWarns, logs)
			}
			if tc.wantReason != "" {
				if !strings.Contains(logs, "reason="+tc.wantReason) {
					t.Fatalf("logs missing reason=%s: %q", tc.wantReason, logs)
				}
				if !strings.Contains(logs, "unmaintained after the PR-C2 write stop") ||
					!strings.Contains(logs, "stale pre-write-stop rows until retention removes them") {
					t.Fatalf("logs missing retention-accurate PR-C2 wording: %q", logs)
				}
			}
			if tc.env == longBogus && strings.Contains(logs, longBogus) {
				t.Fatalf("logs leaked raw unbounded env value: %q", logs)
			}
		})
	}

	t.Run("nil logger and nil getenv are safe", func(t *testing.T) {
		t.Parallel()
		if got := resolveSupplyChainImpactWinnersRead(func(string) string { return "false" }, nil); got {
			t.Fatal("nil logger with false = true, want false")
		}
		if got := resolveSupplyChainImpactWinnersRead(nil, nil); !got {
			t.Fatal("nil getenv and nil logger = false, want true")
		}
	})
}

func TestCoreServeMuxWiresNVDBaselineTripCloseRoute(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("pgx", "postgres://127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const adminToken = "test-shared-admin-token"
	mux, err := query.NewCoreServeMux(query.CoreServeDeps{
		DB:                        db,
		Profile:                   query.ProfileProduction,
		APIKey:                    adminToken,
		AuthEnforcementConfigured: true,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}

	unauthReq := httptest.NewRequest(http.MethodPost, "/api/v0/admin/nvd-baseline-trip/close", strings.NewReader(`{}`))
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated close status = %d, want 401; body: %s", unauthRec.Code, unauthRec.Body.String())
	}

	authReq := httptest.NewRequest(http.MethodPost, "/api/v0/admin/nvd-baseline-trip/close", strings.NewReader(`{}`))
	authReq.Header.Set("Authorization", "Bearer "+adminToken)
	authReq.Header.Set("Content-Type", "application/json")
	authRec := httptest.NewRecorder()
	mux.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusBadRequest || !strings.Contains(authRec.Body.String(), "baseline_run_id") {
		t.Fatalf("authenticated close with empty body = %d %s, want 400 naming baseline_run_id (proves route and Postgres latch store are wired)",
			authRec.Code, authRec.Body.String())
	}
}

func TestCoreServeMuxWiresNVDBaselineControlRoutes(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("pgx", "postgres://127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const adminToken = "test-shared-admin-token"
	mux, err := query.NewCoreServeMux(query.CoreServeDeps{
		DB:                        db,
		Profile:                   query.ProfileProduction,
		APIKey:                    adminToken,
		AuthEnforcementConfigured: true,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v0/admin/nvd-baseline/pause", `{}`},
		{http.MethodPost, "/api/v0/admin/nvd-baseline/resume", `{}`},
		{http.MethodGet, "/api/v0/admin/nvd-baseline/status", ""},
	} {
		unauthReq := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		unauthRec := httptest.NewRecorder()
		mux.ServeHTTP(unauthRec, unauthReq)
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauth status = %d, want 401; body: %s", tc.method, tc.path, unauthRec.Code, unauthRec.Body.String())
		}

		authReq := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		authReq.Header.Set("Authorization", "Bearer "+adminToken)
		if tc.body != "" {
			authReq.Header.Set("Content-Type", "application/json")
		}
		authRec := httptest.NewRecorder()
		mux.ServeHTTP(authRec, authReq)
		if authRec.Code != http.StatusBadRequest || !strings.Contains(authRec.Body.String(), "baseline_run_id") {
			t.Fatalf("%s %s authenticated empty request = %d %s, want 400 naming baseline_run_id (proves route and Postgres control store are wired)",
				tc.method, tc.path, authRec.Code, authRec.Body.String())
		}
	}
}
