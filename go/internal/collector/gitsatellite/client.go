// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/collector"
	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const defaultWaitDelay = 5 * time.Second

var (
	// ErrProtocolMismatch indicates the satellite does not speak collector-sdk/v1alpha4.
	ErrProtocolMismatch = errors.New("git satellite protocol mismatch")
	// ErrContentPolicyMismatch indicates the satellite's content_policy_digest
	// differs from core's contentpolicy.DefaultContentStorePathPatternDigest.
	ErrContentPolicyMismatch = errors.New("git satellite content policy digest mismatch")
	// ErrMissingDeltaIncremental indicates the host requested an incremental
	// delta (DeltaIncremental == true) but a streamed delta repository fact
	// omitted delta_incremental == true.
	ErrMissingDeltaIncremental = errors.New("git satellite omitted delta_incremental on incremental delta repository fact")
)

// RetryableFailureError marks a satellite ResultRetryable response so
// collector.IsRetryable classifies it for bounded retry.
type RetryableFailureError struct {
	FailureClass string
}

func (e *RetryableFailureError) Error() string {
	return fmt.Sprintf("gitsatellite: retryable collection failure (%s)", failureClassOrDefault(e.FailureClass))
}

// Retryable satisfies collector.RetryableError.
func (*RetryableFailureError) Retryable() bool { return true }

// Client invokes the out-of-tree eshu-collector-git-satellite binary over
// collector-sdk/v1alpha4 NDJSON streaming.
type Client struct {
	BinaryPath       string
	Contract         *sdkcollector.Contract
	MaxFrameBytes    int64
	StreamBuffer     int
	ReadinessTimeout time.Duration
	Tracer           trace.Tracer
	Instruments      *telemetry.Instruments
	Logger           *slog.Logger
	Now              func() time.Time
}

// VerifyReadiness executes `<binary> version --json` and fails closed unless
// the satellite speaks collector-sdk/v1alpha4 and its content_policy_digest
// matches contentpolicy.DefaultContentStorePathPatternDigest (Arbiter Fork 1.3).
func (c Client) VerifyReadiness(ctx context.Context) (VersionInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timeout := c.ReadinessTimeout
		if timeout <= 0 {
			timeout = DefaultReadinessTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	binaryPath := c.binaryPath()
	cmd := exec.CommandContext(ctx, binaryPath, "version", "--json") // #nosec G204 -- operator-configured or default satellite binary path
	cmd.Env = AllowedChildEnv(os.Environ())
	cmd.WaitDelay = defaultWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return VersionInfo{}, fmt.Errorf("gitsatellite readiness %q version --json failed: %w (stderr=%q)",
			binaryPath, err, SanitizeStderr(stderr.String(), stderrErrorDetailBytes))
	}

	var info VersionInfo
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		return VersionInfo{}, fmt.Errorf("gitsatellite readiness decode version json: %w", err)
	}
	if strings.TrimSpace(info.ProtocolVersion) != sdkcollector.ProtocolVersionV1Alpha4 {
		return VersionInfo{}, fmt.Errorf(
			"%w: got %q, want %q",
			ErrProtocolMismatch,
			info.ProtocolVersion,
			sdkcollector.ProtocolVersionV1Alpha4,
		)
	}
	if strings.TrimSpace(info.ContentPolicyDigest) != contentpolicy.DefaultContentStorePathPatternDigest {
		return VersionInfo{}, fmt.Errorf(
			"%w: got %q, want %q",
			ErrContentPolicyMismatch,
			info.ContentPolicyDigest,
			contentpolicy.DefaultContentStorePathPatternDigest,
		)
	}

	if c.Logger != nil {
		c.Logger.InfoContext(ctx, "git satellite readiness verified",
			log.CollectorKind("git"),
			slog.String("satellite_version", info.Version),
			slog.String("parser_version", info.ParserVersion),
			slog.String("protocol_version", info.ProtocolVersion),
			slog.String("content_policy_digest", info.ContentPolicyDigest),
			slog.Any("capabilities", info.Capabilities),
			slog.Bool("incremental_delta_capable", info.HasCapability(CapabilityIncrementalDelta)),
		)
	}
	return info, nil
}

type streamReadySignal struct {
	unchanged     bool
	freshnessHint string
	advisory      *collector.DiscoveryAdvisoryReport
	err           error
}

type activeStream struct {
	req           CollectRequest
	cmd           *exec.Cmd
	stdout        io.ReadCloser
	stderr        *limitedBuffer
	sv            *sdkcollector.StreamValidator
	expectedClaim sdkcollector.Claim
	maxFrameBytes int64
	factCh        chan facts.Envelope
	factCount     *atomic.Int64
	dropped       *atomic.Bool
	droppedPaths  *scope.StreamDroppedPaths
	signalReady   func(streamReadySignal)
	endSpan       func(error)
	streamErr     *syncedError
}

// StreamRepository spawns `<binary> collect`, passes the request (including any
// credentials and traceparent) strictly over stdin JSON, validates streamed
// facts and statuses incrementally through collector.StreamValidator, and
// streams converted facts.Envelope values directly into CollectedGeneration
// without buffering all facts in memory.
func (c Client) StreamRepository(ctx context.Context, req CollectRequest) (collector.CollectedGeneration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spanCtx, endSpan := c.startStreamSpan(ctx, req)

	contract := c.contract()
	sdkReq, err := buildSDKRequest(spanCtx, req, contract, c.now())
	if err != nil {
		endSpan(err)
		return collector.CollectedGeneration{}, err
	}
	sv, err := sdkcollector.NewValidator(contract).NewStreamValidator(sdkReq.Claim)
	if err != nil {
		wrapped := fmt.Errorf("gitsatellite: create stream validator: %w", err)
		endSpan(wrapped)
		return collector.CollectedGeneration{}, wrapped
	}

	stdinBytes, err := json.Marshal(sdkReq)
	if err != nil {
		wrapped := fmt.Errorf("gitsatellite: encode collect request: %w", err)
		endSpan(wrapped)
		return collector.CollectedGeneration{}, wrapped
	}

	procCtx, cancelProc := context.WithCancel(spanCtx)
	cmd := exec.CommandContext(procCtx, c.binaryPath(), "collect") // #nosec G204 -- operator-configured or default satellite binary path; request and credentials travel via stdin only
	cmd.Env = AllowedChildEnv(os.Environ())
	cmd.WaitDelay = defaultWaitDelay
	cmd.Stdin = bytes.NewReader(stdinBytes)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancelProc()
		wrapped := fmt.Errorf("gitsatellite: stdout pipe: %w", err)
		endSpan(wrapped)
		return collector.CollectedGeneration{}, wrapped
	}
	stderrBuf := newLimitedBuffer(maxStderrCaptureBytes)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		cancelProc()
		wrapped := fmt.Errorf("gitsatellite: start %q collect: %w", c.binaryPath(), err)
		endSpan(wrapped)
		return collector.CollectedGeneration{}, wrapped
	}

	bufSize := c.StreamBuffer
	if bufSize <= 0 {
		bufSize = DefaultStreamBuffer
	}
	factCh := make(chan facts.Envelope, bufSize)
	factCount := new(atomic.Int64)
	dropped := new(atomic.Bool)
	droppedPaths := new(scope.StreamDroppedPaths)
	gen := req.Generation
	gen.PreparseIdentityDropped = dropped
	gen.PreparseIdentityDroppedPaths = droppedPaths

	readyCh := make(chan streamReadySignal, 1)
	var readyOnce sync.Once
	signalReady := func(sig streamReadySignal) {
		readyOnce.Do(func() {
			readyCh <- sig
		})
	}

	streamErr := new(syncedError)
	maxFrameBytes := c.MaxFrameBytes
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxFrameBytes
	}
	active := activeStream{
		req:           req,
		cmd:           cmd,
		stdout:        stdoutPipe,
		stderr:        stderrBuf,
		sv:            sv,
		expectedClaim: sdkReq.Claim,
		maxFrameBytes: maxFrameBytes,
		factCh:        factCh,
		factCount:     factCount,
		dropped:       dropped,
		droppedPaths:  droppedPaths,
		signalReady:   signalReady,
		endSpan:       endSpan,
		streamErr:     streamErr,
	}
	go active.run(procCtx, cancelProc)

	select {
	case sig := <-readyCh:
		if sig.err != nil {
			for range factCh {
			}
			return collector.CollectedGeneration{}, sig.err
		}
		if sig.unchanged {
			for range factCh {
			}
		}
		if sig.freshnessHint != "" && strings.TrimSpace(gen.FreshnessHint) == "" {
			gen.FreshnessHint = sig.freshnessHint
		}
		return collector.CollectedGeneration{
			Scope:             req.Scope,
			Generation:        gen,
			Facts:             factCh,
			FactCountAtomic:   factCount,
			FactStreamErr:     streamErr.Load,
			Unchanged:         sig.unchanged,
			DiscoveryAdvisory: sig.advisory,
		}, nil
	case <-ctx.Done():
		cancelProc()
		for range factCh {
		}
		return collector.CollectedGeneration{}, fmt.Errorf("gitsatellite: wait for stream start: %w", ctx.Err())
	}
}

func (a activeStream) run(procCtx context.Context, cancelProc context.CancelFunc) {
	defer close(a.factCh)
	defer cancelProc()

	emittedAny := false
	framesRead := false
	onFact := func(fact sdkcollector.Fact) error {
		framesRead = true
		if err := a.sv.ValidateFact(fact); err != nil {
			return fmt.Errorf("gitsatellite: validate streamed fact: %w", err)
		}
		if a.req.DeltaIncremental && fact.Kind == "repository" {
			deltaGen, _ := fact.Payload["delta_generation"].(bool)
			deltaInc, _ := fact.Payload["delta_incremental"].(bool)
			if deltaGen && !deltaInc {
				return fmt.Errorf("%w: scope=%s generation=%s", ErrMissingDeltaIncremental, a.req.Scope.ScopeID, a.req.Generation.GenerationID)
			}
		}
		env := factenvelope.InternalFromSDKFact(fact, factenvelope.InternalEnvelopeOptions{
			ComponentID:   ComponentID,
			ScopeID:       a.req.Scope.ScopeID,
			GenerationID:  a.req.Generation.GenerationID,
			CollectorKind: string(a.req.Scope.CollectorKind),
			FencingToken:  a.req.FencingToken,
		})
		a.factCount.Add(1)
		if !emittedAny {
			emittedAny = true
			a.signalReady(streamReadySignal{})
		}
		select {
		case a.factCh <- env:
			return nil
		case <-procCtx.Done():
			return fmt.Errorf("gitsatellite: stream canceled: %w", procCtx.Err())
		}
	}

	onStatus := func(status sdkcollector.Status) error {
		framesRead = true
		if err := a.sv.ValidateStatus(status); err != nil {
			return fmt.Errorf("gitsatellite: validate streamed status: %w", err)
		}
		return nil
	}

	expectedClaim := a.expectedClaim
	term, readErr := stream.Read(procCtx, a.stdout, stream.ReadOptions{
		MaxFrameBytes: a.maxFrameBytes,
		ExpectedClaim: &expectedClaim,
	}, onFact, onStatus)
	// Sampled before cancelProc below: only a host cancel or deadline that
	// happened during the read counts as cancellation, not our own cleanup.
	ctxErr := procCtx.Err()
	if readErr != nil {
		// Terminate the child and close the stdout read end before Wait so a
		// satellite still writing past a rejected frame cannot block forever
		// on a full OS pipe buffer.
		cancelProc()
		_ = a.stdout.Close()
	}
	waitErr := a.cmd.Wait()

	runErr := a.finalize(term, readErr, waitErr, runOutcome{framesRead: framesRead, ctxErr: ctxErr})
	a.streamErr.Store(runErr)
	a.signalReady(streamReadySignal{err: runErr})
	a.endSpan(runErr)
}

// runOutcome carries what the read loop observed that finalize needs to
// decide whether a failure belongs to the repository or to the host.
type runOutcome struct {
	// framesRead is true once at least one fact or status frame was read.
	framesRead bool
	// ctxErr is the process context error at finalize time; non-nil means the
	// host canceled or timed out the run, so it is never repository-specific.
	ctxErr error
}

func (a activeStream) finalize(term stream.Terminal, readErr, waitErr error, out runOutcome) error {
	if readErr != nil {
		err := fmt.Errorf("gitsatellite: read collect stream: %w", readErr)
		if detail := SanitizeStderr(a.stderr.String(), stderrErrorDetailBytes); detail != "" {
			err = fmt.Errorf("%w (stderr=%q)", err, detail)
		}
		if class := midStreamQuarantineClass(readErr, out); class != "" {
			return &RepositoryCollectionError{Class: class, Err: err}
		}
		return err
	}
	if waitErr != nil {
		err := fmt.Errorf("gitsatellite: collect process exited: %w (stderr=%q)",
			waitErr, SanitizeStderr(a.stderr.String(), stderrErrorDetailBytes))
		if out.framesRead && out.ctxErr == nil && !errors.Is(waitErr, context.Canceled) && !errors.Is(waitErr, context.DeadlineExceeded) {
			return &RepositoryCollectionError{Class: collector.QuarantineClassProcessExit, Err: err}
		}
		return err
	}
	if _, finErr := a.sv.Finalize(term.State, term.Generation); finErr != nil {
		return fmt.Errorf("gitsatellite: finalize stream validation: %w", finErr)
	}

	meta := parseTerminalMetadata(term)
	applyTerminalStreamFlags(a.req, meta, a.dropped, a.droppedPaths)
	switch term.State {
	case sdkcollector.ResultComplete:
		if a.req.OnTerminal != nil {
			a.req.OnTerminal(meta)
		}
		a.signalReady(streamReadySignal{
			freshnessHint: meta.FreshnessHint,
			advisory:      meta.DiscoveryAdvisory,
		})
		return nil
	case sdkcollector.ResultUnchanged:
		if a.req.OnTerminal != nil {
			a.req.OnTerminal(meta)
		}
		a.signalReady(streamReadySignal{
			unchanged:     true,
			freshnessHint: meta.FreshnessHint,
			advisory:      meta.DiscoveryAdvisory,
		})
		return nil
	case sdkcollector.ResultRetryable:
		return &RetryableFailureError{FailureClass: meta.FailureClass}
	default:
		err := fmt.Errorf(
			"gitsatellite: collection failed with state=%s (%s)",
			term.State,
			failureClassOrDefault(meta.FailureClass),
		)
		if term.State == sdkcollector.ResultTerminal {
			return &RepositoryCollectionError{Class: collector.QuarantineClassTerminalFailure, Err: err}
		}
		return err
	}
}

func (c Client) startStreamSpan(ctx context.Context, req CollectRequest) (context.Context, func(error)) {
	if c.Tracer == nil {
		return ctx, func(error) {}
	}
	spanCtx, span := c.Tracer.Start(ctx, "git.satellite.stream", trace.WithAttributes(
		attribute.String(telemetry.LogKeyScopeID, req.Scope.ScopeID),
		attribute.String(telemetry.LogKeyGenerationID, req.Generation.GenerationID),
	))
	return spanCtx, func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}
}

func applyTerminalStreamFlags(
	req CollectRequest,
	meta TerminalMetadata,
	dropped *atomic.Bool,
	droppedPaths *scope.StreamDroppedPaths,
) {
	if meta.StreamDropped {
		dropped.Store(true)
		for _, rel := range meta.StreamDroppedPaths {
			droppedPaths.Note(rel)
		}
	}
	if strings.TrimSpace(req.Generation.PreparseIdentity) != "" &&
		!req.Generation.IsDelta &&
		meta.State == sdkcollector.ResultComplete &&
		meta.PreparseIdentity == "" {
		dropped.Store(true)
	}
}

func failureClassOrDefault(class string) string {
	if trimmed := strings.TrimSpace(class); trimmed != "" {
		return trimmed
	}
	return "unknown"
}

func (c Client) binaryPath() string {
	if trimmed := strings.TrimSpace(c.BinaryPath); trimmed != "" {
		return trimmed
	}
	return DefaultBinaryPath
}

func (c Client) contract() sdkcollector.Contract {
	if c.Contract != nil {
		return *c.Contract
	}
	return DefaultContract()
}

func (c Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}
