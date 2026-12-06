// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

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

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestWriteGraphReadErrorMapsOnlyGraphPolicyFailures(t *testing.T) {
	t.Parallel()
	const privateCause = "private.graph.invalid:7687"
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   ErrorCode
	}{
		{name: "unavailable", err: fmt.Errorf("%s: %w", privateCause, ErrGraphUnavailable), wantStatus: http.StatusServiceUnavailable, wantCode: ErrorCodeBackendUnavailable},
		{name: "policy deadline", err: fmt.Errorf("%s: %w", privateCause, ErrGraphReadDeadline), wantStatus: http.StatusGatewayTimeout, wantCode: ErrorCodeBackendTimeout},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v0/test", nil)
			req.Header.Set("Accept", EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			if !WriteGraphReadError(rec, req, test.err, "platform_impact.context_overview") {
				t.Fatal("WriteGraphReadError() handled = false, want true")
			}
			if rec.Code != test.wantStatus || !strings.Contains(rec.Body.String(), `"code":"`+string(test.wantCode)+`"`) {
				t.Fatalf("response = status %d body=%s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), privateCause) {
				t.Fatalf("response leaked private cause: %s", rec.Body.String())
			}
		})
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v0/test", nil)
	if WriteGraphReadError(rec, req, context.DeadlineExceeded, "platform_impact.context_overview") {
		t.Fatal("parent context deadline must not be mapped as graph-policy timeout")
	}
	if WriteGraphReadError(rec, req, errors.New("syntax error"), "platform_impact.context_overview") {
		t.Fatal("unrelated error must remain unhandled")
	}
}

func TestWriteGraphReadErrorMarksSnapshotExportRefusalOnSpan(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/topics/investigate", nil).WithContext(ctx)
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	refusal := fmt.Errorf("root wrapper: %w", db.ErrSnapshotExportUnqualified)
	if !WriteGraphReadError(rec, req, refusal, "code_search.topic_investigation") {
		t.Fatal("WriteGraphReadError() handled = false, want true")
	}
	span.End()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "" {
		t.Fatalf("Retry-After = %q, want empty", got)
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Status().Code != codes.Error ||
		ended[0].Status().Description != querycontract.SnapshotExportUnqualifiedReason || len(ended[0].Events()) == 0 {
		t.Fatalf("span not marked with refusal: %+v", ended)
	}
}
