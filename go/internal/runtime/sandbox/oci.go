// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// ErrInvalidConfig marks an invalid runner configuration: a missing command or
// a container image reference that is not digest-pinned. Callers wrap it with
// their own typed sentinel.
var ErrInvalidConfig = errors.New("sandbox runner configuration invalid")

const (
	// defaultOCIRuntime is the container runtime CLI used when a component
	// activation does not name one. docker and podman share the run/--rm/-i
	// surface this adapter depends on.
	defaultOCIRuntime = "docker"
	// defaultOCINetwork isolates the extension container from all networking by
	// default; an operator must opt a component into egress explicitly.
	defaultOCINetwork = "none"
	// defaultOCIUser runs the extension as a fixed non-root uid:gid.
	defaultOCIUser = "65532:65532"
)

// ociDigestPattern requires a digest-pinned image reference. The adapter never
// launches a floating tag, so a component can only run the exact artifact its
// verified manifest declared.
var ociDigestPattern = regexp.MustCompile(`@sha256:[A-Fa-f0-9]{64}$`)

// ociDigestAllZero matches the placeholder digest no real image has. A manifest
// that still carries it was never pinned to a built artifact.
var ociDigestAllZero = regexp.MustCompile(`@sha256:0{64}$`)

// OCIConfig configures one isolated container launch.
type OCIConfig struct {
	// Runtime is the container runtime CLI (docker or podman); empty defaults
	// to docker.
	Runtime string
	// ImageRef is the digest-pinned artifact (repo@sha256:<64 hex>).
	ImageRef string
	// Network names the container network; empty defaults to "none".
	Network string
	// User is the container uid:gid; empty defaults to a non-root user.
	User string
	// Env lists "KEY=value" pairs passed via --env. The host environment is
	// never forwarded wholesale.
	Env []string
	// ExtraArgs are additional runtime flags inserted before the image
	// reference (for operator-approved mounts or limits).
	ExtraArgs []string
}

// RuntimeName returns the container runtime CLI to execute.
func (c OCIConfig) RuntimeName() string {
	if runtime := strings.TrimSpace(c.Runtime); runtime != "" {
		return runtime
	}
	return defaultOCIRuntime
}

// OCIRunArgs builds the digest-pinned, isolated `run` argument vector: no
// network by default, a read-only root filesystem, a non-root user, all
// capabilities dropped, and no new privileges. It rejects any image reference
// that is not digest-pinned so a component can never be launched from a
// mutable tag.
func OCIRunArgs(ctx context.Context, cfg OCIConfig) ([]string, error) {
	image := strings.TrimSpace(cfg.ImageRef)
	if image == "" {
		return nil, fmt.Errorf("%w: oci image reference is required", ErrInvalidConfig)
	}
	if !ociDigestPattern.MatchString(image) {
		return nil, fmt.Errorf(
			"%w: oci image reference must be digest-pinned (repo@sha256:<64 hex>): %q",
			ErrInvalidConfig,
			image,
		)
	}
	if ociDigestAllZero.MatchString(image) {
		return nil, fmt.Errorf("%w: oci image digest must not be all zeros: %q", ErrInvalidConfig, image)
	}
	network := strings.TrimSpace(cfg.Network)
	if network == "" {
		network = defaultOCINetwork
	}
	user := strings.TrimSpace(cfg.User)
	if user == "" {
		user = defaultOCIUser
	}
	args := []string{
		"run", "--rm", "--interactive",
		"--network", network,
		"--read-only",
		"--user", user,
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
	}
	args = append(args, OCIEnvArgs(ctx, os.Getenv, cfg.Env)...)
	args = append(args, cfg.ExtraArgs...)
	args = append(args, image)
	return args, nil
}

// OCIExec runs a container-runtime command with bounded stdio. It is a seam so
// argv construction and stream bounding can be unit-tested without a real
// container runtime.
type OCIExec func(ctx context.Context, name string, args []string, stdin []byte, stdout, stderr io.Writer) error

// DefaultOCIExec runs the container runtime CLI as a real subprocess.
func DefaultOCIExec(ctx context.Context, name string, args []string, stdin []byte, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- runs operator-configured OCI runtime (docker/podman) with internally-constructed arguments
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}
