// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"strings"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	extensionHostTracerName   = "eshu/extensionhost"
	spanExtensionHostRunClaim = "extensionhost.run_claim"
	otlpEnvPrefix             = "OTEL_EXPORTER_OTLP_"
	envTraceparent            = "TRACEPARENT"
	envTracestate             = "TRACESTATE"
)

// allowedOTLPEnvVars lists the non-secret OTLP exporter configuration variables
// forwarded from the host environment to satellite processes and containers.
// Auth headers (OTEL_EXPORTER_OTLP*_HEADERS) and certificates are intentionally
// excluded unless explicitly configured on a runner's Env slice.
var allowedOTLPEnvVars = []string{
	"OTEL_EXPORTER_OTLP_ENDPOINT",
	"OTEL_EXPORTER_OTLP_PROTOCOL",
	"OTEL_EXPORTER_OTLP_INSECURE",
	"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
	"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
	"OTEL_EXPORTER_OTLP_TRACES_INSECURE",
	"OTEL_EXPORTER_OTLP_TIMEOUT",
	"OTEL_EXPORTER_OTLP_TRACES_TIMEOUT",
}

var allowedOTLPEnvSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(allowedOTLPEnvVars))
	for _, name := range allowedOTLPEnvVars {
		m[name] = struct{}{}
	}
	return m
}()

func isAllowedOTLPEnvVar(name string) bool {
	_, ok := allowedOTLPEnvSet[name]
	return ok
}

func envKeySet(entries []string) map[string]struct{} {
	if len(entries) == 0 {
		return nil
	}
	keys := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		name, _, _ := strings.Cut(trimmed, "=")
		if name != "" {
			keys[name] = struct{}{}
		}
	}
	return keys
}

// buildProcessEnv constructs the child environment for ProcessRunner.
// Precedence:
//  1. ScrubEnv always removes matching names from inherited host environ.
//  2. Non-allowlisted inherited OTEL_EXPORTER_OTLP_* vars (such as *_HEADERS)
//     are withheld so host OTLP credentials never leak into satellites.
//  3. Active W3C TRACEPARENT (and TRACESTATE when non-empty) from ctx replace
//     any inherited trace variables across all SDK protocol versions.
//  4. Explicit runner Env entries always win over inherited and injected values.
func buildProcessEnv(ctx context.Context, environ, scrub, explicit []string) []string {
	base := scrubbedEnviron(environ, scrub)
	explicitKeys := envKeySet(explicit)
	tc := sdkotel.InjectTraceContext(ctx)

	kept := make([]string, 0, len(base)+len(explicit)+2)
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if name != "" {
			if strings.HasPrefix(name, otlpEnvPrefix) && !isAllowedOTLPEnvVar(name) {
				continue
			}
			if tc != nil && (name == envTraceparent || name == envTracestate) {
				continue
			}
			if _, overridden := explicitKeys[name]; overridden {
				continue
			}
		}
		kept = append(kept, entry)
	}

	if tc != nil {
		if _, overridden := explicitKeys[envTraceparent]; !overridden {
			kept = append(kept, envTraceparent+"="+tc.Traceparent)
		}
		if tc.Tracestate != "" {
			if _, overridden := explicitKeys[envTracestate]; !overridden {
				kept = append(kept, envTracestate+"="+tc.Tracestate)
			}
		}
	}

	return append(kept, explicit...)
}

// buildOCIEnvArgs produces --env flags for OCIRunner without ever forwarding
// host environment variables wholesale. Only allowlisted host
// OTEL_EXPORTER_OTLP_* variables, active W3C TRACEPARENT/TRACESTATE from ctx,
// and explicit runner Env entries are forwarded; explicit Env always wins.
func buildOCIEnvArgs(ctx context.Context, getenv func(string) string, explicit []string) []string {
	explicitKeys := envKeySet(explicit)
	args := make([]string, 0, (len(allowedOTLPEnvVars)+len(explicit)+2)*2)

	if getenv != nil {
		for _, name := range allowedOTLPEnvVars {
			if _, overridden := explicitKeys[name]; overridden {
				continue
			}
			if val := getenv(name); val != "" {
				args = append(args, "--env", name+"="+val)
			}
		}
	}

	if tc := sdkotel.InjectTraceContext(ctx); tc != nil {
		if _, overridden := explicitKeys[envTraceparent]; !overridden {
			args = append(args, "--env", envTraceparent+"="+tc.Traceparent)
		}
		if tc.Tracestate != "" {
			if _, overridden := explicitKeys[envTracestate]; !overridden {
				args = append(args, "--env", envTracestate+"="+tc.Tracestate)
			}
		}
	}

	for _, entry := range explicit {
		trimmed := strings.TrimSpace(entry)
		if trimmed != "" {
			args = append(args, "--env", trimmed)
		}
	}
	return args
}

// protocolSupportsWireTraceContext reports whether the collector SDK wire
// protocol admits Request.TraceContext. Legacy v1alpha1 and v1alpha2 decoders
// use DisallowUnknownFields() and reject unknown top-level keys; those
// collectors receive W3C trace context solely via TRACEPARENT/TRACESTATE env.
func protocolSupportsWireTraceContext(protocolVersion string) bool {
	return protocolVersion == sdkcollector.ProtocolVersionV1Alpha3 ||
		protocolVersion == sdkcollector.ProtocolVersionV1Alpha4
}

// injectRequestTraceContext populates request.TraceContext from ctx only when
// the negotiated protocol admits the field; on legacy protocols it clears the
// field so wire JSON stays strictly backward compatible.
func injectRequestTraceContext(ctx context.Context, request *Request) {
	if request == nil {
		return
	}
	if !protocolSupportsWireTraceContext(request.ProtocolVersion) {
		request.TraceContext = nil
		return
	}
	request.TraceContext = sdkotel.InjectTraceContext(ctx)
}

func (s *Source) startRunClaimSpan(ctx context.Context, request Request) (context.Context, trace.Span) {
	tracer := s.tracer
	if tracer == nil {
		tracer = otel.Tracer(extensionHostTracerName)
	}
	return tracer.Start(
		ctx,
		spanExtensionHostRunClaim,
		trace.WithAttributes(
			attribute.String("collector_kind", request.Claim.CollectorKind),
			attribute.String("protocol_version", request.ProtocolVersion),
		),
	)
}

func finishRunClaimSpan(span trace.Span, err error) {
	if span == nil {
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "extension run_claim failed")
	}
	span.End()
}
