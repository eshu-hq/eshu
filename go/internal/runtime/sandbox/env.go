// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"context"
	"strings"

	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
)

const (
	otlpEnvPrefix  = "OTEL_EXPORTER_OTLP_"
	envTraceparent = "TRACEPARENT"
	envTracestate  = "TRACESTATE"
)

// allowedOTLPEnvVars lists the non-secret OTLP exporter configuration variables
// forwarded from the host environment to extension processes and containers.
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

func nameSet(names []string) map[string]struct{} {
	if len(names) == 0 {
		return nil
	}
	keys := make(map[string]struct{}, len(names))
	for _, name := range names {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			keys[trimmed] = struct{}{}
		}
	}
	return keys
}

// ScrubEnviron returns environ without the entries whose exact variable name
// appears in scrub. Blank scrub names are ignored.
func ScrubEnviron(environ, scrub []string) []string {
	drop := nameSet(scrub)
	if len(drop) == 0 {
		return environ
	}
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		if name, _, _ := strings.Cut(entry, "="); name != "" {
			if _, remove := drop[name]; remove {
				continue
			}
		}
		kept = append(kept, entry)
	}
	return kept
}

// KeepEnviron returns only the entries of environ whose exact variable name
// appears in keep. It is the allowlist counterpart to ScrubEnviron: a host that
// must never leak an unknown credential starts from KeepEnviron instead of the
// whole inherited environment.
func KeepEnviron(environ, keep []string) []string {
	allow := nameSet(keep)
	kept := make([]string, 0, len(allow))
	for _, entry := range environ {
		if name, _, _ := strings.Cut(entry, "="); name != "" {
			if _, ok := allow[name]; ok {
				kept = append(kept, entry)
			}
		}
	}
	return kept
}

// ProcessEnv constructs the child environment for a process runner.
// Precedence:
//  1. scrub always removes matching names from the inherited environ and also
//     suppresses host-injected TRACEPARENT/TRACESTATE when explicitly named.
//  2. Non-allowlisted inherited OTEL_EXPORTER_OTLP_* vars (such as *_HEADERS)
//     are withheld so host OTLP credentials never leak into extensions.
//  3. Inherited TRACEPARENT and TRACESTATE are always stripped so stale ambient
//     host trace vars never leak into untraced children; when ctx carries a
//     valid span, active W3C TRACEPARENT (and TRACESTATE when non-empty) are
//     injected unless suppressed by scrub.
//  4. Explicit entries always win over inherited, scrubbed, and injected
//     values.
func ProcessEnv(ctx context.Context, environ, scrub, explicit []string) []string {
	base := ScrubEnviron(environ, scrub)
	scrubKeys := nameSet(scrub)
	explicitKeys := envKeySet(explicit)
	tc := sdkotel.InjectTraceContext(ctx)

	kept := make([]string, 0, len(base)+len(explicit)+2)
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if name != "" {
			if strings.HasPrefix(name, otlpEnvPrefix) && !isAllowedOTLPEnvVar(name) {
				continue
			}
			if name == envTraceparent || name == envTracestate {
				continue
			}
			if _, overridden := explicitKeys[name]; overridden {
				continue
			}
		}
		kept = append(kept, entry)
	}

	if tc != nil {
		if _, scrubbed := scrubKeys[envTraceparent]; !scrubbed {
			if _, overridden := explicitKeys[envTraceparent]; !overridden {
				kept = append(kept, envTraceparent+"="+tc.Traceparent)
			}
		}
		if tc.Tracestate != "" {
			if _, scrubbed := scrubKeys[envTracestate]; !scrubbed {
				if _, overridden := explicitKeys[envTracestate]; !overridden {
					kept = append(kept, envTracestate+"="+tc.Tracestate)
				}
			}
		}
	}

	return append(kept, explicit...)
}

// OCIEnvArgs produces --env flags for a container runner without ever
// forwarding host environment variables wholesale. Only allowlisted host
// OTEL_EXPORTER_OTLP_* variables, active W3C TRACEPARENT/TRACESTATE from ctx,
// and explicit entries are forwarded; explicit entries always win.
func OCIEnvArgs(ctx context.Context, getenv func(string) string, explicit []string) []string {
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
