// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestCanonicalNodeWriterCreatesWriteAndRetractSpans(t *testing.T) {
	t.Parallel()

	spanRecorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	writer := NewCanonicalNodeWriter(&mockPhaseGroupExecutor{}, 500, nil).
		WithTracer(tracerProvider.Tracer("test"))

	err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		RepoID:       "repo-1",
		RepoPath:     "/repo",
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-1",
			Name:   "repo",
			Path:   "/repo",
		},
		Files: []canonical.FileRow{
			{Path: "/repo/main.go", RelativePath: "main.go", Name: "main.go", Language: "go", RepoID: "repo-1"},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	assertSpanEnded(t, spanRecorder.Ended(), telemetry.SpanCanonicalWrite)
	assertSpanEnded(t, spanRecorder.Ended(), telemetry.SpanCanonicalRetract)
}

func TestCanonicalNodeWriterMarksRetractSpanAndLogOnPhaseFailure(t *testing.T) {
	spanRecorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return telemetry.NewLoggerWithWriter(
			telemetry.Bootstrap{ServiceName: "test", ServiceNamespace: "test"},
			"test",
			"test",
			w,
		).Handler()
	})

	writer := NewCanonicalNodeWriter(&mockPhaseGroupExecutor{phaseGroupErr: errors.New("graph timeout")}, 500, nil).
		WithTracer(tracerProvider.Tracer("test"))

	err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		RepoID:       "repo-1",
		RepoPath:     "/repo",
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-1",
			Name:   "repo",
			Path:   "/repo",
		},
		Files: []canonical.FileRow{
			{Path: "/repo/main.go", RelativePath: "main.go", Name: "main.go", Language: "go", RepoID: "repo-1"},
		},
	})
	if err == nil {
		t.Fatal("Write() error = nil, want non-nil")
	}

	retractSpan := requireSpanEnded(t, spanRecorder.Ended(), telemetry.SpanCanonicalRetract)
	if got, want := retractSpan.Status().Code, codes.Error; got != want {
		t.Fatalf("retract span status = %v, want %v", got, want)
	}
	logEntry := decodeSingleJSONLog(t, logs.Bytes())
	for key, want := range map[string]string{
		"message":  "canonical phase failed",
		"phase":    "retract",
		"scope_id": "scope-1",
		"mode":     "phase_group",
		"trace_id": retractSpan.SpanContext().TraceID().String(),
		"span_id":  retractSpan.SpanContext().SpanID().String(),
	} {
		if got, _ := logEntry[key].(string); got != want {
			t.Fatalf("canonical failure log[%s] = %#v, want %q; log=%s", key, logEntry[key], want, logs.String())
		}
	}
}

func TestCanonicalNodeWriterMarksReconciliationRetractsForDriftMetrics(t *testing.T) {
	t.Parallel()

	exec := &mockPhaseGroupExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
		ScopeID:                  "scope-1",
		GenerationID:             "gen-2",
		RepoID:                   "repo-1",
		RepoPath:                 "/repo",
		ReconciliationProjection: true,
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-1",
			Name:   "repo",
			Path:   "/repo",
		},
		Files: []canonical.FileRow{
			{Path: "/repo/main.go", RelativePath: "main.go", Name: "main.go", Language: "go", RepoID: "repo-1"},
		},
		Entities: []canonical.EntityRow{
			{EntityID: "repo-1:function:main", Label: "Function", EntityName: "main", FilePath: "/repo/main.go", RepoID: "repo-1"},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if len(exec.phaseGroups) == 0 {
		t.Fatal("phase groups missing")
	}
	for _, group := range exec.phaseGroups {
		for _, stmt := range group {
			phase, _ := stmt.Parameters[sourcecypher.StatementMetadataPhaseKey].(string)
			marked, _ := stmt.Parameters[sourcecypher.StatementMetadataReconciliationDriftKey].(bool)
			switch phase {
			case "retract", "entity_retract":
				if stmt.Operation == sourcecypher.OperationCanonicalRetract && !marked {
					t.Fatalf("reconciliation retract statement phase %q missing drift marker: %#v", phase, stmt.Parameters)
				}
			case "repository_cleanup":
				if marked {
					t.Fatalf("repository cleanup must not be counted as reconciliation drift: %#v", stmt.Parameters)
				}
			}
		}
	}
}

func decodeSingleJSONLog(t *testing.T, data []byte) map[string]any {
	t.Helper()

	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(data), &entry); err != nil {
		t.Fatalf("decode log JSON: %v; log=%s", err, string(data))
	}
	return entry
}

func assertSpanEnded(t *testing.T, spans []sdktrace.ReadOnlySpan, want string) {
	t.Helper()

	_ = requireSpanEnded(t, spans, want)
}

func requireSpanEnded(t *testing.T, spans []sdktrace.ReadOnlySpan, want string) sdktrace.ReadOnlySpan {
	t.Helper()

	for _, span := range spans {
		if span.Name() == want {
			return span
		}
	}
	t.Fatalf("span %q not recorded; got %v", want, spanNamesForTest(spans))
	return nil
}

func spanNamesForTest(spans []sdktrace.ReadOnlySpan) []string {
	names := make([]string, 0, len(spans))
	for _, span := range spans {
		names = append(names, span.Name())
	}
	return names
}
