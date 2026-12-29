// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/trace"
)

func testTraceSpanContext(t *testing.T) (context.Context, string, string) {
	t.Helper()
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatalf("TraceIDFromHex: %v", err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatalf("SpanIDFromHex: %v", err)
	}
	ts, err := trace.ParseTraceState("eshu=host1")
	if err != nil {
		t.Fatalf("ParseTraceState: %v", err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
		TraceState: ts,
	})
	return trace.ContextWithSpanContext(context.Background(), sc),
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"eshu=host1"
}

func TestProcessRunnerOTLPEnvAllowlistScrubAndTraceContext(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "scrub" {
		processRunnerScrubHelper(t)
		os.Exit(0)
	}

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel-collector:4317")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://otel-traces:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_INSECURE", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "3000")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer super-secret-token")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "x-api-key=secret-key")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_HEADERS", "x-metrics-key=secret-metrics")
	t.Setenv("TRACEPARENT", "00-11111111111111111111111111111111-2222222222222222-01")
	t.Setenv("TRACESTATE", "stale=value")

	tracedCtx, wantTP, wantTS := testTraceSpanContext(t)
	dump := filepath.Join(t.TempDir(), "env.dump")

	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=TestProcessRunnerOTLPEnvAllowlistScrubAndTraceContext"},
		Env: []string{
			"ESHU_EXTENSIONHOST_PROCESS_HELPER=scrub",
			"ESHU_TEST_SCRUB_DUMP=" + dump,
			"OTEL_EXPORTER_OTLP_TIMEOUT=9000",
		},
		ScrubEnv: []string{"OTEL_EXPORTER_OTLP_INSECURE"},
	}

	if _, err := runner.RunCollector(tracedCtx, Request{}); err != nil {
		t.Fatalf("RunCollector() error = %v, want nil", err)
	}
	names := dumpedEnvNames(t, dump)

	want := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "http://otel-collector:4317",
		"OTEL_EXPORTER_OTLP_PROTOCOL":        "grpc",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://otel-traces:4318",
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "http/protobuf",
		"OTEL_EXPORTER_OTLP_TRACES_INSECURE": "true",
		"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT":  "3000",
		"OTEL_EXPORTER_OTLP_TIMEOUT":         "9000",
		"TRACEPARENT":                        wantTP,
		"TRACESTATE":                         wantTS,
	}
	for k, w := range want {
		if got := names[k]; got != w {
			t.Fatalf("%s = %q, want %q", k, got, w)
		}
	}
	if _, leaked := names["OTEL_EXPORTER_OTLP_INSECURE"]; leaked {
		t.Fatal("ScrubEnv failed to remove inherited OTEL_EXPORTER_OTLP_INSECURE")
	}
	for _, secretKey := range []string{
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"OTEL_EXPORTER_OTLP_METRICS_HEADERS",
	} {
		if _, leaked := names[secretKey]; leaked {
			t.Fatalf("child env leaked %s from host environment", secretKey)
		}
	}
}

func TestProcessRunnerExplicitEnvAllowsOperatorOTLPHeaders(t *testing.T) {
	if os.Getenv("ESHU_EXTENSIONHOST_PROCESS_HELPER") == "scrub" {
		processRunnerScrubHelper(t)
		os.Exit(0)
	}

	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer inherited-secret")
	dump := filepath.Join(t.TempDir(), "env.dump")
	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=TestProcessRunnerExplicitEnvAllowsOperatorOTLPHeaders"},
		Env: []string{
			"ESHU_EXTENSIONHOST_PROCESS_HELPER=scrub",
			"ESHU_TEST_SCRUB_DUMP=" + dump,
			"OTEL_EXPORTER_OTLP_HEADERS=x-explicit=1",
		},
	}

	if _, err := runner.RunCollector(context.Background(), Request{}); err != nil {
		t.Fatalf("RunCollector() error = %v, want nil", err)
	}
	names := dumpedEnvNames(t, dump)
	if got := names["OTEL_EXPORTER_OTLP_HEADERS"]; got != "x-explicit=1" {
		t.Fatalf("OTEL_EXPORTER_OTLP_HEADERS = %q, want explicit x-explicit=1", got)
	}
}

func TestBuildProcessEnvStripsStaleTraceVarsWhenUntracedAndRespectsScrubEnv(t *testing.T) {
	t.Parallel()

	inherited := []string{
		"PATH=/usr/bin",
		"TRACEPARENT=00-11111111111111111111111111111111-2222222222222222-01",
		"TRACESTATE=stale=1",
	}

	// Untraced context must strip stale inherited TRACEPARENT and TRACESTATE.
	untraced := envSliceToMap(buildProcessEnv(context.Background(), inherited, nil, nil))
	if _, leaked := untraced["TRACEPARENT"]; leaked {
		t.Fatalf("untraced child inherited stale TRACEPARENT: %q", untraced["TRACEPARENT"])
	}
	if _, leaked := untraced["TRACESTATE"]; leaked {
		t.Fatalf("untraced child inherited stale TRACESTATE: %q", untraced["TRACESTATE"])
	}
	if untraced["PATH"] != "/usr/bin" {
		t.Fatalf("PATH = %q, want /usr/bin", untraced["PATH"])
	}

	// Explicit Env still wins even when ctx has no valid span.
	explicit := envSliceToMap(buildProcessEnv(
		context.Background(),
		inherited,
		nil,
		[]string{"TRACEPARENT=00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"},
	))
	if explicit["TRACEPARENT"] != "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01" {
		t.Fatalf("explicit TRACEPARENT = %q, want override", explicit["TRACEPARENT"])
	}
	if _, leaked := explicit["TRACESTATE"]; leaked {
		t.Fatalf("untraced child inherited stale TRACESTATE alongside explicit TRACEPARENT: %q", explicit["TRACESTATE"])
	}

	// ScrubEnv suppresses injected trace vars consistently unless overridden by Env.
	tracedCtx, _, wantTS := testTraceSpanContext(t)
	scrubbed := envSliceToMap(buildProcessEnv(tracedCtx, inherited, []string{"TRACEPARENT"}, nil))
	if _, leaked := scrubbed["TRACEPARENT"]; leaked {
		t.Fatalf("ScrubEnv failed to suppress TRACEPARENT: %q", scrubbed["TRACEPARENT"])
	}
	if scrubbed["TRACESTATE"] != wantTS {
		t.Fatalf("TRACESTATE = %q, want %q", scrubbed["TRACESTATE"], wantTS)
	}
}

func envSliceToMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestOCIRunnerForwardsAllowlistedOTLPEnvAndTraceContextWithoutSecrets(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel-collector:4317")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://otel-traces:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_INSECURE", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_TIMEOUT", "3000")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer secret-header")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "x-api-key=secret-traces-header")
	t.Setenv("UNRELATED_HOST_SECRET", "must-not-forward")

	tracedCtx, wantTP, wantTS := testTraceSpanContext(t)

	var gotArgs []string
	runner := OCIRunner{
		ImageRef: ociTestDigest,
		Env:      []string{"OTEL_EXPORTER_OTLP_TIMEOUT=7777", "EXPLICIT_KEY=explicit"},
		exec: func(_ context.Context, _ string, args []string, _ []byte, stdout, _ io.Writer) error {
			gotArgs = append([]string(nil), args...)
			_, _ = stdout.Write([]byte(`{"protocol_version":"` + sdkcollector.ProtocolVersionV1Alpha1 + `","state":"complete"}`))
			return nil
		},
	}

	if _, err := runner.RunCollector(tracedCtx, ociTestRequest()); err != nil {
		t.Fatalf("RunCollector() error = %v, want nil", err)
	}

	envMap := extractOCIEnvArgs(gotArgs)
	want := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "http://otel-collector:4317",
		"OTEL_EXPORTER_OTLP_PROTOCOL":        "grpc",
		"OTEL_EXPORTER_OTLP_INSECURE":        "true",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://otel-traces:4318",
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "http/protobuf",
		"OTEL_EXPORTER_OTLP_TRACES_INSECURE": "true",
		"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT":  "3000",
		"OTEL_EXPORTER_OTLP_TIMEOUT":         "7777",
		"EXPLICIT_KEY":                       "explicit",
		"TRACEPARENT":                        wantTP,
		"TRACESTATE":                         wantTS,
	}
	for k, w := range want {
		if got := envMap[k]; got != w {
			t.Fatalf("OCI %s = %q, want %q", k, got, w)
		}
	}
	for _, forbidden := range []string{
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"UNRELATED_HOST_SECRET",
	} {
		if _, leaked := envMap[forbidden]; leaked {
			t.Fatalf("OCI runner leaked %s into --env args", forbidden)
		}
	}
}

func TestOCIRunnerPagedPathForwardsAllowlistedOTLPEnvAndTraceContext(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://otel:4317")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer do-not-leak")
	t.Setenv("HOST_SECRET", "do-not-leak")

	tracedCtx, wantTP, wantTS := testTraceSpanContext(t)
	var gotArgs []string
	runner := OCIRunner{
		ImageRef: ociTestDigest,
		exec: func(_ context.Context, _ string, args []string, _ []byte, stdout, _ io.Writer) error {
			gotArgs = append([]string(nil), args...)
			_, _ = stdout.Write([]byte(`{"protocol_version":"` + sdkcollector.ProtocolVersionV1Alpha3 + `","state":"complete"}`))
			return nil
		},
	}

	if _, err := runner.RunPagedCollector(tracedCtx, ociTestRequest()); err != nil {
		t.Fatalf("RunPagedCollector() error = %v, want nil", err)
	}
	envMap := extractOCIEnvArgs(gotArgs)
	if envMap["OTEL_EXPORTER_OTLP_ENDPOINT"] != "http://otel:4317" {
		t.Fatalf("OTEL_EXPORTER_OTLP_ENDPOINT = %q, want http://otel:4317", envMap["OTEL_EXPORTER_OTLP_ENDPOINT"])
	}
	if envMap["TRACEPARENT"] != wantTP || envMap["TRACESTATE"] != wantTS {
		t.Fatalf("trace env = (%q, %q), want (%q, %q)", envMap["TRACEPARENT"], envMap["TRACESTATE"], wantTP, wantTS)
	}
	if _, leaked := envMap["OTEL_EXPORTER_OTLP_HEADERS"]; leaked {
		t.Fatal("paged OCI runner leaked OTEL_EXPORTER_OTLP_HEADERS")
	}
	if _, leaked := envMap["HOST_SECRET"]; leaked {
		t.Fatal("paged OCI runner leaked HOST_SECRET")
	}
}

func TestCollectPagesPreservesNonFinalPageTelemetry(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	f0 := testSDKFact(item)
	f1 := testSDKFact(item)
	f1.StableKey = "scorecard/check-2"
	f1.SourceRef.FactKey = f1.StableKey

	call0 := pagedCall(item, []sdkcollector.Fact{f0}, &ResultPage{
		Cursor:     "c1",
		More:       true,
		PageIndex:  0,
		TotalFacts: 2,
	})
	call0.Result.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name:   "eshu_dp_test_collector_requests_total",
			Labels: map[string]string{"outcome": "ok"},
			Value:  2,
		}},
	}

	call1 := pagedCall(item, []sdkcollector.Fact{f1}, &ResultPage{
		More:       false,
		PageIndex:  1,
		TotalFacts: 2,
	})
	call1.Result.Telemetry = &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{{
			Name:   "eshu_dp_test_collector_requests_total",
			Labels: map[string]string{"outcome": "ok"},
			Value:  3,
		}},
	}

	runner := &scriptRunner{calls: []CallResult{call0, call1}}
	source := mustNewPagedSource(t, runner, 4)

	var relay claimRelay
	req, _, err := source.buildRequestWithDeadline(context.Background(), item, item.LeaseExpiresAt)
	if err != nil {
		t.Fatalf("buildRequestWithDeadline: %v", err)
	}
	assembled, _, err := source.collectPagesWithCursor(context.Background(), runner, req, &relay)
	if err != nil {
		t.Fatalf("collectPagesWithCursor() error = %v, want nil", err)
	}
	if assembled.Telemetry == nil || len(assembled.Telemetry.Counters) != 1 {
		b, _ := json.Marshal(assembled.Telemetry)
		t.Fatalf("assembled.Telemetry = %s, want 1 summed counter", b)
	}
	if got := assembled.Telemetry.Counters[0].Value; got != 5 {
		t.Fatalf("summed counter value = %v, want 5 (2 + 3 across pages)", got)
	}
}

func extractOCIEnvArgs(args []string) map[string]string {
	out := make(map[string]string)
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--env" {
			k, v, ok := strings.Cut(args[i+1], "=")
			if ok {
				out[k] = v
			}
			i++
		}
	}
	return out
}
