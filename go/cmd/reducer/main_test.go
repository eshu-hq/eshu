// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunMainVersionFlag(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	called := false
	code := runMain([]string{"--version"}, &stdout, &stderr, func(context.Context) error {
		called = true
		return nil
	})
	if code != 0 {
		t.Fatalf("runMain(--version) = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if called {
		t.Fatal("runMain(--version) invoked runFn, want early return")
	}
	if !strings.Contains(stdout.String(), "eshu-reducer") {
		t.Fatalf("stdout = %q, want eshu-reducer version output", stdout.String())
	}
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestRunMainVersionWriteError(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	if code := runMain([]string{"--version"}, errWriter{}, &stderr, func(context.Context) error { return nil }); code != 1 {
		t.Fatalf("runMain(--version, errWriter) = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "write failed") {
		t.Fatalf("stderr = %q, want write error", stderr.String())
	}
}

func TestRunMainDelegatesAndPropagatesErrors(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if code := runMain(nil, &stdout, &stderr, func(context.Context) error { return nil }); code != 0 {
		t.Fatalf("runMain(ok) = %d, want 0", code)
	}
	if code := runMain(nil, &stdout, &stderr, func(context.Context) error { return errors.New("boom") }); code != 1 {
		t.Fatalf("runMain(err) = %d, want 1", code)
	}
}
