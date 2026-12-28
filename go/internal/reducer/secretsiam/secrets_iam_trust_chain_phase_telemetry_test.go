// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestSecretsIAMTrustChainHandlerEmitsPhaseTimings proves the handler wraps
// its work in the registered span and records one timing event per phase
// (load, build, write, follow-up), so an operator can see where a slow
// generation spends its handler bound instead of one opaque hour (#12614).
func TestSecretsIAMTrustChainHandlerEmitsPhaseTimings(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	loader := &recordingSecretsIAMTrustChainEvidenceLoader{
		envelopes: []facts.Envelope{
			secretsIAMReducerFact("coverage", factsidentity.SecretsIAMCoverageWarningFactKind, "aws-scope", "aws-gen", map[string]any{
				"provider":       "aws_iam",
				"warning_kind":   "scp_uncollected",
				"source_state":   "unsupported",
				"resource_scope": "aws_organizations",
			}),
		},
		stats: SecretsIAMTrustChainLoadStats{SeedFactCount: 1, LoadedFactCount: 1, ExpansionPasses: 2},
	}
	writer := &recordingSecretsIAMTrustChainWriter{}
	followUp := &recordingGraphProjectionFollowUpWriter{}
	simClock := clock.NewSimulated(time.Unix(1_700_000_000, 0).UTC())
	handler := SecretsIAMTrustChainHandler{
		EvidenceLoader: clockAdvancingLoader{inner: loader, clock: simClock, advance: 2 * time.Second},
		Writer:         clockAdvancingWriter{inner: writer, clock: simClock, advance: 3 * time.Second},
		GraphProjectionFollowUp: clockAdvancingFollowUp{
			inner: followUp, clock: simClock, advance: 5 * time.Second,
		},
		Clock:  simClock,
		Tracer: provider.Tracer("secretsiam-test"),
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducercontract.DomainSecretsIAMTrustChain,
		SourceSystem: "secrets_iam_posture",
		Cause:        "secrets/IAM source facts observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	spans := recorder.Ended()
	if got, want := len(spans), 1; got != want {
		t.Fatalf("ended spans = %d, want %d", got, want)
	}
	span := spans[0]
	if got, want := span.Name(), telemetry.SpanReducerSecretsIAMTrustChain; got != want {
		t.Fatalf("span name = %q, want %q", got, want)
	}
	attrs := map[string]attribute.Value{}
	for _, kv := range span.Attributes() {
		attrs[string(kv.Key)] = kv.Value
	}
	if got := attrs["secrets_iam_trust_chain.seed_fact_count"].AsInt64(); got != 1 {
		t.Fatalf("secrets_iam_trust_chain.seed_fact_count = %d, want 1", got)
	}
	if got := attrs["secrets_iam_trust_chain.loaded_fact_count"].AsInt64(); got != 1 {
		t.Fatalf("secrets_iam_trust_chain.loaded_fact_count = %d, want 1", got)
	}
	if got := attrs["secrets_iam_trust_chain.expansion_passes"].AsInt64(); got != 2 {
		t.Fatalf("secrets_iam_trust_chain.expansion_passes = %d, want 2", got)
	}
	events := map[string]float64{}
	for _, event := range span.Events() {
		found := false
		for _, kv := range event.Attributes {
			if string(kv.Key) == "secrets_iam_trust_chain.duration_seconds" {
				found = true
				events[event.Name] = kv.Value.AsFloat64()
			}
		}
		if !found {
			t.Fatalf("phase event %q missing secrets_iam_trust_chain.duration_seconds attribute", event.Name)
		}
	}
	// Deterministic durations through the injected simulated clock: the
	// loader advances 2s, the writer 3s, the follow-up 5s, and the pure
	// build advances nothing.
	for want, wantSeconds := range map[string]float64{
		"secrets_iam_trust_chain.load":      2,
		"secrets_iam_trust_chain.build":     0,
		"secrets_iam_trust_chain.write":     3,
		"secrets_iam_trust_chain.follow_up": 5,
	} {
		got, ok := events[want]
		if !ok {
			t.Fatalf("missing phase event %q; got %v", want, events)
		}
		if got != wantSeconds {
			t.Fatalf("phase event %q secrets_iam_trust_chain.duration_seconds = %v, want %v", want, got, wantSeconds)
		}
	}
}

type clockAdvancingLoader struct {
	inner   SecretsIAMTrustChainEvidenceLoader
	clock   *clock.Simulated
	advance time.Duration
}

func (l clockAdvancingLoader) LoadSecretsIAMTrustChainEvidence(
	ctx context.Context,
	intent reducercontract.Intent,
) ([]facts.Envelope, SecretsIAMTrustChainLoadStats, error) {
	l.clock.Advance(l.advance)
	return l.inner.LoadSecretsIAMTrustChainEvidence(ctx, intent)
}

type clockAdvancingWriter struct {
	inner   SecretsIAMTrustChainWriter
	clock   *clock.Simulated
	advance time.Duration
}

func (w clockAdvancingWriter) WriteSecretsIAMTrustChainReadModels(
	ctx context.Context,
	write SecretsIAMTrustChainWrite,
) (SecretsIAMTrustChainWriteResult, error) {
	w.clock.Advance(w.advance)
	return w.inner.WriteSecretsIAMTrustChainReadModels(ctx, write)
}

type clockAdvancingFollowUp struct {
	inner   GraphProjectionFollowUpWriter
	clock   *clock.Simulated
	advance time.Duration
}

func (w clockAdvancingFollowUp) EnqueueGraphProjectionFollowUp(
	ctx context.Context,
	scopeID string,
	generationID string,
	sourceSystem string,
) error {
	w.clock.Advance(w.advance)
	return w.inner.EnqueueGraphProjectionFollowUp(ctx, scopeID, generationID, sourceSystem)
}

var errPhaseTelemetryLoadFailed = errors.New("phase telemetry load failed")

type failingSecretsIAMTrustChainEvidenceLoader struct{}

func (failingSecretsIAMTrustChainEvidenceLoader) LoadSecretsIAMTrustChainEvidence(
	context.Context,
	reducercontract.Intent,
) ([]facts.Envelope, SecretsIAMTrustChainLoadStats, error) {
	return nil, SecretsIAMTrustChainLoadStats{}, errPhaseTelemetryLoadFailed
}

// TestSecretsIAMTrustChainHandlerMarksSpanErrorOnLoadFailure proves a failed
// intent does not leave its span looking successful: the error is recorded
// and the span status is Error, so trace searches for failures find it.
func TestSecretsIAMTrustChainHandlerMarksSpanErrorOnLoadFailure(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	handler := SecretsIAMTrustChainHandler{
		EvidenceLoader: failingSecretsIAMTrustChainEvidenceLoader{},
		Writer:         &recordingSecretsIAMTrustChainWriter{},
		Tracer:         provider.Tracer("secretsiam-test"),
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducercontract.DomainSecretsIAMTrustChain,
	})
	if !errors.Is(err, errPhaseTelemetryLoadFailed) {
		t.Fatalf("Handle() error = %v, want wrapped load failure", err)
	}
	spans := recorder.Ended()
	if got, want := len(spans), 1; got != want {
		t.Fatalf("ended spans = %d, want %d", got, want)
	}
	if got := spans[0].Status().Code; got != codes.Error {
		t.Fatalf("span status = %v, want %v", got, codes.Error)
	}
	hasException := false
	for _, event := range spans[0].Events() {
		if event.Name == "exception" {
			hasException = true
		}
	}
	if !hasException {
		t.Fatalf("span has no exception event; events = %v", spans[0].Events())
	}
}

// TestSecretsIAMTrustChainHandlerLogsPhaseOnLoadFailure proves a failed
// intent still emits the phase timings measured so far, so an operator
// without traces sees which phase burned the time (#12614). It captures the
// slog default through logging.CaptureSlogDefault, so it must not run in
// parallel.
func TestSecretsIAMTrustChainHandlerLogsPhaseOnLoadFailure(t *testing.T) {
	buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
	})

	handler := SecretsIAMTrustChainHandler{
		EvidenceLoader: failingSecretsIAMTrustChainEvidenceLoader{},
		Writer:         &recordingSecretsIAMTrustChainWriter{},
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducercontract.DomainSecretsIAMTrustChain,
	})
	if !errors.Is(err, errPhaseTelemetryLoadFailed) {
		t.Fatalf("Handle() error = %v, want wrapped load failure", err)
	}
	out := buf.String()
	for _, want := range []string{
		"secrets/IAM trust-chain failed",
		`"failed_phase":"load"`,
		`"error":"load secrets/IAM trust-chain evidence: phase telemetry load failed"`,
		`"load_seconds":`,
		`"total_seconds":`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("failure log missing %q:\n%s", want, out)
		}
	}
}

// TestSecretsIAMTrustChainHandlerWithoutTracerStillRuns proves the tracer is
// optional: handlers constructed before this field existed keep working.
func TestSecretsIAMTrustChainHandlerWithoutTracerStillRuns(t *testing.T) {
	t.Parallel()

	loader := &recordingSecretsIAMTrustChainEvidenceLoader{
		stats: SecretsIAMTrustChainLoadStats{},
	}
	writer := &recordingSecretsIAMTrustChainWriter{}
	handler := SecretsIAMTrustChainHandler{EvidenceLoader: loader, Writer: writer}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducercontract.DomainSecretsIAMTrustChain,
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
}

var errPhaseTelemetryWriteFailed = errors.New("phase telemetry write failed")

type failingSecretsIAMTrustChainWriter struct{}

func (failingSecretsIAMTrustChainWriter) WriteSecretsIAMTrustChainReadModels(
	context.Context,
	SecretsIAMTrustChainWrite,
) (SecretsIAMTrustChainWriteResult, error) {
	return SecretsIAMTrustChainWriteResult{}, errPhaseTelemetryWriteFailed
}

// TestSecretsIAMTrustChainHandlerWrapsWriteFailure proves a failed read-model
// write reaches the caller as a wrapped error, so retry and dead-letter
// classification downstream can still match the writer's cause.
func TestSecretsIAMTrustChainHandlerWrapsWriteFailure(t *testing.T) {
	t.Parallel()

	handler := SecretsIAMTrustChainHandler{
		EvidenceLoader: &recordingSecretsIAMTrustChainEvidenceLoader{
			envelopes: []facts.Envelope{
				secretsIAMReducerFact("coverage", factsidentity.SecretsIAMCoverageWarningFactKind, "aws-scope", "aws-gen", map[string]any{
					"provider":       "aws_iam",
					"warning_kind":   "scp_uncollected",
					"source_state":   "unsupported",
					"resource_scope": "aws_organizations",
				}),
			},
			stats: SecretsIAMTrustChainLoadStats{SeedFactCount: 1, LoadedFactCount: 1},
		},
		Writer: failingSecretsIAMTrustChainWriter{},
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "aws-scope",
		GenerationID: "aws-gen",
		Domain:       reducercontract.DomainSecretsIAMTrustChain,
	})
	if !errors.Is(err, errPhaseTelemetryWriteFailed) {
		t.Fatalf("Handle() error = %v, want wrapped write failure", err)
	}
}

// TestSecretsIAMTrustChainHandlerLogsGraphProjectionFollowUpEnqueued proves the
// completion log explicitly reports whether the graph-projection follow-up was
// enqueued (false when disabled/nil, true when wired and enqueued). Captures
// the slog default so it must not run in parallel.
func TestSecretsIAMTrustChainHandlerLogsGraphProjectionFollowUpEnqueued(t *testing.T) {
	cases := []struct {
		name     string
		followUp GraphProjectionFollowUpWriter
		wantAttr string
	}{
		{
			name:     "disabled nil follow-up",
			followUp: nil,
			wantAttr: `"graph_projection_followup_enqueued":false`,
		},
		{
			name:     "enabled wired follow-up",
			followUp: &recordingGraphProjectionFollowUpWriter{},
			wantAttr: `"graph_projection_followup_enqueued":true`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
			})
			handler := SecretsIAMTrustChainHandler{
				EvidenceLoader:          &recordingSecretsIAMTrustChainEvidenceLoader{},
				Writer:                  &recordingSecretsIAMTrustChainWriter{},
				GraphProjectionFollowUp: tc.followUp,
			}
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-1",
				ScopeID:      "aws-scope",
				GenerationID: "aws-gen",
				Domain:       reducercontract.DomainSecretsIAMTrustChain,
			}); err != nil {
				t.Fatalf("Handle() error = %v, want nil", err)
			}
			out := buf.String()
			for _, want := range []string{
				"secrets/IAM trust-chain completed",
				tc.wantAttr,
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("completion log missing %q:\n%s", want, out)
				}
			}
		})
	}
}
