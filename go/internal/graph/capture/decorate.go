// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package capture

import (
	"fmt"
	"log/slog"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/backendconformance"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// captureDirEnvVar is the second half of the capture opt-in: the directory
// recording files land in. Capture needs both this and
// ESHU_DIFFERENTIAL_CAPTURE set — two independent knobs, neither of which
// is set in production, so a stray flag alone can never record statement
// parameters outside a gate run.
const captureDirEnvVar = "ESHU_DIFFERENTIAL_CAPTURE_DIR"

// Session binds one process's differential capture: a streaming recorder
// feeding the capture decorators plus the bounded sink the records flush
// to. The recorder retains nothing while streaming (#12106), so the
// session's memory stays flat however long the process runs. The zero
// value is invalid; use [Open].
type Session struct {
	recorder *backendconformance.DifferentialRecorder
	sink     *Sink
	backend  string
}

// Open starts a capture session for binary, or returns a nil session when
// capture is off. Off means the opt-in flag is unset: every decorator on a
// nil session is a passthrough, so the normal path pays one env read at
// startup and nothing per statement. A set flag without a directory fails
// closed instead of running a replay that records nothing. An enabled
// session logs a startup warning through [slog.Default] (#12106); shells
// with their own logger use [OpenWithLogger].
func Open(getenv func(string) string, binary string) (*Session, error) {
	return OpenWithLogger(getenv, binary, nil)
}

// OpenWithLogger is [Open] reporting through logger: a nil logger falls
// back to [slog.Default]. Recording is never silent (#12106) — an enabled
// session logs that statement text and bound parameters are being
// recorded, where to, and the byte cap that bounds the file — and a
// streaming append failure is logged once as it happens instead of only
// surfacing at [Session.Close].
func OpenWithLogger(getenv func(string) string, binary string, logger *slog.Logger) (*Session, error) {
	return openSession(getenv, binary, logger, DefaultMaxRecordingBytes)
}

// openSession is the shared session opener. maxBytes bounds the recording
// file; the exported openers pass [DefaultMaxRecordingBytes], and tests
// pass a small cap to reach the failure path.
func openSession(getenv func(string) string, binary string, logger *slog.Logger, maxBytes int64) (*Session, error) {
	if !backendconformance.CaptureEnabled() {
		return nil, nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	dir := getenv(captureDirEnvVar)
	if dir == "" {
		return nil, fmt.Errorf("differential capture flag is set but %s is not", captureDirEnvVar)
	}
	backend, err := internalruntime.LoadGraphBackend(getenv)
	if err != nil {
		return nil, fmt.Errorf("differential capture backend: %w", err)
	}
	sink, err := OpenDirWithMaxBytes(dir, string(backend), binary, maxBytes)
	if err != nil {
		return nil, err
	}
	logger.Warn("differential capture recording enabled: recording statement text and bound parameters",
		slog.String("capture_dir", sink.Dir()),
		slog.String("backend", string(backend)),
		slog.String("binary", binary),
		slog.Int64("max_recording_bytes", sink.MaxBytes()))
	recorder := backendconformance.NewDifferentialRecorder()
	session := &Session{recorder: recorder, sink: sink, backend: string(backend)}
	// Stream every record to disk as it executes: the replay binaries die
	// by SIGTERM, so waiting for Close would lose the whole recording.
	// The recorder retains nothing in this mode (#12106). An append
	// failure is logged once (later records fail the same way, and
	// Close still surfaces the stashed error) instead of being dropped.
	var logOnce sync.Once
	recorder.OnRecord = func(record backendconformance.DifferentialRecord) {
		if err := sink.Append(record); err != nil {
			logOnce.Do(func() {
				logger.Error("differential capture append failed: recording is truncated",
					slog.String("capture_dir", sink.Dir()),
					slog.String("error", err.Error()))
			})
		}
	}
	return session, nil
}

// Reader decorates the graph read seam with capture. On a nil session it
// returns inner unchanged.
func (s *Session) Reader(inner backendconformance.GraphQuery) backendconformance.GraphQuery {
	if s == nil {
		return inner
	}
	return backendconformance.WrapGraphQuery(inner, s.recorder, s.backend)
}

// ReaderIfConfigured decorates the read seam unless inner reports itself
// undriven through the optional querycontract.GraphConfiguredReader
// interface. A non-nil but driverless reader (local-lightweight profile)
// must stay exactly as it is: handlers gate graph-free responses on that
// signal, and a decorator does not implement it, so wrapping would flip
// the reader to configured. Readers that do not implement the interface
// are treated as configured whenever non-nil, matching querycontract.
func (s *Session) ReaderIfConfigured(inner backendconformance.GraphQuery) backendconformance.GraphQuery {
	if s == nil {
		return inner
	}
	if configured, ok := inner.(querycontract.GraphConfiguredReader); ok && !configured.GraphConfigured() {
		return inner
	}
	return s.Reader(inner)
}

// Writer decorates the graph write seam with capture. On a nil session it
// returns inner unchanged.
func (s *Session) Writer(inner sourcecypher.Executor) sourcecypher.Executor {
	if s == nil {
		return inner
	}
	return backendconformance.WrapExecutor(inner, s.recorder, s.backend)
}

// Close flushes the sink and reports the first streaming error, if any. A
// nil session closes cleanly; a session that recorded nothing writes no
// file. Records already streamed during execution, so Close never
// re-appends them.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	return s.sink.Close()
}
