// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logging

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// TestBufferSerializesConcurrentWritesAndReads pins the race-safety contract:
// goroutines logging into a Buffer while the test reads String() must not
// race (go test -race fails this test against a plain bytes.Buffer), and no
// write may be lost.
func TestBufferSerializesConcurrentWritesAndReads(t *testing.T) {
	t.Parallel()

	buf := &Buffer{}
	logger := log.New(buf, "", 0)
	const writers, linesPerWriter = 8, 200

	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < linesPerWriter; i++ {
				logger.Printf("writer=%d line=%d", w, i)
			}
		}(w)
	}
	for i := 0; i < linesPerWriter; i++ {
		_ = buf.String()
		_ = buf.Len()
	}
	wg.Wait()

	output := buf.String()
	if got := strings.Count(output, "\n"); got != writers*linesPerWriter {
		t.Fatalf("captured lines = %d, want %d", got, writers*linesPerWriter)
	}
	if !strings.Contains(output, fmt.Sprintf("writer=%d line=%d", writers-1, linesPerWriter-1)) {
		t.Fatalf("capture is missing the last line of the last writer")
	}
	if buf.Len() != len(output) {
		t.Fatalf("Len() = %d, want %d", buf.Len(), len(output))
	}
}

// TestBufferResetDiscardsEarlierOutput pins Reset: output written before it
// is gone, output written after it is kept.
func TestBufferResetDiscardsEarlierOutput(t *testing.T) {
	t.Parallel()

	buf := &Buffer{}
	_, _ = buf.Write([]byte("before reset\n"))
	buf.Reset()
	if buf.Len() != 0 || buf.String() != "" {
		t.Fatalf("after Reset: Len() = %d, String() = %q, want empty", buf.Len(), buf.String())
	}
	_, _ = buf.Write([]byte("after reset\n"))
	if got := buf.String(); got != "after reset\n" {
		t.Fatalf("String() = %q, want only the line written after Reset", got)
	}
}

// TestBufferBytesReturnsDetachedSnapshot pins Bytes: it holds everything
// written so far, and a caller mutating the result cannot corrupt the
// capture.
func TestBufferBytesReturnsDetachedSnapshot(t *testing.T) {
	t.Parallel()

	buf := &Buffer{}
	_, _ = buf.Write([]byte("first line\n"))
	got := buf.Bytes()
	if string(got) != "first line\n" {
		t.Fatalf("Bytes() = %q, want %q", got, "first line\n")
	}
	got[0] = 'X'
	if buf.String() != "first line\n" {
		t.Fatalf("String() after mutating Bytes() = %q, want the original capture", buf.String())
	}
}

// TestCaptureStandardLoggerCapturesAndRestores pins the capture lifecycle:
// log.Printf lands in the returned Buffer while the test runs, and the
// previous writer is back once it ends.
func TestCaptureStandardLoggerCapturesAndRestores(t *testing.T) {
	previous := log.Writer()

	var captured *Buffer
	t.Run("capture", func(t *testing.T) {
		captured = CaptureStandardLogger(t)
		log.Printf("standard logger capture marker")
	})

	if !strings.Contains(captured.String(), "standard logger capture marker") {
		t.Fatalf("capture = %q, want the logged marker", captured.String())
	}
	if log.Writer() != previous {
		t.Fatalf("log.Writer() after the capturing test = %T, want the previous writer %T", log.Writer(), previous)
	}
}

// TestCaptureSlogDefaultRestoresStandardLogger pins the slog half: slog and
// log.Printf output both land in the Buffer during the test, and afterwards
// the slog default, the standard logger writer, and its flags are all back.
// slog.SetDefault(previous) alone leaves the standard logger writing into
// the test's handler, which this test catches.
func TestCaptureSlogDefaultRestoresStandardLogger(t *testing.T) {
	previousLogger := slog.Default()
	previousWriter := log.Writer()
	previousFlags := log.Flags()

	var captured *Buffer
	t.Run("capture", func(t *testing.T) {
		captured = CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, nil)
		})
		slog.Info("slog capture marker")
		log.Printf("bridged standard logger marker")
	})

	for _, want := range []string{"slog capture marker", "bridged standard logger marker"} {
		if !strings.Contains(captured.String(), want) {
			t.Fatalf("capture = %q, want %q", captured.String(), want)
		}
	}
	if slog.Default() != previousLogger {
		t.Fatal("slog.Default() after the capturing test is not the previous logger")
	}
	if log.Writer() != previousWriter {
		t.Fatalf("log.Writer() after the capturing test = %T, want the previous writer %T", log.Writer(), previousWriter)
	}
	if log.Flags() != previousFlags {
		t.Fatalf("log.Flags() after the capturing test = %d, want %d", log.Flags(), previousFlags)
	}
}

// TestCaptureRefusesParallelTests pins the sequential guard: a capture taken
// in a test that called t.Parallel panics instead of silently sharing the
// process-global sink with concurrently running tests.
func TestCaptureRefusesParallelTests(t *testing.T) {
	captures := map[string]func(*testing.T){
		"standard": func(t *testing.T) { CaptureStandardLogger(t) },
		"slog": func(t *testing.T) {
			CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
		},
	}
	for name, capture := range captures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Fatalf("%s capture in a parallel test did not panic", name)
				}
			}()
			capture(t)
		})
	}
}
