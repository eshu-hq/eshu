// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package metrics

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// resetAPIRequestMetricsForTest rebinds the lazily registered request
// instruments so a test can register them against its own meter provider
// regardless of test ordering.
func resetAPIRequestMetricsForTest() {
	apiRequestInstrumentsOnce = sync.Once{}
	apiRequestInstrumentsVal = nil
}

func TestRequestMetricsMiddlewareEmitsPerEndpointMetrics(t *testing.T) {
	// Not parallel: installs a process-global meter provider.
	//
	// This setup is intentionally not routed through the shared
	// withPackageMetricReader (metric_reader_test.go): that helper returns a
	// *sdkmetric.ManualReader, but this test needs to assert against scraped
	// Prometheus exposition text, so it wires a Prometheus registry and
	// otelprom.Exporter as its sdkmetric.Reader instead. Generalizing the
	// shared helper to accept either reader type is possible but not free —
	// it would touch this already-passing, unrelated test's setup for a
	// concern (the OTel global-proxy delegate-once) that request-metrics
	// instruments do not actually have: apiRequestMetrics (request.go)
	// already calls otel.Meter(apiRequestMeterName) from *inside*
	// apiRequestInstrumentsOnce.Do, the same in-once resolution
	// initImageQueryInstruments/initTagHistoryQueryInstruments were fixed to
	// use. Being immune has nothing to do with this being the only
	// Prometheus-backed test in the package (file-order luck is irrelevant to
	// whether a meter is captured outside a sync.Once) — it is immune because
	// apiRequestInstrumentsVal was never cached that way to begin with. Left
	// alone rather than forced into the shared shape.
	registry := prometheus.NewRegistry()
	exporter, err := otelprom.New(otelprom.WithRegisterer(registry))
	if err != nil {
		t.Fatalf("otelprom.New() error = %v", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown meter provider: %v", err)
		}
	})

	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	resetAPIRequestMetricsForTest()
	t.Cleanup(resetAPIRequestMetricsForTest)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/v0/boom", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	handler := RequestMiddleware(mux)

	// Exercise a success, a server error, and an unmatched route.
	for _, target := range []string{"/api/v0/ok", "/api/v0/boom", "/api/v0/missing"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	}

	scrape := scrapeMetrics(t, registry)

	// Duration histogram emits per-route series including status class.
	for _, want := range []string{
		`eshu_dp_api_request_duration_seconds_count{`,
		`route="GET /api/v0/ok"`,
		`status_class="2xx"`,
		`route="GET /api/v0/boom"`,
		`status_class="5xx"`,
		`route="unmatched"`,
	} {
		if !strings.Contains(scrape, want) {
			t.Fatalf("scrape missing %q\n--- scrape ---\n%s", want, scrape)
		}
	}

	// Server errors increment the error counter for the failing route only.
	if !strings.Contains(scrape, `eshu_dp_api_request_errors_total{`) {
		t.Fatalf("scrape missing eshu_dp_api_request_errors_total\n%s", scrape)
	}
	if strings.Contains(scrape, `eshu_dp_api_request_errors_total{`) &&
		!strings.Contains(scrape, `route="GET /api/v0/boom"`) {
		t.Fatalf("error counter missing failing route label\n%s", scrape)
	}
}

func TestRequestMetricsMiddlewareNilMuxIsNotFound(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	RequestMiddleware(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil mux status = %d, want %d", rec.Code, http.StatusNotFound)
	}

	mux := http.NewServeMux()
	recNilNext := httptest.NewRecorder()
	RequestMiddlewareWithHandler(mux, nil).ServeHTTP(recNilNext, httptest.NewRequest(http.MethodGet, "/x", nil))
	if recNilNext.Code != http.StatusNotFound {
		t.Fatalf("nil next status = %d, want %d", recNilNext.Code, http.StatusNotFound)
	}
}

func TestRequestMiddlewareWithHandlerInvokesNextAndResolvesMuxPattern(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/status/pipeline", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("inner mux should not be called directly when custom next handles request")
	})
	calledNext := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calledNext = true
		w.Header().Set("X-Wrapped", "yes")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	rec := httptest.NewRecorder()
	RequestMiddlewareWithHandler(mux, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/status/pipeline", nil))
	if !calledNext {
		t.Fatal("custom next handler was not invoked")
	}
	if rec.Code != http.StatusOK || rec.Header().Get("X-Wrapped") != "yes" {
		t.Fatalf("got status=%d X-Wrapped=%q, want 200 yes", rec.Code, rec.Header().Get("X-Wrapped"))
	}
}

func TestStatusCapturingResponseWriterDefaultsTo200(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	w := &statusCapturingResponseWriter{ResponseWriter: rec, status: http.StatusOK}
	_, _ = w.Write([]byte("body without explicit WriteHeader"))
	if w.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 when handler writes a body without WriteHeader", w.status)
	}
	if w.Unwrap() != rec {
		t.Fatal("Unwrap() should return the underlying ResponseWriter")
	}
}

// flushHijackRecorder is a minimal http.ResponseWriter that also implements
// http.Flusher and http.Hijacker so a test can assert the metrics wrapper
// forwards those optional streaming interfaces to the underlying writer.
type flushHijackRecorder struct {
	header   http.Header
	status   int
	flushed  bool
	hijacked bool
	buf      strings.Builder
}

func (w *flushHijackRecorder) Header() http.Header         { return w.header }
func (w *flushHijackRecorder) WriteHeader(code int)        { w.status = code }
func (w *flushHijackRecorder) Write(b []byte) (int, error) { return w.buf.Write(b) }
func (w *flushHijackRecorder) Flush()                      { w.flushed = true }
func (w *flushHijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return nil, nil, nil
}

// TestStatusCapturingResponseWriterForwardsFlush proves the metrics wrapper
// preserves http.Flusher so SSE handlers (handleAskSSE) can stream. Issue #3381:
// the wrapper previously embedded http.ResponseWriter without a Flush method, so
// w.(http.Flusher) failed and the Ask SSE endpoint returned 500.
func TestStatusCapturingResponseWriterForwardsFlush(t *testing.T) {
	t.Parallel()

	underlying := &flushHijackRecorder{header: make(http.Header)}
	w := &statusCapturingResponseWriter{ResponseWriter: underlying, status: http.StatusOK}

	flusher, ok := any(w).(http.Flusher)
	if !ok {
		t.Fatal("statusCapturingResponseWriter must implement http.Flusher")
	}
	flusher.Flush()
	if !underlying.flushed {
		t.Fatal("Flush() must forward to the underlying ResponseWriter")
	}
}

// TestStatusCapturingResponseWriterForwardsHijack proves the wrapper preserves
// http.Hijacker when the underlying writer supports it, so connection-upgrade
// handlers keep working behind the metrics middleware.
func TestStatusCapturingResponseWriterForwardsHijack(t *testing.T) {
	t.Parallel()

	underlying := &flushHijackRecorder{header: make(http.Header)}
	w := &statusCapturingResponseWriter{ResponseWriter: underlying, status: http.StatusOK}

	hijacker, ok := any(w).(http.Hijacker)
	if !ok {
		t.Fatal("statusCapturingResponseWriter must implement http.Hijacker")
	}
	if _, _, err := hijacker.Hijack(); err != nil {
		t.Fatalf("Hijack() error = %v", err)
	}
	if !underlying.hijacked {
		t.Fatal("Hijack() must forward to the underlying ResponseWriter")
	}
}

// TestStatusCapturingResponseWriterFlushWithoutUnderlyingFlusher proves Flush is
// a safe no-op when the underlying writer is not an http.Flusher, so wrapping a
// non-streaming writer never panics.
func TestStatusCapturingResponseWriterFlushWithoutUnderlyingFlusher(t *testing.T) {
	t.Parallel()

	underlying := &noFlushWriter{header: make(http.Header)}
	w := &statusCapturingResponseWriter{ResponseWriter: underlying, status: http.StatusOK}

	flusher, ok := any(w).(http.Flusher)
	if !ok {
		t.Fatal("statusCapturingResponseWriter must implement http.Flusher")
	}
	flusher.Flush() // must not panic when underlying lacks Flush
}

func scrapeMetrics(t *testing.T, registry *prometheus.Registry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	promhttp.HandlerFor(registry, promhttp.HandlerOpts{}).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scrape status = %d, want 200", rec.Code)
	}
	return rec.Body.String()
}

// noFlushWriter is an http.ResponseWriter that deliberately does not
// implement http.Flusher, so the Flush-forwarding test can prove the
// status-capturing writer degrades to a no-op instead of panicking.
type noFlushWriter struct {
	header http.Header
	code   int
	buf    strings.Builder
}

func (w *noFlushWriter) Header() http.Header         { return w.header }
func (w *noFlushWriter) WriteHeader(code int)        { w.code = code }
func (w *noFlushWriter) Write(b []byte) (int, error) { return w.buf.Write(b) }
