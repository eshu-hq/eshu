// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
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
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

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

func TestSourceTraceContextWireGatingByProtocol(t *testing.T) {
	t.Parallel()

	cases := []struct {
		protocol string
		wantWire bool
	}{
		{protocol: component.CollectorSDKProtocolV1Alpha1, wantWire: false},
		{protocol: component.CollectorSDKProtocolV1Alpha2, wantWire: false},
		{protocol: component.CollectorSDKProtocolV1Alpha3, wantWire: true},
		{protocol: component.CollectorSDKProtocolV1Alpha4, wantWire: true},
	}

	for _, tc := range cases {
		t.Run(tc.protocol, func(t *testing.T) {
			t.Parallel()

			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			item := testWorkItem()
			manifest := testManifest()
			manifest.Spec.Runtime.SDKProtocol = tc.protocol

			// v1alpha4 is a streaming protocol in the SDK validator, so test
			// runClaim directly for wire/span behavior across all four
			// protocols without coupling to single-shot Result validation.
			result := completeResult(item, testSDKFact(item))
			result.ProtocolVersion = tc.protocol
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
				t.Fatalf("NewSource(%s) error = %v, want nil", tc.protocol, err)
			}

			req, _, err := source.buildRequestWithDeadline(context.Background(), item, item.LeaseExpiresAt)
			if err != nil {
				t.Fatalf("buildRequestWithDeadline() error = %v, want nil", err)
			}

			var relay claimRelay
			if _, _, err := source.runClaim(context.Background(), req, &relay); err != nil {
				t.Fatalf("runClaim(%s) error = %v, want nil", tc.protocol, err)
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
			if len(attrs) != 2 || attrs["collector_kind"] != string(item.CollectorKind) || attrs["protocol_version"] != tc.protocol {
				t.Fatalf("span attributes = %v, want bounded {collector_kind, protocol_version} only", attrs)
			}
			if !runner.seenSpanCtx.IsValid() || runner.seenSpanCtx.TraceID() != span.SpanContext.TraceID() || runner.seenSpanCtx.SpanID() != span.SpanContext.SpanID() {
				t.Fatalf("runner ctx span = %v, want active span %v", runner.seenSpanCtx, span.SpanContext)
			}

			if tc.wantWire {
				if runner.seenRequest.TraceContext == nil {
					t.Fatalf("%s: Request.TraceContext = nil, want populated", tc.protocol)
				}
				wantTP := "00-" + span.SpanContext.TraceID().String() + "-" + span.SpanContext.SpanID().String() + "-01"
				if runner.seenRequest.TraceContext.Traceparent != wantTP {
					t.Fatalf("%s: Traceparent = %q, want %q", tc.protocol, runner.seenRequest.TraceContext.Traceparent, wantTP)
				}
				if !strings.Contains(string(runner.seenJSON), `"trace_context"`) {
					t.Fatalf("%s: marshaled JSON missing trace_context: %s", tc.protocol, runner.seenJSON)
				}
			} else {
				if runner.seenRequest.TraceContext != nil {
					t.Fatalf("%s: Request.TraceContext = %+v, want nil", tc.protocol, runner.seenRequest.TraceContext)
				}
				if strings.Contains(string(runner.seenJSON), `"trace_context"`) {
					t.Fatalf("%s: marshaled JSON must omit trace_context: %s", tc.protocol, runner.seenJSON)
				}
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

func TestSourceEndToEndProcessRunnerTraceContextProtocolGating(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "trace_probe" {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatalf("ReadAll(stdin): %v", err)
		}
		var req Request
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("Unmarshal(stdin): %v", err)
		}
		probe := map[string]any{
			"has_wire_trace_context": strings.Contains(string(raw), `"trace_context"`),
			"env_traceparent":        os.Getenv("TRACEPARENT"),
			"env_tracestate":         os.Getenv("TRACESTATE"),
		}
		if req.TraceContext != nil {
			probe["wire_traceparent"] = req.TraceContext.Traceparent
			probe["wire_tracestate"] = req.TraceContext.Tracestate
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

	for _, tc := range []struct {
		protocol string
		wantWire bool
	}{
		{protocol: component.CollectorSDKProtocolV1Alpha1, wantWire: false},
		{protocol: component.CollectorSDKProtocolV1Alpha3, wantWire: true},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			defer func() { _ = tp.Shutdown(context.Background()) }()

			probeFile := filepath.Join(t.TempDir(), "probe.json")
			manifest := testManifest()
			manifest.Spec.Runtime.SDKProtocol = tc.protocol

			source, err := NewSource(Config{
				Manifest:            manifest,
				CollectorInstanceID: "scorecard-instance",
				ScopeKind:           scope.KindRepository,
				ConfigHandle:        "cfg-scorecard",
				Config:              map[string]any{"fixture": "scorecard"},
				Runner: ProcessRunner{
					Command: os.Args[0],
					Args:    []string{"-test.run=TestSourceEndToEndProcessRunnerTraceContextProtocolGating"},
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
			wantTP := "00-" + spans[0].SpanContext.TraceID().String() + "-" + spans[0].SpanContext.SpanID().String() + "-01"

			raw, err := os.ReadFile(probeFile)
			if err != nil {
				t.Fatalf("ReadFile(probe): %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("Unmarshal(probe): %v", err)
			}
			if got["env_traceparent"] != wantTP {
				t.Fatalf("child env TRACEPARENT = %v, want %q", got["env_traceparent"], wantTP)
			}
			if got["env_tracestate"] != wantTS {
				t.Fatalf("child env TRACESTATE = %v, want %q", got["env_tracestate"], wantTS)
			}
			if got["has_wire_trace_context"] != tc.wantWire {
				t.Fatalf("has_wire_trace_context = %v, want %v", got["has_wire_trace_context"], tc.wantWire)
			}
			if tc.wantWire {
				if got["wire_traceparent"] != wantTP {
					t.Fatalf("wire traceparent = %v, want %q", got["wire_traceparent"], wantTP)
				}
				if got["wire_tracestate"] != wantTS {
					t.Fatalf("wire tracestate = %v, want %q", got["wire_tracestate"], wantTS)
				}
			}
		})
	}
}
