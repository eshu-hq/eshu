// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

const helperEnv = "ESHU_SANDBOX_TEST_HELPER"

// TestMain lets the test binary double as the child process: RunProcess
// launches os.Args[0] with the helper variable set.
func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		runHelper(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runHelper(mode string) {
	switch mode {
	case "echo":
		var in bytes.Buffer
		_, _ = in.ReadFrom(os.Stdin)
		_, _ = os.Stdout.WriteString("got:" + in.String())
	case "env":
		for _, entry := range os.Environ() {
			_, _ = os.Stdout.WriteString(entry + "\n")
		}
	case "fail":
		_, _ = os.Stderr.WriteString("boom")
		os.Exit(3)
	}
}

func TestRunProcessPipesStdinAndCapturesStdout(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := RunProcess(context.Background(), ProcessSpec{
		Command: os.Args[0],
		Env:     []string{helperEnv + "=echo"},
	}, []byte("hello"), &stdout, &stderr)
	if err != nil {
		t.Fatalf("RunProcess() error = %v", err)
	}
	if stdout.String() != "got:hello" {
		t.Fatalf("stdout = %q, want got:hello", stdout.String())
	}
}

func TestRunProcessUsesOnlyGivenEnvironment(t *testing.T) {
	t.Setenv("ESHU_POSTGRES_DSN", "postgres://secret")

	var stdout, stderr bytes.Buffer
	err := RunProcess(context.Background(), ProcessSpec{
		Command:  os.Args[0],
		Environ:  []string{"PATH=/usr/bin", "ESHU_POSTGRES_DSN=postgres://secret"},
		KeepEnv:  []string{"PATH"},
		ScrubEnv: nil,
		Env:      []string{helperEnv + "=env"},
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("RunProcess() error = %v", err)
	}
	if strings.Contains(stdout.String(), "ESHU_POSTGRES_DSN") || strings.Contains(stdout.String(), "secret") {
		t.Fatalf("child environment leaked a credential: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "PATH=/usr/bin") {
		t.Fatalf("child environment lost allowlisted PATH: %q", stdout.String())
	}
}

func TestRunProcessReturnsExitErrorAndStderr(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := RunProcess(context.Background(), ProcessSpec{
		Command: os.Args[0],
		Env:     []string{helperEnv + "=fail"},
	}, nil, &stdout, &stderr)
	if err == nil {
		t.Fatal("RunProcess() error = nil, want exit error")
	}
	if stderr.String() != "boom" {
		t.Fatalf("stderr = %q, want boom", stderr.String())
	}
}

func TestRunProcessRejectsEmptyCommand(t *testing.T) {
	t.Parallel()

	err := RunProcess(context.Background(), ProcessSpec{}, nil, &bytes.Buffer{}, &bytes.Buffer{})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("RunProcess() error = %v, want ErrInvalidConfig", err)
	}
}
