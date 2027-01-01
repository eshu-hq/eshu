// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
)

// OCIRunner launches a digest-pinned OCI artifact as a collector SDK process
// over JSON stdin/stdout. It speaks the same SDK contract as ProcessRunner but
// runs the extension inside an isolated container: no network by default, a
// read-only root filesystem, a non-root user, all capabilities dropped, and no
// new privileges. The container receives no Eshu Postgres, graph, reducer, API,
// MCP, or workflow-control handles — only the bounded request on stdin.
type OCIRunner struct {
	// Runtime is the container runtime CLI (docker or podman); empty defaults
	// to docker.
	Runtime string
	// ImageRef is the digest-pinned artifact (repo@sha256:<64 hex>). It must
	// come from the component's verified manifest artifact, not operator config.
	ImageRef string
	// Network names the container network; empty defaults to "none".
	Network string
	// User is the container uid:gid; empty defaults to a non-root user.
	User string
	// Env lists "KEY=value" pairs passed to the container via --env. The host
	// environment is never forwarded wholesale.
	Env []string
	// ExtraArgs are additional runtime flags inserted before the image
	// reference (for operator-approved mounts or limits).
	ExtraArgs        []string
	StdoutLimitBytes int64
	StderrLimitBytes int64
	// exec is the command seam; nil uses the real container runtime.
	exec sandbox.OCIExec
}

// RunCollector launches the digest-pinned artifact and decodes one SDK result.
func (r OCIRunner) RunCollector(ctx context.Context, request Request) (sdkcollector.Result, error) {
	args, err := r.commandArgs(ctx)
	if err != nil {
		return sdkcollector.Result{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return sdkcollector.Result{}, fmt.Errorf("%w: %w", ErrEncodeRequest, err)
	}

	stdout := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StdoutLimitBytes, defaultStdoutLimitBytes))
	stderr := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StderrLimitBytes, defaultStderrLimitBytes))

	run := r.exec
	if run == nil {
		run = sandbox.DefaultOCIExec
	}
	if err := run(ctx, r.runtime(), args, payload, stdout, stderr); err != nil {
		if ctx.Err() != nil {
			return sdkcollector.Result{}, ctx.Err()
		}
		return sdkcollector.Result{}, newProcessLaunchError("oci", err, stderr.Len(), stderr.Truncated())
	}
	if stdout.Truncated() {
		return sdkcollector.Result{}, stdoutLimitExceededFailure(stdout.Limit(), stdout.Total())
	}
	return decodeSDKResult(stdout.Bytes())
}

// RunPagedCollector launches the digest-pinned artifact and decodes one SDK
// result with its optional v1alpha3 page continuation. Legacy single-shot
// output decodes with a nil page.
func (r OCIRunner) RunPagedCollector(ctx context.Context, request Request) (CallResult, error) {
	args, err := r.commandArgs(ctx)
	if err != nil {
		return CallResult{}, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return CallResult{}, fmt.Errorf("%w: %w", ErrEncodeRequest, err)
	}

	stdout := sandbox.NewLimitedBuffer(sandbox.EffectiveLimit(r.StdoutLimitBytes, defaultStdoutLimitBytes))
	stderr := newStderrCapture(request.Claim.CollectorKind, sandbox.EffectiveLimit(r.StderrLimitBytes, defaultStderrLimitBytes))

	run := r.exec
	if run == nil {
		run = sandbox.DefaultOCIExec
	}
	if err := run(ctx, r.runtime(), args, payload, stdout, stderr); err != nil {
		if ctx.Err() != nil {
			return CallResult{}, ctx.Err()
		}
		return CallResult{}, newProcessLaunchError("oci", err, stderr.Len(), stderr.Truncated())
	}
	if stdout.Truncated() {
		return CallResult{}, stdoutLimitExceededFailure(stdout.Limit(), stdout.Total())
	}
	return decodeCallWithStderr(stdout.Bytes(), stderr)
}

func (r OCIRunner) runtime() string {
	return r.config().RuntimeName()
}

func (r OCIRunner) config() sandbox.OCIConfig {
	return sandbox.OCIConfig{
		Runtime:   r.Runtime,
		ImageRef:  r.ImageRef,
		Network:   r.Network,
		User:      r.User,
		Env:       r.Env,
		ExtraArgs: r.ExtraArgs,
	}
}

// commandArgs builds the digest-pinned, isolated `run` argument vector through
// the shared sandbox. It rejects any image reference that is not digest-pinned
// so a component can never be launched from a mutable tag.
func (r OCIRunner) commandArgs(ctx context.Context) ([]string, error) {
	args, err := sandbox.OCIRunArgs(ctx, r.config())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRunnerConfig, err)
	}
	return args, nil
}

type singleCallWireResult struct {
	sdkcollector.Result
	Cursor *json.RawMessage `json:"cursor,omitempty"`
}

// decodeSDKResult decodes exactly one SDK result from either bounded runner
// stdout buffer. It preserves JSON numbers for typed payload consumers and
// rejects unknown fields, trailing JSON, a page envelope, and a top-level
// cursor envelope. This is the single-call decode: paged and cursor-emitting
// output goes through decodePagedSDKResult.
func decodeSDKResult(payload []byte) (sdkcollector.Result, error) {
	var wire singleCallWireResult
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&wire); err != nil {
		return sdkcollector.Result{}, fmt.Errorf("%w: %w", ErrDecodeResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return sdkcollector.Result{}, fmt.Errorf("%w: trailing JSON value", ErrDecodeResult)
		}
		return sdkcollector.Result{}, fmt.Errorf("%w trailer: %w", ErrDecodeResult, err)
	}
	if err := rejectPageEnvelope(wire.Result); err != nil {
		return sdkcollector.Result{}, err
	}
	if err := rejectCursorEnvelope(wire.Cursor); err != nil {
		return sdkcollector.Result{}, err
	}
	return wire.Result, nil
}
