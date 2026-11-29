// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

// fakeEnv is a Getenv backed by a fixed map; unset keys read empty.
func fakeEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// TestRunRefusesWithoutDisposableFlag proves the tool never touches a
// database unless the caller declares it disposable: the bootstrap writes
// the full core schema into whatever ESHU_POSTGRES_DSN names.
func TestRunRefusesWithoutDisposableFlag(t *testing.T) {
	applied := false
	apply := func(context.Context, string) error { applied = true; return nil }
	var stdout bytes.Buffer
	err := run(context.Background(), nil, fakeEnv(map[string]string{dsnEnv: "postgres://x@127.0.0.1/db"}), &stdout, apply)
	if !errors.Is(err, errNotDisposable) {
		t.Fatalf("run() error = %v; want errNotDisposable", err)
	}
	if applied {
		t.Fatal("run() applied the bootstrap without -disposable")
	}
}

// TestRunRefusesEmptyDSN proves an unset or blank DSN fails before any dial.
func TestRunRefusesEmptyDSN(t *testing.T) {
	for _, dsn := range []string{"", "   "} {
		applied := false
		apply := func(context.Context, string) error { applied = true; return nil }
		var stdout bytes.Buffer
		err := run(context.Background(), []string{"-disposable"}, fakeEnv(map[string]string{dsnEnv: dsn}), &stdout, apply)
		if !errors.Is(err, errMissingDSN) {
			t.Fatalf("run(dsn=%q) error = %v; want errMissingDSN", dsn, err)
		}
		if applied {
			t.Fatalf("run(dsn=%q) applied the bootstrap", dsn)
		}
	}
}

// TestRunRejectsUnknownArguments proves flag mistakes fail instead of
// being ignored.
func TestRunRejectsUnknownArguments(t *testing.T) {
	apply := func(context.Context, string) error { return nil }
	for _, args := range [][]string{{"-disposable", "-force"}, {"-disposable", "extra"}} {
		var stdout bytes.Buffer
		if err := run(context.Background(), args, fakeEnv(map[string]string{dsnEnv: "postgres://x@127.0.0.1/db"}), &stdout, apply); err == nil {
			t.Fatalf("run(%q) = nil; want an argument error", args)
		}
	}
}

// TestRunAppliesAndReportsTheDSN proves the accepted path hands the trimmed
// DSN to the bootstrap once, reports success, and wraps a bootstrap error.
func TestRunAppliesAndReportsTheDSN(t *testing.T) {
	var got []string
	apply := func(_ context.Context, dsn string) error { got = append(got, dsn); return nil }
	var stdout bytes.Buffer
	if err := run(context.Background(), []string{"-disposable"}, fakeEnv(map[string]string{dsnEnv: " postgres://x@127.0.0.1/db "}), &stdout, apply); err != nil {
		t.Fatalf("run() error = %v; want nil", err)
	}
	if len(got) != 1 || got[0] != "postgres://x@127.0.0.1/db" {
		t.Fatalf("bootstrap DSNs = %q; want the one trimmed DSN", got)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("corebootstrap: applied core bootstrap")) {
		t.Fatalf("stdout = %q; want the success line", stdout.String())
	}

	boom := errors.New("boom")
	failing := func(context.Context, string) error { return boom }
	err := run(context.Background(), []string{"-disposable"}, fakeEnv(map[string]string{dsnEnv: "postgres://x@127.0.0.1/db"}), &stdout, failing)
	if !errors.Is(err, boom) {
		t.Fatalf("run() error = %v; want it to wrap the bootstrap error", err)
	}
}
