// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func TestStartManagedLocalGraphRejectsUnsupportedBackendsAndDirectSidecarStartup(t *testing.T) {
	t.Run("unsupported backend fails closed", func(t *testing.T) {
		_, err := startManagedLocalGraph(context.Background(), eshulocal.Layout{}, RuntimeConfig{
			Profile:      querycontract.ProfileLocalAuthoritative,
			GraphBackend: "nornicdb",
		})
		if err == nil || !strings.Contains(err.Error(), "neo4j") {
			t.Fatalf("startManagedLocalGraph() error = %v, want neo4j-only error", err)
		}
	})

	t.Run("neo4j returns actionable external-instance guidance", func(t *testing.T) {
		_, err := startManagedLocalGraph(context.Background(), eshulocal.Layout{}, RuntimeConfig{
			Profile:      querycontract.ProfileLocalAuthoritative,
			GraphBackend: querycontract.GraphBackendNeo4j,
		})
		if err == nil || !strings.Contains(err.Error(), "external Neo4j") {
			t.Fatalf("startManagedLocalGraph() error = %v, want external Neo4j guidance", err)
		}
	})
}

func TestGraphBoltHealthyReturnsFalseWhenServerAcceptsButIgnoresProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		conn, _ := ln.Accept()
		if conn != nil {
			_ = conn.Close()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	if graphBoltHealthy(addr.IP.String(), addr.Port, time.Second) {
		t.Fatal("graphBoltHealthy() = true for server that closes without Bolt response, want false")
	}
}

func TestGraphBoltHealthyReturnsTrueWhenServerRespondsToHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		conn, _ := ln.Accept()
		if conn == nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [20]byte
		_, _ = io.ReadFull(conn, buf[:])
		_, _ = conn.Write([]byte{0x00, 0x00, 0x00, 0x05}) // Bolt 5.0
	}()
	addr := ln.Addr().(*net.TCPAddr)
	if !graphBoltHealthy(addr.IP.String(), addr.Port, time.Second) {
		t.Fatal("graphBoltHealthy() = false for server that completes Bolt handshake, want true")
	}
}

func TestStopManagedLocalGraphUsesShutdownHook(t *testing.T) {
	shutdownCalled := false
	graph := &ManagedGraph{
		logFile: io.NopCloser(strings.NewReader("")),
		shutdown: func(ctx context.Context) error {
			shutdownCalled = true
			return nil
		},
	}

	if err := StopManagedGraph(graph, time.Second); err != nil {
		t.Fatalf("StopManagedGraph() error = %v, want nil", err)
	}
	if !shutdownCalled {
		t.Fatal("StopManagedGraph() did not call shutdown hook")
	}
}
