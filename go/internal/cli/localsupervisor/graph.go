// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

var (
	localGraphHTTPHealthy = graphHTTPHealthy
	localGraphBoltHealthy = graphBoltHealthy
)

// ManagedGraph describes the connection and process details of a local graph
// backend owned or recorded for a workspace. The zero value is not usable;
// construct one through ManagedGraphFromRecord.
type ManagedGraph struct {
	Backend    querycontract.GraphBackend
	Version    string
	BinaryPath string
	Address    string
	BoltPort   int
	HTTPPort   int
	DataDir    string
	LogPath    string
	Username   string
	Password   string
	PID        int
	Cmd        *exec.Cmd
	logFile    io.Closer
	shutdown   func(context.Context) error
}

func startManagedLocalGraph(_ context.Context, _ eshulocal.Layout, runtimeConfig RuntimeConfig) (*ManagedGraph, error) {
	if runtimeConfig.GraphBackend != querycontract.GraphBackendNeo4j {
		return nil, fmt.Errorf("graph backend %q is not supported; %q is the only supported graph backend", runtimeConfig.GraphBackend, querycontract.GraphBackendNeo4j)
	}
	return nil, fmt.Errorf(
		"managed local graph startup is not supported for %q; run an external Neo4j instance (for example via Docker Compose) or use --profile %s",
		runtimeConfig.GraphBackend,
		querycontract.ProfileLocalLightweight,
	)
}

// StopManagedGraph shuts a managed graph backend down within timeout, using the
// in-process shutdown hook when there is one and SIGTERM-then-kill otherwise. A
// nil graph is a no-op.
func StopManagedGraph(graph *ManagedGraph, timeout time.Duration) error {
	if graph == nil {
		return nil
	}
	defer func() {
		if graph.logFile != nil {
			_ = graph.logFile.Close()
		}
	}()

	if graph.shutdown != nil {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return graph.shutdown(ctx)
	}

	if graph.Cmd == nil || graph.Cmd.Process == nil {
		return nil
	}
	if graph.Cmd.ProcessState != nil && graph.Cmd.ProcessState.Exited() {
		return nil
	}
	if err := graph.Cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		_ = graph.Cmd.Process.Kill()
		return fmt.Errorf("signal graph backend: %w", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- graph.Cmd.Wait()
	}()

	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		return err
	case <-time.After(timeout):
		if err := graph.Cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("kill graph backend: %w", err)
		}
		<-done
		return nil
	}
}

func stopRecordedLocalGraph(record eshulocal.OwnerRecord) error {
	graph := ManagedGraphFromRecord(record)
	if graph == nil {
		return nil
	}
	process, err := os.FindProcess(graph.PID)
	if err != nil {
		return fmt.Errorf("find graph backend process: %w", err)
	}
	if err := process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("signal graph backend: %w", err)
	}
	deadline := time.Now().Add(GraphShutdownTimeout)
	for time.Now().Before(deadline) {
		if !graphHealthyFromOwnerRecord(record) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("kill graph backend: %w", err)
	}
	return nil
}

// ManagedGraphFromRecord rebuilds the connection details of a graph backend
// another process owns, so a client can reach it without supervising it. It
// returns nil when the record names no backend.
func ManagedGraphFromRecord(record eshulocal.OwnerRecord) *ManagedGraph {
	if record.GraphBackend == "" {
		return nil
	}
	return &ManagedGraph{
		Backend:    querycontract.GraphBackend(record.GraphBackend),
		Version:    record.GraphVersion,
		Address:    record.GraphAddress,
		BoltPort:   record.GraphBoltPort,
		HTTPPort:   record.GraphHTTPPort,
		DataDir:    record.GraphDataDir,
		PID:        record.GraphPID,
		Username:   record.GraphUsername,
		Password:   record.GraphPassword,
		BinaryPath: "",
	}
}

func graphEnvOverrides(graph *ManagedGraph) map[string]string {
	if graph == nil || graph.Backend != querycontract.GraphBackendNeo4j || graph.BoltPort <= 0 {
		return nil
	}
	address := strings.TrimSpace(graph.Address)
	if address == "" {
		address = localGraphBindAddress
	}
	boltURI := fmt.Sprintf("bolt://%s:%d", address, graph.BoltPort)
	username := graph.Username
	if username == "" {
		username = localGraphDefaultUsername
	}
	// Keep the ESHU-prefixed variables as canonical and NEO4J_* as legacy
	// compatibility for code paths that have not yet moved to ESHU_* names.
	return map[string]string{
		"ESHU_NEO4J_URI":      boltURI,
		"ESHU_NEO4J_USERNAME": username,
		"ESHU_NEO4J_PASSWORD": graph.Password,
		"ESHU_NEO4J_DATABASE": GraphDatabaseName,
		"NEO4J_URI":           boltURI,
		"NEO4J_USERNAME":      username,
		"NEO4J_PASSWORD":      graph.Password,
		"NEO4J_DATABASE":      GraphDatabaseName,
		"DEFAULT_DATABASE":    GraphDatabaseName,
	}
}

func graphAddress(graph *ManagedGraph) string {
	if graph == nil {
		return ""
	}
	return graph.Address
}

func graphPID(graph *ManagedGraph) int {
	if graph == nil {
		return 0
	}
	return graph.PID
}

func graphBoltPort(graph *ManagedGraph) int {
	if graph == nil {
		return 0
	}
	return graph.BoltPort
}

func graphHTTPPort(graph *ManagedGraph) int {
	if graph == nil {
		return 0
	}
	return graph.HTTPPort
}

func graphDataDir(graph *ManagedGraph) string {
	if graph == nil {
		return ""
	}
	return graph.DataDir
}

func graphVersion(graph *ManagedGraph) string {
	if graph == nil {
		return ""
	}
	return graph.Version
}

func graphUsername(graph *ManagedGraph) string {
	if graph == nil {
		return ""
	}
	return graph.Username
}

func graphPassword(graph *ManagedGraph) string {
	if graph == nil {
		return ""
	}
	return graph.Password
}

func graphHealthyFromOwnerRecord(record eshulocal.OwnerRecord) bool {
	if record.GraphPID <= 0 {
		return false
	}
	address := strings.TrimSpace(record.GraphAddress)
	if address == "" {
		address = localGraphBindAddress
	}
	if record.GraphBoltPort <= 0 || record.GraphHTTPPort <= 0 {
		return false
	}
	return ProcessAlive(record.GraphPID) &&
		localGraphHTTPHealthy(address, record.GraphHTTPPort, GraphHealthTimeout) &&
		localGraphBoltHealthy(address, record.GraphBoltPort, GraphHealthTimeout)
}

func graphHTTPHealthy(address string, port int, timeout time.Duration) bool {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(fmt.Sprintf("http://%s:%d/health", address, port))
	if err != nil {
		return false
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	return resp.StatusCode == http.StatusOK
}

// graphBoltHandshake is the 20-byte client preamble: 4-byte Bolt magic followed
// by four 4-byte version proposals (5.1, 5.0, 4.4, 4.0). The server must reply
// with 4 bytes (the selected version) before we consider Bolt ready.
var graphBoltHandshake = []byte{
	0x60, 0x60, 0xB0, 0x17, // magic
	0x00, 0x00, 0x01, 0x05, // Bolt 5.1
	0x00, 0x00, 0x00, 0x05, // Bolt 5.0
	0x00, 0x00, 0x04, 0x04, // Bolt 4.4
	0x00, 0x00, 0x00, 0x04, // Bolt 4.0
}

func graphBoltHealthy(address string, port int, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(address, fmt.Sprintf("%d", port)), timeout)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(graphBoltHandshake); err != nil {
		return false
	}
	var response [4]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil {
		return false
	}
	return graphBoltSelectedOfferedVersion(response)
}

func graphBoltSelectedOfferedVersion(response [4]byte) bool {
	var zero [4]byte
	if response == zero {
		return false
	}
	for offset := 4; offset < len(graphBoltHandshake); offset += 4 {
		var offered [4]byte
		copy(offered[:], graphBoltHandshake[offset:offset+4])
		if response == offered {
			return true
		}
	}
	return false
}
