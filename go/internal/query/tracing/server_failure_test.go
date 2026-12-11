// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tracing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	serverFailureMessage = "example read failed"
	serverFailureSecret  = "private pq: password authentication failed for user eshu"
)

// serverFailureCase is one input to the shared server-failure answer and the
// status, span status, and span events it must produce.
type serverFailureCase struct {
	name          string
	status        int
	err           error
	cancelRequest bool
	wantStatus    int
	wantSpanError bool
	wantCanceled  bool
}

func serverFailureCases() []serverFailureCase {
	return []serverFailureCase{
		{"backend failure answers 500", http.StatusInternalServerError, errors.New(serverFailureSecret), false, http.StatusInternalServerError, true, false},
		{"route budget answers 504", http.StatusGatewayTimeout, fmt.Errorf("%s: %w", serverFailureSecret, context.DeadlineExceeded), false, http.StatusGatewayTimeout, true, false},
		{"unsupported status answers 500", http.StatusBadRequest, errors.New(serverFailureSecret), false, http.StatusInternalServerError, true, false},
		{"client cancel answers 499", http.StatusInternalServerError, fmt.Errorf("%s: %w", serverFailureSecret, context.Canceled), true, querycontract.StatusClientClosedRequest, false, true},
		{"client cancel wins over 504", http.StatusGatewayTimeout, fmt.Errorf("%s: %w", serverFailureSecret, context.Canceled), true, querycontract.StatusClientClosedRequest, false, true},
		{"canceled error on a live request answers 500", http.StatusInternalServerError, fmt.Errorf("%s: %w", serverFailureSecret, context.Canceled), false, http.StatusInternalServerError, true, false},
		{"other error on a canceled request answers 500", http.StatusInternalServerError, errors.New(serverFailureSecret), true, http.StatusInternalServerError, true, false},
	}
}

// TestWriteServerFailure proves the writer answers a fixed body, never the
// backend text, marks the span as an error for a server fault, and reports a
// client cancel as 499 with an event instead of a span error.
func TestWriteServerFailure(t *testing.T) {
	t.Parallel()

	for _, tc := range serverFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder, ctx, span := startServerFailureSpan(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.cancelRequest {
				cancel()
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v0/example", nil).WithContext(ctx)
			rec := httptest.NewRecorder()

			WriteServerFailure(rec, req, tc.err, tc.status, serverFailureMessage)
			span.End()

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			assertServerFailureBody(t, rec.Body.String())
			assertServerFailureSpan(t, recorder.Ended(), tc)
		})
	}
}

// TestServerFailureEnvelope proves the envelope seam gives in-process callers
// the same status, fixed message, and span signal as the writer.
func TestServerFailureEnvelope(t *testing.T) {
	t.Parallel()

	for _, tc := range serverFailureCases() {
		if tc.status != http.StatusInternalServerError {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder, ctx, span := startServerFailureSpan(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.cancelRequest {
				cancel()
			}

			status, errEnv := ServerFailureEnvelope(ctx, tc.err, serverFailureMessage, "example.capability")
			span.End()

			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
			if errEnv == nil {
				t.Fatal("errEnv = nil, want an envelope")
			}
			if errEnv.Code != querycontract.ErrorCodeInternalError {
				t.Fatalf("errEnv.Code = %q, want %q", errEnv.Code, querycontract.ErrorCodeInternalError)
			}
			if errEnv.Message != serverFailureMessage {
				t.Fatalf("errEnv.Message = %q, want the fixed %q", errEnv.Message, serverFailureMessage)
			}
			if errEnv.Capability != "example.capability" {
				t.Fatalf("errEnv.Capability = %q, want %q", errEnv.Capability, "example.capability")
			}
			assertServerFailureSpan(t, recorder.Ended(), tc)
		})
	}
}

// TestClientCanceled pins the shared cancel predicate: only a canceled error
// on a canceled request is a client cancel, and for every server-failure case
// the predicate agrees with the 499 WriteServerFailure answers, so a caller
// that logs on ClientCanceled cannot drift from the status it writes.
func TestClientCanceled(t *testing.T) {
	t.Parallel()

	for _, tc := range serverFailureCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelRequest {
				cancel()
			}
			want := tc.wantStatus == querycontract.StatusClientClosedRequest
			if got := ClientCanceled(ctx, tc.err); got != want {
				t.Fatalf("ClientCanceled() = %v, want %v", got, want)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ClientCanceled(ctx, nil) {
		t.Fatal("ClientCanceled(canceled ctx, nil) = true, want false")
	}
	if !ClientCanceled(ctx, fmt.Errorf("read: %w", errors.Join(errors.New(serverFailureSecret), context.Canceled))) {
		t.Fatal("ClientCanceled(canceled ctx, joined canceled error) = false, want true")
	}
	deadlineCtx, deadlineCancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer deadlineCancel()
	if ClientCanceled(deadlineCtx, context.Canceled) {
		t.Fatal("ClientCanceled(deadline-exceeded ctx, Canceled) = true, want false")
	}
}

func startServerFailureSpan(t *testing.T) (*tracetest.SpanRecorder, context.Context, trace.Span) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, span := provider.Tracer(tracerName).Start(context.Background(), "query.example")
	return recorder, ctx, span
}

func assertServerFailureBody(t *testing.T, body string) {
	t.Helper()
	if !strings.Contains(body, serverFailureMessage) {
		t.Fatalf("body = %s, want the fixed %q", body, serverFailureMessage)
	}
	if strings.Contains(body, "private") {
		t.Fatalf("body = %s leaks the backend error text", body)
	}
}

func assertServerFailureSpan(t *testing.T, ended []sdktrace.ReadOnlySpan, tc serverFailureCase) {
	t.Helper()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(ended))
	}
	span := ended[0]
	hasException, hasCanceled := false, false
	for _, event := range span.Events() {
		switch event.Name {
		case "exception":
			hasException = true
		case ClientCanceledEvent:
			hasCanceled = true
			if len(event.Attributes) != 0 {
				t.Fatalf("%s event carries attributes %v, want none", ClientCanceledEvent, event.Attributes)
			}
		}
	}
	status := span.Status()
	if (status.Code == codes.Error) != tc.wantSpanError || hasException != tc.wantSpanError {
		t.Fatalf("span status = %v (%q), exception recorded = %v; want error recorded = %v",
			status.Code, status.Description, hasException, tc.wantSpanError)
	}
	if !tc.wantSpanError && status.Code != codes.Unset {
		t.Fatalf("span status = %v, want Unset for a client cancel", status.Code)
	}
	if tc.wantSpanError && status.Description != serverFailureMessage {
		t.Fatalf("span status description = %q, want the fixed %q", status.Description, serverFailureMessage)
	}
	if hasCanceled != tc.wantCanceled {
		t.Fatalf("%s event recorded = %v, want %v", ClientCanceledEvent, hasCanceled, tc.wantCanceled)
	}
}

// TestWriteGraphReadErrorMarksSnapshotExportRefusalOnSpan proves
// tracing.WriteGraphReadError marks the request span on a shared-snapshot
// export refusal while leaving transient graph-read unavailability Unset and
// returning false on unrecognized errors.
func TestWriteGraphReadErrorMarksSnapshotExportRefusalOnSpan(t *testing.T) {
	t.Parallel()

	t.Run("snapshot export refusal marks span", func(t *testing.T) {
		t.Parallel()
		for _, accept := range []string{querycontract.EnvelopeMIMEType, ""} {
			recorder, ctx, span := startServerFailureSpan(t)
			req := httptest.NewRequest(http.MethodPost, "/api/v0/code/topics/investigate", nil).WithContext(ctx)
			if accept != "" {
				req.Header.Set("Accept", accept)
			}
			rec := httptest.NewRecorder()
			refusal := fmt.Errorf("investigate code topic: %w", db.ErrSnapshotExportUnqualified)
			if !WriteGraphReadError(rec, req, refusal, "code_search.topic_investigation") {
				t.Fatalf("accept=%q: WriteGraphReadError did not claim refusal", accept)
			}
			span.End()
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("accept=%q: status = %d, want 503", accept, rec.Code)
			}
			if got := rec.Header().Get("Retry-After"); got != "" {
				t.Fatalf("accept=%q: Retry-After = %q, want empty", accept, got)
			}
			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			if ended[0].Status().Code != codes.Error || ended[0].Status().Description != querycontract.SnapshotExportUnqualifiedReason {
				t.Fatalf("span status = %+v, want Error/%q", ended[0].Status(), querycontract.SnapshotExportUnqualifiedReason)
			}
			if len(ended[0].Events()) == 0 {
				t.Fatal("expected refusal exception event on span")
			}
		}
	})

	t.Run("transient graph unavailable leaves span unset", func(t *testing.T) {
		t.Parallel()
		recorder, ctx, span := startServerFailureSpan(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/example", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		if !WriteGraphReadError(rec, req, querycontract.ErrGraphUnavailable, "code_search.topic_investigation") {
			t.Fatal("WriteGraphReadError did not claim ErrGraphUnavailable")
		}
		span.End()
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Fatalf("status=%d Retry-After=%q, want transient 503 with Retry-After", rec.Code, rec.Header().Get("Retry-After"))
		}
		ended := recorder.Ended()
		if len(ended) != 1 || ended[0].Status().Code != codes.Unset || len(ended[0].Events()) != 0 {
			t.Fatalf("transient 503 unexpectedly marked span: status=%+v events=%d", ended[0].Status(), len(ended[0].Events()))
		}
	})

	t.Run("unrecognized error returns false and leaves span unset", func(t *testing.T) {
		t.Parallel()
		recorder, ctx, span := startServerFailureSpan(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/example", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		if WriteGraphReadError(rec, req, errors.New("other error"), "code_search.topic_investigation") {
			t.Fatal("WriteGraphReadError claimed unrecognized error")
		}
		span.End()
		ended := recorder.Ended()
		if len(ended) != 1 || ended[0].Status().Code != codes.Unset || len(ended[0].Events()) != 0 {
			t.Fatalf("unclaimed error modified span: status=%+v events=%d", ended[0].Status(), len(ended[0].Events()))
		}
	})
}

func TestReplayCapturedResponse(t *testing.T) {
	t.Parallel()

	t.Run("replays captured status headers and body", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/status/hosted-readiness", nil)
		rec := httptest.NewRecorder()
		hdr := http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}}
		ReplayCapturedResponse(rec, req, &CapturedResponse{
			Status: http.StatusNotFound,
			Header: hdr,
			Body:   []byte("missing"),
		})
		if rec.Code != http.StatusNotFound || rec.Body.String() != "missing" || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("got code=%d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
		}
	})

	t.Run("zero status falls back to WriteServerFailure 500", func(t *testing.T) {
		t.Parallel()
		recorder, ctx, span := startServerFailureSpan(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		ReplayCapturedResponse(rec, req, &CapturedResponse{})
		span.End()
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if len(recorder.Ended()) != 1 || recorder.Ended()[0].Status().Code != codes.Error {
			t.Fatalf("expected error span on missing status replay")
		}
	})
}
