// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// readSpanCanary stands in for backend error text that must never reach a
// body or a span description (#7674).
const readSpanCanary = "pq: password=hunter2 host=db.internal.example relation collector_instances"

// readSpanRoute is one terminal-failure read route and the store hook that
// makes its read fail.
type readSpanRoute struct {
	name    string
	path    string
	body    string
	message string
	fail    func(p fixtureParts, err error)
}

func readSpanRoutes() []readSpanRoute {
	return []readSpanRoute{
		{
			name: "collector failures", path: listRoute, body: listBody, message: listFailedMessage,
			fail: func(p fixtureParts, err error) { p.store.listFailErr = err },
		},
		{
			name: "acknowledgements", path: queryRoute, body: `{"instance_id":"alerts","limit":5}`, message: queryFailedMessage,
			fail: func(p fixtureParts, err error) { p.store.listErr = err },
		},
	}
}

// serveReadTraced serves one read through the mounted mux under a recording
// request span and returns the response and every ended span.
func serveReadTraced(t *testing.T, route readSpanRoute, err error, cancel bool) (*httptest.ResponseRecorder, []sdktrace.ReadOnlySpan) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, parent := provider.Tracer("terminal-failure-read-span-test").Start(context.Background(), "request")
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	if cancel {
		stop()
	}
	ctx = auth.ContextWithAuthContext(ctx, adminAuth())

	p := fixture(t)
	route.fail(p, err)
	mux := http.NewServeMux()
	p.handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	parent.End()
	return rec, recorder.Ended()
}

func requestSpan(t *testing.T, ended []sdktrace.ReadOnlySpan) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range ended {
		if span.Name() == "request" {
			return span
		}
	}
	t.Fatal("request span not recorded")
	return nil
}

func spanEvents(span sdktrace.ReadOnlySpan) (exceptions int, canceled bool) {
	for _, event := range span.Events() {
		if event.Name == "exception" {
			exceptions++
		}
		canceled = canceled || event.Name == tracing.ClientCanceledEvent
	}
	return exceptions, canceled
}

// TestTerminalFailureReadsMarkTheRequestSpanOnStoreFault pins that a store
// fault on either read answers the fixed 500 and marks the request span Error
// with that message and one recorded exception. The mark lives in
// markStoreFault, so dropping it silences the operator signal.
func TestTerminalFailureReadsMarkTheRequestSpanOnStoreFault(t *testing.T) {
	t.Parallel()
	for _, route := range readSpanRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			rec, ended := serveReadTraced(t, route, errors.New(readSpanCanary), false)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("code = %d, want 500: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), route.message) {
				t.Fatalf("body = %s, want the fixed %q", rec.Body.String(), route.message)
			}
			for _, fragment := range []string{"hunter2", "db.internal.example", "collector_instances", "pq:"} {
				if strings.Contains(rec.Body.String(), fragment) {
					t.Fatalf("body leaked %q: %s", fragment, rec.Body.String())
				}
			}
			span := requestSpan(t, ended)
			exceptions, canceled := spanEvents(span)
			status := span.Status()
			if status.Code != codes.Error || status.Description != route.message || exceptions != 1 || canceled {
				t.Fatalf("span status = %v (%q), exceptions = %d, canceled = %v; want Error (%q), 1, false",
					status.Code, status.Description, exceptions, canceled, route.message)
			}
		})
	}
}

// TestTerminalFailureReadsRecordClientCancelOnTheSpan pins that a client
// cancel answers 499 and leaves the request span Unset with only the
// client-cancel event.
func TestTerminalFailureReadsRecordClientCancelOnTheSpan(t *testing.T) {
	t.Parallel()
	for _, route := range readSpanRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			rec, ended := serveReadTraced(t, route, fmt.Errorf("%s: %w", readSpanCanary, context.Canceled), true)
			if rec.Code != querycontract.StatusClientClosedRequest {
				t.Fatalf("code = %d, want %d: %s", rec.Code, querycontract.StatusClientClosedRequest, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), route.message) {
				t.Fatalf("body = %s, want the fixed %q", rec.Body.String(), route.message)
			}
			span := requestSpan(t, ended)
			exceptions, canceled := spanEvents(span)
			if span.Status().Code != codes.Unset || exceptions != 0 || !canceled {
				t.Fatalf("span status = %v, exceptions = %d, %s = %v; want Unset, 0, true",
					span.Status().Code, exceptions, tracing.ClientCanceledEvent, canceled)
			}
		})
	}
}
