// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factdecode

import (
	"context"
)

// quarantineWriterContextKey is the unexported context key carrying the
// optional QuarantinedFactWriter through Executor.Execute -> Handler.Handle
// -> RecordQuarantinedFacts.
//
// Why context instead of a field on every one of the ~40 domain handler
// structs that call RecordQuarantinedFacts: RecordQuarantinedFacts is a
// single shared helper called from nearly every materialization/correlation
// handler in the reducer root, each with its own struct and its own
// DefaultHandlers-sourced field set (mirroring the FactLoader/Instruments
// pattern). Threading a new optional dependency through every one of those
// structs and their defaults_additive_domains_*.go wiring sites would bloat
// ~40 files for what is a single, optional, best-effort side-write with no
// bearing on handler correctness or control flow. Service already carries
// exactly this kind of cross-cutting, non-control-flow infrastructure through
// context for the active trace span (s.Tracer.Start(ctx, ...) in
// executeWithTelemetry, service.go); WithQuarantineWriter follows the same,
// already-reviewed precedent. A nil writer (every test, and any deployment
// that has not wired Service.QuarantineWriter) makes both helpers a no-op —
// RecordQuarantinedFacts' counter and structured log continue unchanged.
type quarantineWriterContextKey struct{}

// WithQuarantineWriter returns a context carrying writer for
// RecordQuarantinedFacts to read via quarantineWriterFromContext. Service's
// executeWithTelemetry calls this once per claimed intent, before invoking
// Executor.Execute, so every handler's quarantined facts flow to the same
// durable writer without any handler-level wiring. Passing a nil writer
// returns ctx unchanged.
func WithQuarantineWriter(ctx context.Context, writer QuarantinedFactWriter) context.Context {
	if writer == nil {
		return ctx
	}
	return context.WithValue(ctx, quarantineWriterContextKey{}, writer)
}

// quarantineWriterFromContext returns the QuarantinedFactWriter stashed by
// WithQuarantineWriter, or nil when none was set (the default: persistence is
// a no-op, the counter and structured log still emit).
func quarantineWriterFromContext(ctx context.Context) QuarantinedFactWriter {
	writer, _ := ctx.Value(quarantineWriterContextKey{}).(QuarantinedFactWriter)
	return writer
}
