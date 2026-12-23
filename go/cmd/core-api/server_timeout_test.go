// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
)

// TestCoreAPIServerTimeouts pins the primary and headless core-api server
// timeout posture (#13181): ReadHeaderTimeout and ReadTimeout bound slow-loris
// headers and stalled bodies, IdleTimeout stays explicit above ReadTimeout so
// net/http does not shrink satellite keep-alive pools, and WriteTimeout stays
// zero for /api/v0/ask SSE streams and 5m+ refinalize drains.
func TestCoreAPIServerTimeouts(t *testing.T) {
	t.Parallel()

	handler := http.NotFoundHandler()
	server := newCoreAPIServer(":8080", handler)
	if server.Addr != ":8080" {
		t.Fatalf("Addr = %q, want :8080", server.Addr)
	}
	if server.Handler == nil {
		t.Fatal("Handler is nil, want non-nil")
	}
	if server.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", server.ReadHeaderTimeout)
	}
	if server.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", server.ReadTimeout)
	}
	if server.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0 (SSE and refinalize drains)", server.WriteTimeout)
	}
	if server.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", server.IdleTimeout)
	}
	if server.IdleTimeout <= server.ReadTimeout {
		t.Errorf("IdleTimeout (%v) must exceed ReadTimeout (%v)", server.IdleTimeout, server.ReadTimeout)
	}
}

// TestCommitListenerServerTimeouts pins the commit listener timeout posture
// (#13181). WriteTimeout must sit strictly between the 60s
// DefaultCommitHandlerTimeout and the 120s satellite CommitForwardTimeout
// proxy bound so an overrun commit still returns 500 before the proxy times
// out, while a hung response never holds a socket indefinitely.
func TestCommitListenerServerTimeouts(t *testing.T) {
	t.Parallel()

	const satelliteCommitForwardTimeout = 120 * time.Second

	handler := http.NotFoundHandler()
	server := newCommitListenerServer(":8089", handler)
	if server.Addr != ":8089" {
		t.Fatalf("Addr = %q, want :8089", server.Addr)
	}
	if server.Handler == nil {
		t.Fatal("Handler is nil, want non-nil")
	}
	if server.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", server.ReadHeaderTimeout)
	}
	if server.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", server.ReadTimeout)
	}
	wantWriteTimeout := extensionhost.DefaultCommitHandlerTimeout + 30*time.Second
	if server.WriteTimeout != wantWriteTimeout {
		t.Errorf("WriteTimeout = %v, want %v", server.WriteTimeout, wantWriteTimeout)
	}
	if !(extensionhost.DefaultCommitHandlerTimeout < server.WriteTimeout && server.WriteTimeout < satelliteCommitForwardTimeout) {
		t.Errorf("WriteTimeout = %v, want strictly between DefaultCommitHandlerTimeout (%v) and satellite CommitForwardTimeout (%v)",
			server.WriteTimeout, extensionhost.DefaultCommitHandlerTimeout, satelliteCommitForwardTimeout)
	}
	if server.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", server.IdleTimeout)
	}
}

func TestCoreAPIServerStalledBodyReadTimesOut(t *testing.T) {
	t.Parallel()
	assertStalledBodyReadTimesOut(t, newCoreAPIServer)
}

func TestCommitListenerServerStalledBodyReadTimesOut(t *testing.T) {
	t.Parallel()
	assertStalledBodyReadTimesOut(t, newCommitListenerServer)
}

func TestCoreAPIServerNormalPostSucceeds(t *testing.T) {
	t.Parallel()
	assertNormalPostSucceeds(t, newCoreAPIServer)
}

func TestCommitListenerServerNormalPostSucceeds(t *testing.T) {
	t.Parallel()
	assertNormalPostSucceeds(t, newCommitListenerServer)
}

// assertStalledBodyReadTimesOut proves that the constructor's ReadTimeout is
// the mechanism that drops a stalled request body: it first asserts that the
// constructor sets a positive ReadTimeout, shrinks it for fast test execution,
// sends headers plus a partial body without EOF, and verifies the handler's
// body read fails with a timeout error.
func assertStalledBodyReadTimesOut(t *testing.T, newServer func(string, http.Handler) *http.Server) {
	t.Helper()

	readErr := make(chan error, 1)
	handler := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		readErr <- err
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := newServer(listener.Addr().String(), handler)
	if server.ReadTimeout <= 0 {
		_ = listener.Close()
		t.Fatalf("constructor ReadTimeout = %v, want > 0 before shrinking for test", server.ReadTimeout)
	}
	server.ReadTimeout = 150 * time.Millisecond

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-serveDone
	})

	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if _, err := fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\npartial"); err != nil {
		t.Fatalf("write partial request: %v", err)
	}

	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("stalled body read returned nil, want timeout error")
		}
		var netErr net.Error
		if !errors.Is(err, os.ErrDeadlineExceeded) && (!errors.As(err, &netErr) || !netErr.Timeout()) {
			t.Fatalf("stalled body read error = %v (%T), want timeout error (net.Error Timeout or os.ErrDeadlineExceeded)", err, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stalled body read did not time out")
	}
}

// assertNormalPostSucceeds verifies that a well-formed POST with a complete
// JSON body completes with 200 OK and exact body bytes echoed under the
// constructor's real production timeout configuration.
func assertNormalPostSucceeds(t *testing.T, newServer func(string, http.Handler) *http.Server) {
	t.Helper()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := newServer(listener.Addr().String(), handler)
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-serveDone
	})

	wantBody := []byte(`{"claim_id":"claim-1","status":"ok"}`)
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: transport,
	}

	resp, err := client.Post("http://"+listener.Addr().String()+"/", "application/json", bytes.NewReader(wantBody))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	gotBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", resp.StatusCode, gotBody)
	}
	if !bytes.Equal(gotBody, wantBody) {
		t.Fatalf("response body = %q, want %q", gotBody, wantBody)
	}
}
