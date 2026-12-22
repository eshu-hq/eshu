// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIServerReadTimeoutIsBounded pins issue #10203 finding L1: the API
// server must bound the whole request read, not only the headers, so a
// client that stalls mid-body cannot hold a connection forever.
func TestAPIServerReadTimeoutIsBounded(t *testing.T) {
	t.Parallel()

	server := newAPIServer(":0", http.NotFoundHandler())
	assert.Equal(t, 30*time.Second, server.ReadTimeout,
		"newAPIServer must set a finite 30s ReadTimeout")
	assert.Positive(t, server.ReadTimeout)
}

// TestAPIServerStalledBodyReadTimesOut proves the ReadTimeout newAPIServer
// configures is the mechanism that drops a stalled body: it serves through
// the same constructor with the timeout shrunk for the test, sends headers
// plus a partial body, then stalls, and expects the handler's body read to
// fail instead of blocking.
func TestAPIServerStalledBodyReadTimesOut(t *testing.T) {
	t.Parallel()

	readErr := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		readErr <- err
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := newAPIServer(listener.Addr().String(), handler)
	server.ReadTimeout = 150 * time.Millisecond
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\npartial")
	require.NoError(t, err)

	select {
	case err := <-readErr:
		assert.Error(t, err, "stalled body read must fail once ReadTimeout fires")
	case <-time.After(5 * time.Second):
		t.Fatal("stalled body read did not time out")
	}
}

func TestAPIServerWriteTimeoutOutlivesRefinalizeDrain(t *testing.T) {
	t.Parallel()

	server := newAPIServer(":0", http.NotFoundHandler())
	assert.GreaterOrEqual(t,
		server.WriteTimeout,
		reset.DefaultRefinalizeDrainTimeout+time.Minute,
		"recovery responses need a full drain bound plus transport margin",
	)
}

func TestPrintAPIVersionFlagReturnsBeforeRuntimeStartup(t *testing.T) {
	original := buildinfo.Version
	buildinfo.Version = "v1.2.3-api"
	t.Cleanup(func() { buildinfo.Version = original })

	var stdout bytes.Buffer
	handled, err := printAPIVersionFlag([]string{"--version"}, &stdout)
	require.NoError(t, err)
	require.True(t, handled)
	assert.Equal(t, "eshu-api v1.2.3-api\n", stdout.String())

	var runStdout, runStderr bytes.Buffer
	code := run([]string{"--version"}, &runStdout, &runStderr)
	assert.Equal(t, 0, code)
	assert.Equal(t, "eshu-api v1.2.3-api\n", runStdout.String())
	assert.Empty(t, runStderr.String())
}

func TestAPIShutdownTimeoutDefault30s(t *testing.T) {
	t.Parallel()

	d := apiShutdownTimeout(nil)
	assert.Equal(t, 30*time.Second, d, "default shutdown timeout should be 30s")
}

func TestAPIShutdownTimeoutExplicit5sHonored(t *testing.T) {
	t.Parallel()

	getenv := func(key string) string {
		if key == "ESHU_API_SHUTDOWN_TIMEOUT" {
			return "5s"
		}
		return ""
	}
	d := apiShutdownTimeout(getenv)
	assert.Equal(t, 5*time.Second, d, "explicit 5s should be honored")
}

func TestAPIShutdownTimeoutInvalidValueFallsBackToDefault(t *testing.T) {
	t.Parallel()

	getenv := func(key string) string {
		if key == "ESHU_API_SHUTDOWN_TIMEOUT" {
			return "not-a-duration"
		}
		return ""
	}
	d := apiShutdownTimeout(getenv)
	assert.Equal(t, 30*time.Second, d, "invalid value should fall back to 30s default")
}

func TestAPIShutdownTimeoutEmptyValueUsesDefault(t *testing.T) {
	t.Parallel()

	getenv := func(string) string { return "" }
	d := apiShutdownTimeout(getenv)
	assert.Equal(t, 30*time.Second, d, "empty value should use 30s default")
}

func TestWaitForDiagnosticShutdownDisabled(t *testing.T) {
	t.Parallel()

	shutdownDone := make(chan struct{})
	returned := make(chan struct{})
	go func() {
		waitForDiagnosticShutdown(false, shutdownDone)
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("disabled diagnostics must not wait for shutdown")
	}
}

func TestNewLoggerOutputsStructuredJSON(t *testing.T) {
	t.Parallel()

	bootstrap, err := telemetry.NewBootstrap("eshu-api")
	require.NoError(t, err)

	var buf bytes.Buffer
	logger := newLogger(bootstrap, &buf)

	logger.Info("api starting", slog.String("listen_addr", ":8080"))

	var logEntry map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &logEntry))

	assert.Equal(t, "eshu-api", logEntry["service_name"])
	assert.Equal(t, "eshu", logEntry["service_namespace"])
	assert.Equal(t, "api", logEntry["component"])
	assert.Equal(t, "api", logEntry["runtime_role"])
	assert.Equal(t, "api starting", logEntry["message"])
	assert.Equal(t, "INFO", logEntry["severity_text"])
	assert.Equal(t, ":8080", logEntry["listen_addr"])
}
