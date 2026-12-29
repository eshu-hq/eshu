// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// preV050StrictRequest mirrors the eshu-sdk/collector <= v0.4.1 wire Request
// shape (no trace_context field). Decoding with DisallowUnknownFields proves
// wire JSON emitted by extensionhost stays 100% compatible with pre-v0.5.0
// satellites across every protocol version.
type preV050StrictRequest struct {
	ProtocolVersion string                `json:"protocol_version"`
	Claim           sdkcollector.Claim    `json:"claim"`
	Contract        sdkcollector.Contract `json:"contract"`
	Config          map[string]any        `json:"config,omitempty"`
	Continuation    *PageContinuation     `json:"continuation,omitempty"`
}

type traceCapturingRunner struct {
	result      sdkcollector.Result
	err         error
	seenRequest Request
	seenJSON    []byte
	seenSpanCtx trace.SpanContext
	called      int
}

func (r *traceCapturingRunner) RunCollector(ctx context.Context, request Request) (sdkcollector.Result, error) {
	r.called++
	r.seenRequest = request
	r.seenSpanCtx = trace.SpanContextFromContext(ctx)
	r.seenJSON, _ = json.Marshal(request)
	if r.err != nil {
		return sdkcollector.Result{}, r.err
	}
	return r.result, nil
}

func TestSourceRunClaimOmitsWireTraceContextAndDecodesUnderPreV050StrictDecoder(t *testing.T) {
	t.Parallel()

	protocols := []string{
		component.CollectorSDKProtocolV1Alpha1,
		component.CollectorSDKProtocolV1Alpha2,
		component.CollectorSDKProtocolV1Alpha3,
		component.CollectorSDKProtocolV1Alpha4,
	}

	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()

			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			item := testWorkItem()
			manifest := testManifest()
			manifest.Spec.Runtime.SDKProtocol = protocol

			result := completeResult(item, testSDKFact(item))
			result.ProtocolVersion = protocol
			runner := &traceCapturingRunner{result: result}

			source, err := NewSource(Config{
				Manifest:            manifest,
				CollectorInstanceID: "scorecard-instance",
				ScopeKind:           scope.KindRepository,
				ConfigHandle:        "cfg-scorecard",
				Config:              map[string]any{"fixture": "scorecard"},
				Runner:              runner,
				Clock:               testObservedAt,
				Tracer:              tp.Tracer("test-extensionhost"),
			})
			if err != nil {
				t.Fatalf("NewSource(%s) error = %v, want nil", protocol, err)
			}

			req, _, err := source.buildRequestWithDeadline(context.Background(), item, item.LeaseExpiresAt)
			if err != nil {
				t.Fatalf("buildRequestWithDeadline() error = %v, want nil", err)
			}

			var relay claimRelay
			parentCtx, _, _ := testTraceSpanContext(t)
			if _, _, err := source.runClaim(parentCtx, req, &relay); err != nil {
				t.Fatalf("runClaim(%s) error = %v, want nil", protocol, err)
			}

			spans := exporter.GetSpans()
			if len(spans) != 1 {
				t.Fatalf("recorded spans = %d, want 1", len(spans))
			}
			span := spans[0]
			if span.Name != "extensionhost.run_claim" {
				t.Fatalf("span name = %q, want %q", span.Name, "extensionhost.run_claim")
			}
			if span.Status.Code == codes.Error {
				t.Fatalf("span status = %v, want non-error", span.Status)
			}
			attrs := make(map[string]string, len(span.Attributes))
			for _, kv := range span.Attributes {
				attrs[string(kv.Key)] = kv.Value.AsString()
			}
			if len(attrs) != 2 || attrs["collector_kind"] != string(item.CollectorKind) || attrs["protocol_version"] != protocol {
				t.Fatalf("span attributes = %v, want bounded {collector_kind, protocol_version} only", attrs)
			}
			if !runner.seenSpanCtx.IsValid() || runner.seenSpanCtx.TraceID() != span.SpanContext.TraceID() || runner.seenSpanCtx.SpanID() != span.SpanContext.SpanID() {
				t.Fatalf("runner ctx span = %v, want active span %v", runner.seenSpanCtx, span.SpanContext)
			}

			// Wire JSON must never carry trace_context and must decode cleanly
			// under a pre-v0.5.0 DisallowUnknownFields() decoder.
			if strings.Contains(string(runner.seenJSON), `"trace_context"`) {
				t.Fatalf("%s: marshaled wire JSON must omit trace_context: %s", protocol, runner.seenJSON)
			}
			var legacy preV050StrictRequest
			dec := json.NewDecoder(bytes.NewReader(runner.seenJSON))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&legacy); err != nil {
				t.Fatalf("%s: pre-v0.5.0 strict decode failed: %v\njson: %s", protocol, err, runner.seenJSON)
			}
			if legacy.ProtocolVersion != protocol {
				t.Fatalf("decoded protocol_version = %q, want %q", legacy.ProtocolVersion, protocol)
			}
		})
	}
}

func TestSourceRunClaimSpanRecordsErrorStatus(t *testing.T) {
	t.Parallel()

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	item := testWorkItem()
	runner := &traceCapturingRunner{err: errors.New("boom")}
	source, err := NewSource(Config{
		Manifest:            testManifest(),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		Clock:               testObservedAt,
		Tracer:              tp.Tracer("test-extensionhost"),
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	if _, _, err := source.NextClaimed(context.Background(), item); err == nil {
		t.Fatal("NextClaimed() error = nil, want runner failure")
	}

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("recorded spans = %d, want 1", len(spans))
	}
	if spans[0].Status.Code != codes.Error {
		t.Fatalf("span status code = %v, want codes.Error", spans[0].Status.Code)
	}
	if len(spans[0].Events) == 0 {
		t.Fatal("expected recorded error event on failed run_claim span")
	}
}

func TestSourceEndToEndProcessRunnerPreV050CompatAndEnvTracePropagation(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "trace_probe" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatalf("ReadAll(stdin): %v", err)
		}
		// Decode strictly using the pre-v0.5.0 Request shape (no trace_context field).
		var req preV050StrictRequest
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			t.Fatalf("strict pre-v0.5.0 decode failed: %v", err)
		}
		extractedCtx := sdkotel.ExtractTraceContext(context.Background(), nil)
		extractedSC := trace.SpanContextFromContext(extractedCtx)
		probe := map[string]any{
			"has_wire_trace_context": strings.Contains(string(raw), `"trace_context"`),
			"env_traceparent":        os.Getenv("TRACEPARENT"),
			"env_tracestate":         os.Getenv("TRACESTATE"),
			"extracted_trace_id":     extractedSC.TraceID().String(),
			"extracted_span_id":      extractedSC.SpanID().String(),
			"extracted_tracestate":   extractedSC.TraceState().String(),
		}
		out, _ := json.Marshal(probe)
		if err := os.WriteFile(os.Getenv("ESHU_TEST_TRACE_PROBE"), out, 0o600); err != nil {
			t.Fatalf("WriteFile(probe): %v", err)
		}
		res := sdkcollector.Result{
			ProtocolVersion: req.ProtocolVersion,
			State:           sdkcollector.ResultComplete,
			Claim:           req.Claim,
			Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: testObservedAt()},
			Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusComplete}},
		}
		_ = json.NewEncoder(os.Stdout).Encode(res)
		os.Exit(0)
	}

	for _, protocol := range []string{
		component.CollectorSDKProtocolV1Alpha1,
		component.CollectorSDKProtocolV1Alpha3,
	} {
		t.Run(protocol, func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			probeFile := filepath.Join(t.TempDir(), "probe.json")
			manifest := testManifest()
			manifest.Spec.Runtime.SDKProtocol = protocol

			source, err := NewSource(Config{
				Manifest:            manifest,
				CollectorInstanceID: "scorecard-instance",
				ScopeKind:           scope.KindRepository,
				ConfigHandle:        "cfg-scorecard",
				Config:              map[string]any{"fixture": "scorecard"},
				Runner: ProcessRunner{
					Command: os.Args[0],
					Args:    []string{"-test.run=TestSourceEndToEndProcessRunnerPreV050CompatAndEnvTracePropagation"},
					Env: []string{
						"ESHU_EXTENSIONHOST_PROCESS_HELPER=trace_probe",
						"ESHU_TEST_TRACE_PROBE=" + probeFile,
					},
				},
				Clock:  time.Now,
				Tracer: tp.Tracer("test-e2e"),
			})
			if err != nil {
				t.Fatalf("NewSource(): %v", err)
			}

			item := testWorkItem()
			item.LeaseExpiresAt = time.Now().UTC().Add(30 * time.Second)
			parentCtx, _, wantTS := testTraceSpanContext(t)
			if _, ok, err := source.NextClaimed(parentCtx, item); err != nil || !ok {
				t.Fatalf("NextClaimed() = (ok=%v, err=%v), want (true, nil)", ok, err)
			}

			spans := exporter.GetSpans()
			if len(spans) != 1 {
				t.Fatalf("spans = %d, want 1", len(spans))
			}
			wantTraceID := spans[0].SpanContext.TraceID().String()
			wantSpanID := spans[0].SpanContext.SpanID().String()
			wantTP := "00-" + wantTraceID + "-" + wantSpanID + "-01"

			raw, err := os.ReadFile(probeFile)
			if err != nil {
				t.Fatalf("ReadFile(probe): %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("Unmarshal(probe): %v", err)
			}
			if got["has_wire_trace_context"] != false {
				t.Fatalf("has_wire_trace_context = %v, want false", got["has_wire_trace_context"])
			}
			if got["env_traceparent"] != wantTP {
				t.Fatalf("child env TRACEPARENT = %v, want %q", got["env_traceparent"], wantTP)
			}
			if got["env_tracestate"] != wantTS {
				t.Fatalf("child env TRACESTATE = %v, want %q", got["env_tracestate"], wantTS)
			}
			if got["extracted_trace_id"] != wantTraceID || got["extracted_span_id"] != wantSpanID {
				t.Fatalf("sdkotel.ExtractTraceContext = (%v, %v), want (%q, %q)", got["extracted_trace_id"], got["extracted_span_id"], wantTraceID, wantSpanID)
			}
			if got["extracted_tracestate"] != wantTS {
				t.Fatalf("sdkotel.ExtractTraceContext tracestate = %v, want %q", got["extracted_tracestate"], wantTS)
			}
		})
	}
}
