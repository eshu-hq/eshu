// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const testDigest = "ghcr.io/eshu-hq/examples/plugin@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestOCIRunArgsIsDigestPinnedAndIsolated(t *testing.T) {
	t.Parallel()

	args, err := OCIRunArgs(context.Background(), OCIConfig{ImageRef: testDigest, Env: []string{"MODE=x"}})
	if err != nil {
		t.Fatalf("OCIRunArgs() error = %v, want nil", err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run --rm --interactive",
		"--network none",
		"--read-only",
		"--user 65532:65532",
		"--cap-drop ALL",
		"--security-opt no-new-privileges",
		"--env MODE=x",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %v", want, args)
		}
	}
	if args[len(args)-1] != testDigest {
		t.Fatalf("last arg = %q, want image %q", args[len(args)-1], testDigest)
	}
}

func TestOCIRunArgsRejectsUnpinnedImage(t *testing.T) {
	t.Parallel()

	for _, image := range []string{
		"",
		"  ",
		"ghcr.io/eshu-hq/examples/plugin:latest",
		"ghcr.io/eshu-hq/examples/plugin",
		"ghcr.io/eshu-hq/examples/plugin@sha256:short",
		"ghcr.io/eshu-hq/examples/plugin@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdeg",
		"ghcr.io/eshu-hq/examples/plugin@sha256:" + strings.Repeat("0", 64),
	} {
		_, err := OCIRunArgs(context.Background(), OCIConfig{ImageRef: image})
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("OCIRunArgs(%q) error = %v, want ErrInvalidConfig", image, err)
		}
	}
}

func TestOCIRunArgsAcceptsADigestThatIsNotAllZero(t *testing.T) {
	t.Parallel()

	image := "ghcr.io/eshu-hq/examples/plugin@sha256:" + strings.Repeat("0", 63) + "1"
	if _, err := OCIRunArgs(context.Background(), OCIConfig{ImageRef: image}); err != nil {
		t.Fatalf("OCIRunArgs(%q) error = %v, want nil", image, err)
	}
}

func TestOCIConfigRuntimeDefaultsToDocker(t *testing.T) {
	t.Parallel()

	if got := (OCIConfig{}).RuntimeName(); got != "docker" {
		t.Fatalf("RuntimeName() = %q, want docker", got)
	}
	if got := (OCIConfig{Runtime: " podman "}).RuntimeName(); got != "podman" {
		t.Fatalf("RuntimeName() = %q, want podman", got)
	}
}
