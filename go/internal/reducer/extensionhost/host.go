// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
	"github.com/eshu-hq/eshu/go/internal/runtime/replay"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const (
	defaultMaxStdoutBytes int64 = 64 << 20
	// stderrCountLimit bounds the stderr bytes kept in memory. The host only
	// logs how many bytes the plugin wrote, never the text, because plugin
	// stderr can echo claim data.
	stderrCountLimit int64 = 2048
)

// NodeWriter is the generic node writer surface the host dispatches to.
// generic.GenericNodeWriter satisfies it.
type NodeWriter interface {
	WriteNodes(ctx context.Context, spec generic.NodeWriteSpec, rows []map[string]any, prov generic.Provenance) error
	RetractNodes(ctx context.Context, spec generic.NodeRetractSpec, identities []map[string]any) error
}

// EdgeWriter is the generic edge writer surface the host dispatches to.
// generic.GenericEdgeWriter satisfies it.
type EdgeWriter interface {
	WriteEdges(ctx context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, prov generic.Provenance) error
	RetractEdgesByPairs(ctx context.Context, spec generic.EdgePairRetractSpec, pairs []map[string]any) error
}

// Config wires one reducer plugin host.
type Config struct {
	// Manifest is the verified reducer manifest the host runs.
	Manifest conformance.Manifest
	// Runner launches the plugin (OCIRunner or ProcessRunner).
	Runner Runner
	// Grants is the durable reducer grant store.
	Grants GrantSource
	// Nodes and Edges are the generic graph writers. Both are required.
	Nodes NodeWriter
	Edges EdgeWriter
	// Clock supplies the current time; nil uses the system clock.
	Clock clock.Clock
	// MaxExecutionDuration bounds one plugin invocation. Zero leaves only the
	// claim deadline and the caller's context.
	MaxExecutionDuration time.Duration
	// MaxStdoutBytes bounds captured plugin stdout; zero selects 64 MiB.
	MaxStdoutBytes int64
	// MaxFrameBytes bounds each NDJSON frame; zero selects the SDK default.
	MaxFrameBytes int64
	// Meter, Tracer, and Logger carry operator signals. Nil selects the global
	// OTEL providers and a discarding logger.
	Meter  metric.Meter
	Tracer trace.Tracer
	Logger *slog.Logger
	// Replayer replays plugin terminal telemetry; nil selects
	// NewTelemetryReplayer(Meter).
	Replayer *replay.Replayer
}

// Host runs one installed reducer plugin under the three grant gates. It is safe
// for concurrent Run calls.
type Host struct {
	cfg      Config
	producer producerIdent
	contract reducer.Contract
	quotas   reducer.Quotas
	gate     grantGate
	clock    clock.Clock
	inst     instruments
	tracer   trace.Tracer
	logger   *slog.Logger
	replayer *replay.Replayer
}

// NewHost validates cfg and runs the activation gate: the manifest must be a
// valid reducer manifest with a derivable namespace prefix, every declared
// surface must classify, and every core surface must carry a live grant. A
// host that fails activation is never built.
func NewHost(cfg Config) (*Host, error) {
	if err := cfg.Manifest.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	if _, err := ProducerPrefix(cfg.Manifest.Metadata.ID); err != nil {
		return nil, err
	}
	if cfg.Runner == nil || cfg.Nodes == nil || cfg.Edges == nil {
		return nil, fmt.Errorf("%w: runner, node writer, and edge writer are required", ErrConfig)
	}
	h := &Host{
		cfg:      cfg,
		producer: producerIdent{ID: cfg.Manifest.Metadata.ID, Version: cfg.Manifest.Metadata.Version},
		contract: cfg.Manifest.Contract(),
		quotas:   cfg.Manifest.Quotas(),
		clock:    cfg.Clock,
		tracer:   cfg.Tracer,
		logger:   cfg.Logger,
		replayer: cfg.Replayer,
	}
	if h.clock == nil {
		h.clock = clock.System()
	}
	meter := cfg.Meter
	if meter == nil {
		meter = otel.GetMeterProvider().Meter(MeterName)
	}
	inst, err := newInstruments(meter)
	if err != nil {
		return nil, fmt.Errorf("%w: register instruments: %w", ErrConfig, err)
	}
	h.inst = inst
	if h.tracer == nil {
		h.tracer = otel.GetTracerProvider().Tracer(MeterName)
	}
	if h.logger == nil {
		h.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if h.replayer == nil {
		h.replayer = NewTelemetryReplayer(meter)
	}
	h.gate = grantGate{source: cfg.Grants, observer: func(d Decision) { h.inst.recordDecision(context.Background(), d) }}
	if err := h.gate.check(StageActivation, h.producer, claimBinding{}, manifestRefs(cfg.Manifest), h.clock.Now()); err != nil {
		return nil, err
	}
	return h, nil
}

// Input is one claim for the host to run.
type Input struct {
	// Claim is the core-owned work item. Claim.ComponentID must equal the
	// manifest id and Claim.Domain must not be a built-in reducer domain.
	Claim reducer.Claim
	// Facts are the bounded input facts the plugin may see.
	Facts []reducer.Fact
	// InputTruthCeiling clamps the truth level of every write. Pass
	// generic.TruthLevelHeuristic when the weakest input fact carries a weak
	// source_confidence. Empty means no clamp. Exact is refused.
	InputTruthCeiling generic.TruthLevel
}

// Result summarises one claim.
type Result struct {
	// State is the terminal state the plugin reported.
	State reducer.State
	// Admitted counts intents that passed admission.
	Admitted int
	// Committed counts intents dispatched to a graph writer.
	Committed int
	// Unrouted counts intents admitted but routed to no writer.
	Unrouted int
}

func (h *Host) requestTimeout(claim reducer.Claim, now time.Time) reducer.Claim {
	if h.cfg.MaxExecutionDuration > 0 {
		limit := now.Add(h.cfg.MaxExecutionDuration)
		if claim.Deadline.IsZero() || claim.Deadline.After(limit) {
			claim.Deadline = limit
		}
	}
	return claim
}

func (h *Host) frameLimit() int64 {
	if h.cfg.MaxFrameBytes > 0 {
		return h.cfg.MaxFrameBytes
	}
	return stream.DefaultMaxFrameBytes
}

func (h *Host) stdoutLimit() int64 {
	if h.cfg.MaxStdoutBytes > 0 {
		return h.cfg.MaxStdoutBytes
	}
	return defaultMaxStdoutBytes
}
