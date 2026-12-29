// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"testing"

	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/collector"
)

func finalizeFixture(stderr string) activeStream {
	buf := newLimitedBuffer(maxStderrCaptureBytes)
	_, _ = buf.Write([]byte(stderr))
	return activeStream{stderr: buf}
}

func TestFinalizeQuarantinesMidStreamProtocolFailureAfterFrames(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		readErr error
		class   string
	}{
		"missing terminal": {fmt.Errorf("w: %w", stream.ErrMissingTerminal), collector.QuarantineClassMissingTerminal},
		"frame too large":  {stream.ErrFrameTooLarge, collector.QuarantineClassFrameTooLarge},
		"invalid frame":    {fmt.Errorf("%w: bad json", stream.ErrInvalidFrame), collector.QuarantineClassInvalidFrame},
	}
	for name, tc := range cases {
		err := finalizeFixture("boom\n").finalize(stream.Terminal{}, tc.readErr, errors.New("exit status 1"), runOutcome{framesRead: true})
		var repoErr *RepositoryCollectionError
		if !errors.As(err, &repoErr) || !collector.IsQuarantinable(err) {
			t.Fatalf("%s: err = %v, want quarantinable *RepositoryCollectionError", name, err)
		}
		if got := collector.QuarantineFailureClass(err); got != tc.class {
			t.Fatalf("%s: class = %q, want %q", name, got, tc.class)
		}
		if !errors.Is(err, tc.readErr) {
			t.Fatalf("%s: cause %v not preserved in %v", name, tc.readErr, err)
		}
		if collector.IsRetryable(err) {
			t.Fatalf("%s: quarantinable error must not be retryable", name)
		}
	}
}

func TestFinalizeDoesNotQuarantineBeforeAnyFrame(t *testing.T) {
	t.Parallel()

	for _, readErr := range []error{stream.ErrMissingTerminal, stream.ErrFrameTooLarge, stream.ErrInvalidFrame} {
		err := finalizeFixture("").finalize(stream.Terminal{}, readErr, nil, runOutcome{})
		if err == nil || collector.IsQuarantinable(err) {
			t.Fatalf("readErr %v with no frames: err = %v, want fatal non-quarantinable", readErr, err)
		}
	}

	waitErr := &exec.ExitError{}
	err := finalizeFixture("exec format error\n").finalize(stream.Terminal{}, nil, waitErr, runOutcome{})
	if err == nil || collector.IsQuarantinable(err) {
		t.Fatalf("waitErr with no frames: err = %v, want fatal non-quarantinable", err)
	}
	if !errors.Is(err, waitErr) {
		t.Fatalf("waitErr with no frames: cause not preserved: %v", err)
	}
}

func TestFinalizeNeverQuarantinesCancellationOrHostFaults(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		readErr, waitErr error
		outcome          runOutcome
	}{
		"read canceled":          {fmt.Errorf("x: %w", context.Canceled), nil, runOutcome{framesRead: true}},
		"read deadline":          {context.DeadlineExceeded, nil, runOutcome{framesRead: true}},
		"stream ErrCanceled ctx": {stream.ErrMissingTerminal, errors.New("signal: killed"), runOutcome{framesRead: true, ctxErr: context.Canceled}},
		"wait killed by ctx":     {nil, errors.New("signal: killed"), runOutcome{framesRead: true, ctxErr: context.Canceled}},
		"missing delta flag":     {fmt.Errorf("fact callback: %w: scope=s", ErrMissingDeltaIncremental), nil, runOutcome{framesRead: true}},
		"validation failure":     {errors.New("status callback: validate streamed status: bad"), nil, runOutcome{framesRead: true}},
	}
	for name, tc := range cases {
		err := finalizeFixture("").finalize(stream.Terminal{}, tc.readErr, tc.waitErr, tc.outcome)
		if err == nil || collector.IsQuarantinable(err) {
			t.Errorf("%s: err = %v, want fatal non-quarantinable", name, err)
		}
	}
}

func TestFinalizeQuarantinesNonZeroExitAfterStreaming(t *testing.T) {
	t.Parallel()

	waitErr := &exec.ExitError{}
	err := finalizeFixture("fatal: out of memory\n").finalize(stream.Terminal{}, nil, waitErr, runOutcome{framesRead: true})
	if !collector.IsQuarantinable(err) || collector.QuarantineFailureClass(err) != collector.QuarantineClassProcessExit {
		t.Fatalf("err = %v, want quarantinable process_exit", err)
	}
	if !errors.Is(err, waitErr) {
		t.Fatalf("exit error not preserved: %v", err)
	}
}

func TestStreamRepositoryTerminalQuarantinesAndRetryableStaysRetryable(t *testing.T) {
	t.Parallel()

	terminal := Client{BinaryPath: buildStubSatellite(t, "terminal")}
	collected, err := terminal.StreamRepository(context.Background(), sampleRequest())
	if err == nil {
		// The terminal state surfaces through the async stream error when a
		// fact was already emitted; drain and read it.
		for range collected.Facts {
		}
		err = collected.FactStreamErr()
	}
	var repoErr *RepositoryCollectionError
	if !errors.As(err, &repoErr) || !collector.IsQuarantinable(err) {
		t.Fatalf("terminal: err = %v, want quarantinable *RepositoryCollectionError", err)
	}
	if got := collector.QuarantineFailureClass(err); got != collector.QuarantineClassTerminalFailure {
		t.Fatalf("terminal: class = %q, want terminal_failure", got)
	}

	retryable := Client{BinaryPath: buildStubSatellite(t, "retryable")}
	_, err = retryable.StreamRepository(context.Background(), sampleRequest())
	var retryErr *RetryableFailureError
	if !errors.As(err, &retryErr) || !collector.IsRetryable(err) || collector.IsQuarantinable(err) {
		t.Fatalf("retryable: err = %v, want *RetryableFailureError, retryable, not quarantinable", err)
	}
}

func TestStreamRepositorySpawnFailureIsNotQuarantinable(t *testing.T) {
	t.Parallel()

	client := Client{BinaryPath: "/nonexistent/eshu-satellite-binary"}
	_, err := client.StreamRepository(context.Background(), sampleRequest())
	if err == nil || collector.IsQuarantinable(err) {
		t.Fatalf("spawn failure err = %v, want fatal non-quarantinable", err)
	}
	_, err = client.VerifyReadiness(context.Background())
	if err == nil || collector.IsQuarantinable(err) {
		t.Fatalf("readiness failure err = %v, want fatal non-quarantinable", err)
	}
}
