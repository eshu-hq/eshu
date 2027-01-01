// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// ProcessSpec describes one extension process launch.
type ProcessSpec struct {
	// Command is the operator-configured executable. It is required.
	Command string
	// Args are operator-supplied arguments.
	Args []string
	// Dir is the working directory; empty inherits the host's.
	Dir string
	// Environ is the inherited environment the child derives from. Nil uses
	// os.Environ(); tests and allowlisting hosts pass an explicit slice.
	Environ []string
	// KeepEnv, when non-nil, restricts Environ to exactly these variable names
	// before ScrubEnv and trace injection apply. A non-nil empty slice keeps
	// nothing, so the child inherits no host variable.
	KeepEnv []string
	// ScrubEnv lists exact variable names removed from the inherited
	// environment.
	ScrubEnv []string
	// Env lists "KEY=value" entries that always win over inherited values.
	Env []string
}

// RunProcess launches spec with stdin piped from the given bytes and stdout and
// stderr wired to the given writers. It returns the raw exec error so callers
// classify exit codes themselves; a canceled or expired ctx kills the child.
func RunProcess(ctx context.Context, spec ProcessSpec, stdin []byte, stdout, stderr io.Writer) error {
	if spec.Command == "" {
		return fmt.Errorf("%w: extension command is required", ErrInvalidConfig)
	}
	environ := spec.Environ
	if environ == nil {
		environ = os.Environ()
	}
	if spec.KeepEnv != nil {
		environ = KeepEnviron(environ, spec.KeepEnv)
	}

	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...) // #nosec G204 -- runs operator-configured extension command with operator-supplied args from runner config
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Env = ProcessEnv(ctx, environ, spec.ScrubEnv, spec.Env)
	cmd.Dir = spec.Dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}
