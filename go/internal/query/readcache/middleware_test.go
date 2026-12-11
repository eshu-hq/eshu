// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestMiddlewareDisabledPassThrough(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/security/findings", func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	cfg := DefaultConfig()
	cfg.Enabled = false
	handler := Middleware(mux, mux, New(cfg, nil))

	for range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Header().Get("ETag") != "" {
			t.Fatalf("disabled cache unexpectedly set ETag %q", rec.Header().Get("ETag"))
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (pure pass-through)", calls.Load())
	}
}

func TestMiddlewareCacheHeaders304NoCacheNoStoreAndHeaderAllowlist(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/security/findings", func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Eshu-Trace-Mode", "cached-ok")
		w.Header().Set("X-Eshu-Hop", "strip-me")
		w.Header().Set("Connection", "X-Eshu-Hop")
		w.Header().Set("X-Internal-Secret", "do-not-cache")
		w.Header().Set("Vary", "Origin")
		if n == 1 {
			_, _ = w.Write([]byte(`{"version":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"version":2}`))
	})

	cfg := DefaultConfig()
	cfg.TTL = 15 * time.Second
	cache := NewWithClock(cfg, nil, clock)
	handler := Middleware(mux, mux, cache)

	// 1. Cold miss.
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("miss status = %d, want 200", rec1.Code)
	}
	etag1 := rec1.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) {
		t.Fatalf("ETag = %q, want weak ETag", etag1)
	}
	if rec1.Header().Get("Age") != "" {
		t.Fatalf("miss Age = %q, want empty", rec1.Header().Get("Age"))
	}
	if got := rec1.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("miss Cache-Control = %q, want private, no-cache", got)
	}
	vary := rec1.Header().Get("Vary")
	for _, tok := range []string{"Origin", "Authorization", "Cookie", "Accept"} {
		if !strings.Contains(vary, tok) {
			t.Fatalf("Vary = %q, missing %q", vary, tok)
		}
	}

	// 2. Warm hit after 4s -> Age=4, private, no-cache, allowlisted headers only.
	advance(4 * time.Second)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
	if rec2.Code != http.StatusOK || rec2.Body.String() != `{"version":1}` {
		t.Fatalf("hit = (%d, %q), want (200, version 1)", rec2.Code, rec2.Body.String())
	}
	if rec2.Header().Get("Age") != "4" {
		t.Fatalf("hit Age = %q, want 4", rec2.Header().Get("Age"))
	}
	if rec2.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("hit Cache-Control = %q, want private, no-cache", rec2.Header().Get("Cache-Control"))
	}
	if rec2.Header().Get("X-Eshu-Trace-Mode") != "cached-ok" {
		t.Fatalf("hit X-Eshu-Trace-Mode = %q, want cached-ok", rec2.Header().Get("X-Eshu-Trace-Mode"))
	}
	if rec2.Header().Get("X-Eshu-Hop") != "" || rec2.Header().Get("X-Internal-Secret") != "" {
		t.Fatalf("hit leaked non-allowlisted headers: X-Eshu-Hop=%q X-Internal-Secret=%q",
			rec2.Header().Get("X-Eshu-Hop"), rec2.Header().Get("X-Internal-Secret"))
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	// 3. Matching If-None-Match -> 304 Not Modified with empty body.
	req304 := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	req304.Header.Set("If-None-Match", etag1)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req304)
	if rec3.Code != http.StatusNotModified || rec3.Body.Len() != 0 {
		t.Fatalf("304 = (%d, len=%d), want (304, len=0)", rec3.Code, rec3.Body.Len())
	}
	if rec3.Header().Get("ETag") != etag1 || rec3.Header().Get("Age") != "4" {
		t.Fatalf("304 headers ETag=%q Age=%q", rec3.Header().Get("ETag"), rec3.Header().Get("Age"))
	}

	// 4. Cache-Control: no-store bypasses read and does not overwrite cached version 1.
	reqNoStore := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	reqNoStore.Header.Set("Cache-Control", "no-store")
	rec4 := httptest.NewRecorder()
	handler.ServeHTTP(rec4, reqNoStore)
	if rec4.Code != http.StatusOK || rec4.Body.String() != `{"version":2}` {
		t.Fatalf("no-store = (%d, %q), want (200, version 2)", rec4.Code, rec4.Body.String())
	}
	// Cache should still serve version 1.
	recCheck := httptest.NewRecorder()
	handler.ServeHTTP(recCheck, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
	if recCheck.Body.String() != `{"version":1}` {
		t.Fatalf("no-store mutated cache: got %q, want version 1", recCheck.Body.String())
	}

	// 5. Cache-Control: no-cache (even with matching If-None-Match) bypasses read and repopulates cache.
	reqNoCache := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	reqNoCache.Header.Set("Cache-Control", "no-cache")
	reqNoCache.Header.Set("If-None-Match", etag1)
	rec5 := httptest.NewRecorder()
	handler.ServeHTTP(rec5, reqNoCache)
	if rec5.Code != http.StatusOK || rec5.Body.String() != `{"version":2}` {
		t.Fatalf("no-cache = (%d, %q), want (200, version 2)", rec5.Code, rec5.Body.String())
	}
	// Subsequent normal GET now hits repopulated version 2.
	rec6 := httptest.NewRecorder()
	handler.ServeHTTP(rec6, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
	if rec6.Body.String() != `{"version":2}` {
		t.Fatalf("after no-cache repopulate got %q, want version 2", rec6.Body.String())
	}

	// 6. Pragma: no-cache bypasses when Cache-Control is absent.
	beforeCalls := calls.Load()
	reqPragma := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	reqPragma.Header.Set("Pragma", "no-cache")
	rec7 := httptest.NewRecorder()
	handler.ServeHTTP(rec7, reqPragma)
	if calls.Load() != beforeCalls+1 {
		t.Fatalf("Pragma: no-cache did not bypass cache (calls=%d, want %d)", calls.Load(), beforeCalls+1)
	}
}

func TestMiddlewareFailClosedCacheability(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		setup     func(w http.ResponseWriter)
		wantCache bool
	}{
		{
			name: "200_json_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			},
			wantCache: true,
		},
		{
			name: "200_envelope_plus_json_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", querycontract.EnvelopeMIMEType)
				_, _ = w.Write([]byte(`{"data":{}}`))
			},
			wantCache: true,
		},
		{
			name: "500_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"boom"}`))
			},
			wantCache: false,
		},
		{
			name: "404_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"missing"}`))
			},
			wantCache: false,
		},
		{
			name: "text_plain_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("plain"))
			},
			wantCache: false,
		},
		{
			name: "set_cookie_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Add("Set-Cookie", "sid=secret; HttpOnly")
				_, _ = w.Write([]byte(`{"ok":true}`))
			},
			wantCache: false,
		},
		{
			name: "downstream_no_store_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "private, no-store")
				_, _ = w.Write([]byte(`{"ok":true}`))
			},
			wantCache: false,
		},
		{
			name: "oversized_not_cached",
			setup: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("x", 100) + `"}`))
			},
			wantCache: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v0/cloud/resources", func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				tc.setup(w)
			})
			cfg := DefaultConfig()
			cfg.MaxEntryBytes = 64
			handler := Middleware(mux, mux, New(cfg, nil))

			for range 2 {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources", nil))
			}

			wantCalls := int32(2)
			if tc.wantCache {
				wantCalls = 1
			}
			if calls.Load() != wantCalls {
				t.Fatalf("calls = %d, want %d", calls.Load(), wantCalls)
			}
		})
	}
}

func TestMiddlewareSingleflightCoalescingAndTTLZero(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/cloud/resources/summary", func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":42}`))
	})

	cfg := DefaultConfig()
	cfg.TTL = 0 // singleflight-only mode
	cache := New(cfg, nil)
	handler := Middleware(mux, mux, cache)

	const callers = 6
	var wg sync.WaitGroup
	codes := make([]int, callers)
	for i := range callers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx > 0 {
				<-started
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary", nil))
			codes[idx] = rec.Code
		}(i)
	}

	<-started
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("caller %d status = %d, want 200", i, code)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent calls = %d, want 1 (coalesced)", calls.Load())
	}

	// Because TTL == 0, a subsequent sequential call must hit backend again.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary", nil))
	if calls.Load() != 2 {
		t.Fatalf("sequential call with TTL=0 calls = %d, want 2", calls.Load())
	}
}

func TestMiddlewareCancellationDetachesSingleCallerAndCancelsWhenZeroWaiters(t *testing.T) {
	t.Parallel()

	t.Run("leader_cancels_joiner_succeeds", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		release := make(chan struct{})
		var backendCanceled atomic.Bool

		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v0/status/pipeline", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				backendCanceled.Store(true)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"health":"ok"}`))
		})

		handler := Middleware(mux, mux, New(DefaultConfig(), nil))

		leaderCtx, cancelLeader := context.WithCancel(context.Background())
		leaderDone := make(chan int, 1)
		go func() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/status/pipeline", nil).WithContext(leaderCtx))
			leaderDone <- rec.Code
		}()

		<-started
		joinerDone := make(chan int, 1)
		go func() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/status/pipeline", nil))
			joinerDone <- rec.Code
		}()

		// Give joiner a moment to register as waiter.
		time.Sleep(25 * time.Millisecond)
		cancelLeader()

		if code := <-leaderDone; code != querycontract.StatusClientClosedRequest {
			t.Fatalf("canceled leader status = %d, want 499", code)
		}
		close(release)
		if code := <-joinerDone; code != http.StatusOK {
			t.Fatalf("joiner status = %d, want 200", code)
		}
		if backendCanceled.Load() {
			t.Fatal("backend fetch was canceled despite active joiner")
		}
	})

	t.Run("all_waiters_cancel_cancels_backend", func(t *testing.T) {
		t.Parallel()

		started := make(chan struct{})
		backendCanceled := make(chan struct{})

		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v0/status/pipeline", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			close(backendCanceled)
		})

		handler := Middleware(mux, mux, New(DefaultConfig(), nil))

		ctx1, cancel1 := context.WithCancel(context.Background())
		ctx2, cancel2 := context.WithCancel(context.Background())
		code1 := make(chan int, 1)
		code2 := make(chan int, 1)

		go func() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/status/pipeline", nil).WithContext(ctx1))
			code1 <- rec.Code
		}()
		<-started
		go func() {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/status/pipeline", nil).WithContext(ctx2))
			code2 <- rec.Code
		}()

		time.Sleep(25 * time.Millisecond)
		cancel1()
		cancel2()

		if c := <-code1; c != querycontract.StatusClientClosedRequest {
			t.Fatalf("caller 1 status = %d, want 499", c)
		}
		if c := <-code2; c != querycontract.StatusClientClosedRequest {
			t.Fatalf("caller 2 status = %d, want 499", c)
		}
		select {
		case <-backendCanceled:
		case <-time.After(2 * time.Second):
			t.Fatal("backend fetch context was not canceled after last waiter disconnected")
		}
	})
}

func TestMiddlewarePanicRecoveryRemovesFlightAndDoesNotCache(t *testing.T) {
	t.Parallel()

	var attempt atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/security/posture", func(w http.ResponseWriter, _ *http.Request) {
		if attempt.Add(1) == 1 {
			close(started)
			<-release
			panic("simulated downstream panic")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"recovered":true}`))
	})

	cache := New(DefaultConfig(), nil)
	handler := Middleware(mux, mux, cache)

	res1 := make(chan int, 1)
	res2 := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
		res1 <- rec.Code
	}()
	<-started
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
		res2 <- rec.Code
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)

	if c := <-res1; c != http.StatusInternalServerError {
		t.Fatalf("leader panic status = %d, want 500", c)
	}
	if c := <-res2; c != http.StatusInternalServerError {
		t.Fatalf("joiner panic status = %d, want 500", c)
	}
	if n, _ := testCacheStats(cache); n != 0 {
		t.Fatalf("cache entries after panic = %d, want 0", n)
	}

	// Next request must start a fresh flight and succeed.
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil))
	if rec3.Code != http.StatusOK || rec3.Body.String() != `{"recovered":true}` {
		t.Fatalf("post-panic request = (%d, %q), want (200, recovered)", rec3.Code, rec3.Body.String())
	}
}

func TestMiddlewareSuppressionPostPurgesSupplyChainAndFencesInFlight(t *testing.T) {
	t.Parallel()

	var findingsVersion atomic.Int32
	findingsVersion.Store(1)
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/supply-chain/impact/findings", func(w http.ResponseWriter, _ *http.Request) {
		v := findingsVersion.Load()
		if v == 2 {
			close(inFlightStarted)
			<-inFlightRelease
		}
		w.Header().Set("Content-Type", "application/json")
		if v == 1 {
			_, _ = w.Write([]byte(`{"suppressed":false,"v":1}`))
			return
		}
		if v == 2 {
			_, _ = w.Write([]byte(`{"suppressed":false,"v":2}`))
			return
		}
		_, _ = w.Write([]byte(`{"suppressed":true,"v":3}`))
	})
	mux.HandleFunc("GET /api/v0/security/findings", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sec":1}`))
	})
	mux.HandleFunc("POST /api/v0/supply-chain/impact/suppressions", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fail") == "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"created":true}`))
	})

	cache := New(DefaultConfig(), nil)
	handler := Middleware(mux, mux, cache)

	// Warm supply_chain and security caches.
	recSC := httptest.NewRecorder()
	handler.ServeHTTP(recSC, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	recSec := httptest.NewRecorder()
	handler.ServeHTTP(recSec, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
	if n, _ := testCacheStats(cache); n != 2 {
		t.Fatalf("warm stats = %d, want 2", n)
	}

	// Failed 400 POST must NOT purge supply_chain.
	recFail := httptest.NewRecorder()
	handler.ServeHTTP(recFail, httptest.NewRequest(http.MethodPost, "/api/v0/supply-chain/impact/suppressions?fail=1", nil))
	if n, _ := testCacheStats(cache); n != 2 {
		t.Fatalf("after 400 POST stats = %d, want 2", n)
	}

	// 201 POST purges supply_chain only, leaving security cached.
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, "/api/v0/supply-chain/impact/suppressions", nil))
	if recOK.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want 201", recOK.Code)
	}
	if n, _ := testCacheStats(cache); n != 1 {
		t.Fatalf("after 201 POST stats = %d, want 1 (security only)", n)
	}

	// Epoch fence: start an in-flight v=2 fetch, run another 201 suppression
	// POST while it is in flight, then let v=2 finish -> v=2 must NOT be stored!
	findingsVersion.Store(2)
	inFlightDone := make(chan struct{})
	go func() {
		defer close(inFlightDone)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	}()
	<-inFlightStarted

	recOK2 := httptest.NewRecorder()
	handler.ServeHTTP(recOK2, httptest.NewRequest(http.MethodPost, "/api/v0/supply-chain/impact/suppressions", nil))
	if recOK2.Code != http.StatusCreated {
		t.Fatalf("second POST status = %d, want 201", recOK2.Code)
	}
	close(inFlightRelease)
	<-inFlightDone

	// Next GET must see v=3 (not stale v=2).
	findingsVersion.Store(3)
	recFresh := httptest.NewRecorder()
	handler.ServeHTTP(recFresh, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	if recFresh.Body.String() != `{"suppressed":true,"v":3}` {
		t.Fatalf("post-purge read = %q, want v=3 (in-flight pre-purge response must not populate cache)", recFresh.Body.String())
	}
}

func TestMiddlewareCrossTenantIsolationEndToEnd(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/security/findings", func(w http.ResponseWriter, r *http.Request) {
		authCtx, _ := auth.AuthContextFromContext(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tenant":"` + authCtx.TenantID + `"}`))
	})

	handler := Middleware(mux, mux, New(DefaultConfig(), nil))

	for _, tenant := range []string{"tenant-a", "tenant-b", "tenant-a"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:     auth.AuthModeScoped,
			TenantID: tenant,
		}))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		want := `{"tenant":"` + tenant + `"}`
		if rec.Body.String() != want {
			t.Fatalf("tenant %s got %q, want %q", tenant, rec.Body.String(), want)
		}
	}
}

func TestMiddlewareEmitsTelemetryMetricsAndSpan(t *testing.T) {
	// Not parallel: installs global tracer provider for span verification.
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(context.Background()) })

	inst, err := telemetry.NewInstruments(meterProvider.Meter(telemetry.DefaultSignalName))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	spanRecorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/supply-chain/advisories", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"advisories":[]}`))
	})
	mux.HandleFunc("POST /api/v0/supply-chain/impact/suppressions", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})

	handler := Middleware(mux, mux, New(DefaultConfig(), inst))

	// Miss -> Hit -> 304 -> Purge.
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/advisories", nil))
	etag := rec1.Header().Get("ETag")

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/advisories", nil))

	req304 := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/advisories", nil)
	req304.Header.Set("If-None-Match", etag)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req304)

	recPurge := httptest.NewRecorder()
	handler.ServeHTTP(recPurge, httptest.NewRequest(http.MethodPost, "/api/v0/supply-chain/impact/suppressions", nil))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	metricsByName := map[string]metricdata.Metrics{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			metricsByName[m.Name] = m
		}
	}

	reqSum := metricsByName["eshu_dp_query_read_cache_requests_total"].Data.(metricdata.Sum[int64])
	outcomes := map[string]int64{}
	for _, dp := range reqSum.DataPoints {
		if val, ok := dp.Attributes.Value("outcome"); ok {
			outcomes[val.AsString()] = dp.Value
		}
	}
	for _, wantOutcome := range []string{"miss", "hit", "not_modified"} {
		if outcomes[wantOutcome] != 1 {
			t.Fatalf("outcome %q count = %d, want 1 (all=%v)", wantOutcome, outcomes[wantOutcome], outcomes)
		}
	}

	evictSum := metricsByName["eshu_dp_query_read_cache_evictions_total"].Data.(metricdata.Sum[int64])
	if len(evictSum.DataPoints) != 1 || evictSum.DataPoints[0].Value != 1 {
		t.Fatalf("evictions = %+v, want 1 purge eviction", evictSum.DataPoints)
	}

	entriesGauge := metricsByName["eshu_dp_query_read_cache_entries"].Data.(metricdata.Gauge[int64])
	if len(entriesGauge.DataPoints) == 0 || entriesGauge.DataPoints[0].Value != 0 {
		t.Fatalf("entries gauge after purge = %+v, want 0", entriesGauge.DataPoints)
	}

	var foundSpan bool
	for _, s := range spanRecorder.Ended() {
		if s.Name() == telemetry.SpanQueryReadCache {
			foundSpan = true
			break
		}
	}
	if !foundSpan {
		t.Fatalf("missing span %q", telemetry.SpanQueryReadCache)
	}
}
