// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"fmt"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
)

const (
	defaultStdoutLimitBytes = int64(4 * 1024 * 1024)
	defaultStderrLimitBytes = int64(64 * 1024)
)

// ProcessRunner launches a local collector SDK process with JSON stdin/stdout.
type ProcessRunner struct {
	Command string
	Args    []string
	Env     []string
	// ScrubEnv names inherited environment variables to withhold from the
	// satellite child. The child receives only its request on stdin plus
	// Env; host credential material (for example the GitHub App private key
	// the token provider mints from) must never reach the child environment,
	// even though the satellite never reads it (eshu-hq/eshu#9256, epic
	// #9182 AC1: no private key in satellite env — presence, not use).
	// Names match exactly. Env entries are applied after scrubbing, so
	// explicit operator config still wins over an inherited value.
	ScrubEnv         []string
	Dir              string
	StdoutLimitBytes int64
	StderrLimitBytes int64
}

// RunCollector starts the configured process and decodes one SDK result.
// It keeps the legacy strict decode: paged v1alpha3 output fails closed
// here, and paged satellites run through RunPagedCollector instead.
func (r ProcessRunner) RunCollector(ctx context.Context, request Request) (sdkcollector.Result, error) {
	if r.Command == "" {
		return sdkcollector.Result{}, fmt.Errorf("%w: extension command is required", ErrRunnerConfig)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return sdkcollector.Result{}, fmt.Errorf("%w: %w", ErrEncodeRequest, err)
	}

	stdout := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StdoutLimitBytes, defaultStdoutLimitBytes))
	stderr := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StderrLimitBytes, defaultStderrLimitBytes))

	if err := sandbox.RunProcess(ctx, r.spec(), payload, stdout, stderr); err != nil {
		if ctx.Err() != nil {
			return sdkcollector.Result{}, ctx.Err()
		}
		return sdkcollector.Result{}, newProcessLaunchError("process", err, stderr.Len(), stderr.Truncated())
	}
	if stdout.Truncated() {
		return sdkcollector.Result{}, stdoutLimitExceededFailure(stdout.Limit(), stdout.Total())
	}

	return decodeSDKResult(stdout.Bytes())
}

// RunPagedCollector starts the configured process and decodes one SDK result
// with its optional v1alpha3 page continuation, so the host can reassemble
// split results across resumed calls. Legacy single-shot output decodes with
// a nil page.
func (r ProcessRunner) RunPagedCollector(ctx context.Context, request Request) (CallResult, error) {
	if r.Command == "" {
		return CallResult{}, fmt.Errorf("%w: extension command is required", ErrRunnerConfig)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return CallResult{}, fmt.Errorf("%w: %w", ErrEncodeRequest, err)
	}

	stdout := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StdoutLimitBytes, defaultStdoutLimitBytes))
	stderr := newStderrCapture(request.Claim.CollectorKind, sandbox.EffectiveLimit(r.StderrLimitBytes, defaultStderrLimitBytes))

	if err := sandbox.RunProcess(ctx, r.spec(), payload, stdout, stderr); err != nil {
		if ctx.Err() != nil {
			return CallResult{}, ctx.Err()
		}
		return CallResult{}, newProcessLaunchError("process", err, stderr.Len(), stderr.Truncated())
	}
	if stdout.Truncated() {
		return CallResult{}, stdoutLimitExceededFailure(stdout.Limit(), stdout.Total())
	}

	return decodeCallWithStderr(stdout.Bytes(), stderr)
}

// spec maps the runner configuration onto the shared process launch.
func (r ProcessRunner) spec() sandbox.ProcessSpec {
	return sandbox.ProcessSpec{
		Command:  r.Command,
		Args:     r.Args,
		Dir:      r.Dir,
		ScrubEnv: r.ScrubEnv,
		Env:      r.Env,
	}
}
