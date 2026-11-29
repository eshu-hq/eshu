// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logging

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"sync"
	"testing"
)

// sequentialGuardEnv is the environment key CaptureStandardLogger and
// CaptureSlogDefault set through t.Setenv. The value is never read: the call
// exists for the guard t.Setenv carries, which panics when the test or any of
// its ancestors called t.Parallel and makes a later t.Parallel panic too.
const sequentialGuardEnv = "ESHU_TEST_GLOBAL_LOG_CAPTURE"

// Buffer is an io.Writer that accumulates log output and is safe for
// concurrent use: Write and String serialize on one mutex, so a goroutine
// still logging while the test reads the capture cannot race the read.
type Buffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p to the buffer under the lock.
func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // bytes.Buffer.Write always returns a nil error.
}

// String returns a snapshot of everything written so far, taken under the
// lock.
func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Bytes returns a copy of everything written so far, taken under the lock.
// The copy is the caller's: mutating it does not change the capture.
func (b *Buffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

// Len returns the number of bytes written since the last Reset, read under
// the lock.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

// Reset discards everything written so far, under the lock, so a test can
// assert on one phase's output at a time.
func (b *Buffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// CaptureStandardLogger points the standard logger (log.Printf and friends)
// at a new Buffer for the rest of t and restores the previous writer in
// t.Cleanup.
//
// The standard logger is process-global, so a capture is only exact while no
// other test runs. CaptureStandardLogger therefore requires a sequential
// test: it panics if t or an ancestor called t.Parallel, and t.Parallel
// panics if called after it. Go runs every sequential top-level test to
// completion before any parallel one resumes, so the capture sees only the
// output of the test that took it.
func CaptureStandardLogger(t *testing.T) *Buffer {
	t.Helper()
	t.Setenv(sequentialGuardEnv, "1")

	previous := log.Writer()
	t.Cleanup(func() { log.SetOutput(previous) })

	buf := &Buffer{}
	log.SetOutput(buf)
	return buf
}

// CaptureSlogDefault installs slog.New(newHandler(buf)) as the default slog
// logger for the rest of t, where buf is a new Buffer, and returns buf.
//
// slog.SetDefault with a non-default handler also points the standard
// logger at that handler and zeroes its flags, and restoring the previous
// slog default does not undo either when that default is the built-in
// handler. The cleanup therefore restores the slog default, the standard
// logger writer, and the standard logger flags, so a later test's log.Printf
// does not keep writing into this test's handler.
//
// CaptureSlogDefault carries the same sequential-test requirement as
// CaptureStandardLogger, for the same reason.
func CaptureSlogDefault(t *testing.T, newHandler func(io.Writer) slog.Handler) *Buffer {
	t.Helper()
	t.Setenv(sequentialGuardEnv, "1")

	previousLogger := slog.Default()
	previousWriter := log.Writer()
	previousFlags := log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})

	buf := &Buffer{}
	slog.SetDefault(slog.New(newHandler(buf)))
	return buf
}
