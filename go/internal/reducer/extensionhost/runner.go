// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
)

// Runner launches one plugin invocation: it feeds request to the plugin's
// stdin, streams its stdout to stdout, and returns the launch or exit error.
// The host, not the runner, bounds and parses stdout.
type Runner interface {
	Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error
}

// credentialMarkers are upper-case substrings that mark an environment
// variable name as carrying a credential or datastore coordinate.
var credentialMarkers = []string{
	"PASSWORD", "PASSWD", "SECRET", "TOKEN", "CREDENTIAL", "DSN", "API_KEY", "APIKEY",
	"PRIVATE_KEY", "NEO4J", "POSTGRES", "RABBITMQ", "AMQP", "REDIS",
}

// credentialPrefixes are upper-case prefixes reserved for datastore clients.
var credentialPrefixes = []string{"PG", "AWS_", "ESHU_NEO4J", "ESHU_POSTGRES", "ESHU_QUEUE"}

// credentialEnvName reports whether an environment variable name looks like a
// credential or a datastore coordinate. The host refuses to forward such a
// name to a plugin: a plugin sees facts, never a store.
func credentialEnvName(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	for _, prefix := range credentialPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, marker := range credentialMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// rejectCredentialEnv refuses any "KEY=value" entry whose key is
// credential-named.
func rejectCredentialEnv(entries []string) error {
	for _, entry := range entries {
		name, _, _ := strings.Cut(entry, "=")
		if credentialEnvName(name) {
			return fmt.Errorf("%w: environment variable %q looks like a credential and is never forwarded to a plugin", ErrConfig, name)
		}
	}
	return nil
}

// defaultKeepEnv is the environment allowlist a ProcessRunner applies when
// KeepEnv is nil. Everything else, including every datastore credential, is
// dropped before launch.
var defaultKeepEnv = []string{"PATH", "LANG", "LC_ALL", "TZ", "TMPDIR"}

// ProcessRunner runs a plugin as a local process from operator-configured
// wiring. The child environment is an allowlist (KeepEnv), not the host
// environment minus a denylist, so a credential the host gains later is not
// forwarded by accident.
type ProcessRunner struct {
	// Command is the operator-configured executable.
	Command string
	// Args are operator-supplied arguments.
	Args []string
	// Dir is the working directory.
	Dir string
	// Environ is the environment the allowlist filters; nil uses os.Environ.
	Environ []string
	// KeepEnv lists the inherited variable names the child may see. Nil uses
	// PATH, LANG, LC_ALL, TZ, and TMPDIR. A non-nil empty slice keeps nothing.
	KeepEnv []string
	// ScrubEnv lists exact names removed after the allowlist applies.
	ScrubEnv []string
	// Env lists explicit "KEY=value" entries. Credential-named keys are
	// refused.
	Env []string
}

// Run implements Runner. TRACEPARENT and TRACESTATE come from ctx through the
// shared sandbox environment builder.
func (r ProcessRunner) Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error {
	if strings.TrimSpace(r.Command) == "" {
		return fmt.Errorf("%w: process runner command is required", ErrConfig)
	}
	if err := rejectCredentialEnv(r.Env); err != nil {
		return err
	}
	keep := r.KeepEnv
	if keep == nil {
		keep = defaultKeepEnv
	}
	for _, name := range keep {
		if credentialEnvName(name) {
			return fmt.Errorf("%w: keep-env name %q looks like a credential", ErrConfig, name)
		}
	}
	environ := r.Environ
	if environ == nil {
		environ = os.Environ()
	}
	err := sandbox.RunProcess(ctx, sandbox.ProcessSpec{
		Command: r.Command, Args: r.Args, Dir: r.Dir,
		Environ: environ, KeepEnv: keep, ScrubEnv: r.ScrubEnv, Env: r.Env,
	}, request, stdout, stderr)
	if err != nil && errors.Is(err, sandbox.ErrInvalidConfig) {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return err
}

// OCIRunner runs a plugin as a digest-pinned container with no network, a
// read-only root filesystem, every capability dropped, and no new privileges.
type OCIRunner struct {
	// Runtime is the container CLI (docker or podman); empty means docker.
	Runtime string
	// Image is the digest-pinned artifact (repo@sha256:<64 hex>).
	Image string
	// Network defaults to "none"; any other value is refused.
	Network string
	// User is a numeric non-root uid or uid:gid. Empty selects a fixed non-root
	// user, and a bare uid also sets the gid. Root, names, blank text, and
	// malformed values are refused (containerUser in runner_args.go).
	User string
	// Env lists explicit "KEY=value" entries. Credential-named keys are
	// refused.
	Env []string
	// ExtraArgs are extra container flags checked against a strict allowlist
	// (runner_args.go): resource limits (--memory, --cpus, --pids-limit, and
	// their siblings), --label, --init, and --stop-timeout. Daemon log drivers
	// (--log-driver, --log-opt) are excluded because they run on the host
	// network and can bypass --network none.
	// Everything else is refused, including every mount, device, port,
	// namespace, network, user, capability, security, entrypoint, and
	// environment flag. Environment reaches the container only through Env,
	// which is checked for credential names; the host never mounts a path into
	// a plugin.
	ExtraArgs []string
	// Exec overrides the container runtime call; nil runs the real CLI.
	Exec sandbox.OCIExec
}

// Run implements Runner.
func (r OCIRunner) Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error {
	if n := strings.TrimSpace(r.Network); n != "" && n != "none" {
		return fmt.Errorf("%w: reducer plugins run with --network none, got %q", ErrConfig, n)
	}
	user, err := containerUser(r.User)
	if err != nil {
		return err
	}
	if err := rejectCredentialEnv(r.Env); err != nil {
		return err
	}
	if err := rejectUnapprovedArgs(r.ExtraArgs); err != nil {
		return err
	}
	cfg := sandbox.OCIConfig{
		Runtime: r.Runtime, ImageRef: r.Image, Network: "none", User: user, Env: r.Env, ExtraArgs: r.ExtraArgs,
	}
	args, err := sandbox.OCIRunArgs(ctx, cfg)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	exec := r.Exec
	if exec == nil {
		exec = sandbox.DefaultOCIExec
	}
	return exec(ctx, cfg.RuntimeName(), args, request, stdout, stderr)
}
