// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func tracedContext(t *testing.T) (context.Context, string, string) {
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

func envMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestProcessEnvStripsStaleTraceVarsWhenUntracedAndRespectsScrubEnv(t *testing.T) {
	t.Parallel()

	inherited := []string{
		"PATH=/usr/bin",
		"TRACEPARENT=00-11111111111111111111111111111111-2222222222222222-01",
		"TRACESTATE=stale=1",
	}

	untraced := envMap(ProcessEnv(context.Background(), inherited, nil, nil))
	if _, leaked := untraced["TRACEPARENT"]; leaked {
		t.Fatalf("untraced child inherited stale TRACEPARENT: %q", untraced["TRACEPARENT"])
	}
	if _, leaked := untraced["TRACESTATE"]; leaked {
		t.Fatalf("untraced child inherited stale TRACESTATE: %q", untraced["TRACESTATE"])
	}
	if untraced["PATH"] != "/usr/bin" {
		t.Fatalf("PATH = %q, want /usr/bin", untraced["PATH"])
	}

	explicit := envMap(ProcessEnv(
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

	tracedCtx, _, wantTS := tracedContext(t)
	scrubbed := envMap(ProcessEnv(tracedCtx, inherited, []string{"TRACEPARENT"}, nil))
	if _, leaked := scrubbed["TRACEPARENT"]; leaked {
		t.Fatalf("ScrubEnv failed to suppress TRACEPARENT: %q", scrubbed["TRACEPARENT"])
	}
	if scrubbed["TRACESTATE"] != wantTS {
		t.Fatalf("TRACESTATE = %q, want %q", scrubbed["TRACESTATE"], wantTS)
	}
}

func TestProcessEnvInjectsTraceContextAndWithholdsOTLPHeaders(t *testing.T) {
	t.Parallel()

	ctx, wantTP, wantTS := tracedContext(t)
	inherited := []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://otel:4317",
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer secret",
	}
	got := envMap(ProcessEnv(ctx, inherited, nil, nil))
	if got["TRACEPARENT"] != wantTP || got["TRACESTATE"] != wantTS {
		t.Fatalf("trace env = %q / %q, want %q / %q", got["TRACEPARENT"], got["TRACESTATE"], wantTP, wantTS)
	}
	if got["OTEL_EXPORTER_OTLP_ENDPOINT"] != "http://otel:4317" {
		t.Fatalf("allowlisted OTLP endpoint missing: %v", got)
	}
	if _, leaked := got["OTEL_EXPORTER_OTLP_HEADERS"]; leaked {
		t.Fatal("OTLP auth headers leaked into the child environment")
	}
}

// TestScrubEnvironMatchesExactNames proves scrubbing is exact: a scrubbed
// prefix must not remove longer names, and blank entries are ignored.
func TestScrubEnvironMatchesExactNames(t *testing.T) {
	t.Parallel()

	got := ScrubEnviron([]string{"FOO=1", "FOO2=2", "BAR=3"}, []string{"FOO", "", "  "})
	want := map[string]bool{"FOO2": true, "BAR": true}
	if len(got) != len(want) {
		t.Fatalf("ScrubEnviron() = %q, want only FOO2 and BAR", got)
	}
	for _, entry := range got {
		name, _, _ := strings.Cut(entry, "=")
		if !want[name] {
			t.Fatalf("ScrubEnviron() keeps %q, want only FOO2 and BAR", entry)
		}
	}
}

func TestKeepEnvironDropsEverythingOutsideAllowlist(t *testing.T) {
	t.Parallel()

	environ := []string{"PATH=/bin", "ESHU_POSTGRES_DSN=secret", "NEO4J_PASSWORD=secret", "LANG=C", "PATHX=1"}
	got := envMap(KeepEnviron(environ, []string{"PATH", "LANG", " "}))
	if len(got) != 2 || got["PATH"] != "/bin" || got["LANG"] != "C" {
		t.Fatalf("KeepEnviron() = %v, want only PATH and LANG", got)
	}
}

func TestOCIEnvArgsForwardsAllowlistTraceAndExplicitOnly(t *testing.T) {
	t.Parallel()

	ctx, wantTP, _ := tracedContext(t)
	host := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel:4317",
		"OTEL_EXPORTER_OTLP_HEADERS":  "Authorization=Bearer secret",
		"ESHU_POSTGRES_DSN":           "postgres://secret",
	}
	args := OCIEnvArgs(ctx, func(name string) string { return host[name] }, []string{"PLUGIN_MODE=strict"})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--env OTEL_EXPORTER_OTLP_ENDPOINT=http://otel:4317",
		"--env TRACEPARENT=" + wantTP,
		"--env PLUGIN_MODE=strict",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
	for _, leaked := range []string{"HEADERS", "POSTGRES", "secret"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("args %q leak %q", joined, leaked)
		}
	}
}
