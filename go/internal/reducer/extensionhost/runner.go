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

// weakeningFlagPrefixes are container flags an operator may not add through
// ExtraArgs, because each one undoes a guarantee the runner makes.
var weakeningFlagPrefixes = []string{
	"--privileged", "--network", "--net", "--cap-add", "--security-opt", "--pid", "--ipc", "--uts",
	"--userns", "--read-only", "--user", "-u", "--device", "--cap-drop",
	// Environment reaches the container only through OCIRunner.Env, which is
	// checked for credential names. -e/--env copy a host value by name and
	// --env-file reads a whole file, so none of them may appear in ExtraArgs.
	"--env", "-e",
}

func rejectWeakeningArgs(args []string) error {
	for _, arg := range args {
		for _, prefix := range weakeningFlagPrefixes {
			if arg == prefix || strings.HasPrefix(arg, prefix+"=") || strings.HasPrefix(arg, prefix) && (strings.HasPrefix(prefix, "--") || !strings.HasPrefix(arg, "--")) {
				return fmt.Errorf("%w: container flag %q would weaken the plugin sandbox", ErrConfig, arg)
			}
		}
	}
	return nil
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
	// User is the container uid:gid; empty selects a fixed non-root user.
	User string
	// Env lists explicit "KEY=value" entries. Credential-named keys are
	// refused.
	Env []string
	// ExtraArgs are operator-approved extra flags (for example a read-only
	// mount). Flags that weaken isolation are refused, and so are -e, --env,
	// and --env-file: environment reaches the container only through Env,
	// which is checked for credential names. Mount flags (-v, --volume,
	// --mount) are not restricted, so the operator owns which host paths a
	// mount exposes.
	ExtraArgs []string
	// Exec overrides the container runtime call; nil runs the real CLI.
	Exec sandbox.OCIExec
}

// Run implements Runner.
func (r OCIRunner) Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error {
	if n := strings.TrimSpace(r.Network); n != "" && n != "none" {
		return fmt.Errorf("%w: reducer plugins run with --network none, got %q", ErrConfig, n)
	}
	if err := rejectCredentialEnv(r.Env); err != nil {
		return err
	}
	if err := rejectWeakeningArgs(r.ExtraArgs); err != nil {
		return err
	}
	cfg := sandbox.OCIConfig{
		Runtime: r.Runtime, ImageRef: r.Image, Network: "none", User: r.User, Env: r.Env, ExtraArgs: r.ExtraArgs,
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
