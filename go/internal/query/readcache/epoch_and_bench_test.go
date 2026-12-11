// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// TestAuthContextFieldsAccountedInCacheKey guards against future fields added
// to auth.AuthContext silently bypassing cache-key isolation (#12490).
func TestAuthContextFieldsAccountedInCacheKey(t *testing.T) {
	t.Parallel()

	accounted := map[string]bool{
		// Hashed into BuildCacheKey:
		"Mode":                         true,
		"TenantID":                     true,
		"WorkspaceID":                  true,
		"SubjectClass":                 true,
		"PolicyRevisionHash":           true,
		"AllScopes":                    true,
		"AllowedScopeIDs":              true,
		"AllowedRepositoryIDs":         true,
		"PermissionCatalogEnforced":    true,
		"AllowedPermissionFeatures":    true,
		"AllowedPermissionDataClasses": true,
		// Explicitly audited as unread by all GET routes in the 4 cached families:
		"SubjectIDHash":            true,
		"RoleIDs":                  true,
		"ExternalProviderConfigID": true,
	}

	typ := reflect.TypeOf(auth.AuthContext{})
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if !accounted[name] {
			t.Errorf("auth.AuthContext field %q is not classified in readcache BuildCacheKey; hash it or audit and register why it is safe to omit", name)
		}
	}
}

// TestPostPurgeRequestDoesNotJoinPrePurgeFlight proves P2-1/P2-2: a request
// arriving after PurgeFamily runs in a new epoch and never joins a stale
// pre-purge in-flight fetch.
func TestPostPurgeRequestDoesNotJoinPrePurgeFlight(t *testing.T) {
	t.Parallel()

	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/supply-chain/impact/findings", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			close(startedFirst)
			<-releaseFirst
			_, _ = w.Write([]byte(`{"version":"pre-purge"}`))
			return
		}
		_, _ = w.Write([]byte(`{"version":"post-purge"}`))
	})

	cache := New(DefaultConfig(), nil)
	handler := Middleware(mux, mux, cache)

	var wg sync.WaitGroup
	rec1 := httptest.NewRecorder()
	wg.Add(1)
	go func() {
		defer wg.Done()
		handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	}()

	<-startedFirst
	cache.PurgeFamily(context.Background(), FamilySupplyChain)

	// Request 2 arrives after purge while request 1 is still in flight; it must
	// start a fresh flight in the new epoch and receive post-purge data.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	if rec2.Body.String() != `{"version":"post-purge"}` {
		t.Fatalf("post-purge request got %q, want post-purge (joined stale pre-purge flight)", rec2.Body.String())
	}

	close(releaseFirst)
	wg.Wait()

	if calls.Load() != 2 {
		t.Fatalf("backend calls = %d, want 2", calls.Load())
	}

	// Subsequent read must see the post-purge cached entry, never overwritten by flight 1.
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings", nil))
	if rec3.Body.String() != `{"version":"post-purge"}` {
		t.Fatalf("cached entry after flight 1 completed = %q, want post-purge", rec3.Body.String())
	}
}

// TestMiddlewareRePanicsErrAbortHandler pins P2-3: http.ErrAbortHandler is
// re-panicked instead of converted into a 500 response.
func TestMiddlewareRePanicsErrAbortHandler(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/security/findings", func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})

	cache := New(DefaultConfig(), nil)
	handler := Middleware(mux, mux, cache)

	defer func() {
		r := recover()
		if r != http.ErrAbortHandler {
			t.Fatalf("recovered = %#v, want http.ErrAbortHandler", r)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil))
}

// BenchmarkReadCacheMiddleware measures uncached vs warm-hit vs 16-way
// singleflight-coalesced latency for a simulated 2ms backend read (#12490).
func BenchmarkReadCacheMiddleware(b *testing.B) {
	payload := []byte(`{"items":[{"id":"finding-1","severity":"high"}],"count":1}`)
	newMux := func(delay time.Duration, calls *atomic.Int64) *http.ServeMux {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/v0/security/findings", func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if delay > 0 {
				time.Sleep(delay)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		})
		return mux
	}

	b.Run("uncached_2ms_backend", func(b *testing.B) {
		var calls atomic.Int64
		mux := newMux(2*time.Millisecond, &calls)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=50", nil))
		}
		b.ReportMetric(float64(calls.Load())/float64(b.N), "backend_calls/op")
	})

	b.Run("warm_cache_hit", func(b *testing.B) {
		var calls atomic.Int64
		mux := newMux(2*time.Millisecond, &calls)
		h := Middleware(mux, mux, New(DefaultConfig(), nil))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=50", nil))
		calls.Store(0)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=50", nil))
		}
		b.ReportMetric(float64(calls.Load())/float64(b.N), "backend_calls/op")
	})

	b.Run("singleflight_16way_coalesced", func(b *testing.B) {
		var calls atomic.Int64
		mux := newMux(2*time.Millisecond, &calls)
		cfg := DefaultConfig()
		cfg.TTL = 0 // exercise pure singleflight coalescing on every iteration
		h := Middleware(mux, mux, New(cfg, nil))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var wg sync.WaitGroup
			wg.Add(16)
			for g := 0; g < 16; g++ {
				go func() {
					defer wg.Done()
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=50", nil))
				}()
			}
			wg.Wait()
		}
		b.ReportMetric(float64(calls.Load())/float64(b.N), "backend_calls/batch16")
	})
}
