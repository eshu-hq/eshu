// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
)

func TestProcessAlive(t *testing.T) {
	if ProcessAlive(0) {
		t.Fatal("ProcessAlive(0) = true, want false")
	}
	if !ProcessAlive(os.Getpid()) {
		t.Fatalf("ProcessAlive(%d) = false, want true", os.Getpid())
	}
	if ProcessAlive(999999) {
		t.Fatal("ProcessAlive(999999) = true, want false")
	}
}

func TestSocketHealthy(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "eshu.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("net.Listen(unix) error = %v, want nil", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	if !SocketHealthy(socketPath) {
		t.Fatalf("SocketHealthy(%q) = false, want true", socketPath)
	}
	<-acceptDone

	if SocketHealthy(filepath.Join(t.TempDir(), "missing.sock")) {
		t.Fatal("SocketHealthy(missing) = true, want false")
	}
}

// TestSocketHealthyDialsTCPForUpstreamV2Endpoints covers the post-migration
// record shape: "tcp://127.0.0.1:<port>" dials TCP. Legacy Unix paths keep
// dialing "unix" (see TestSocketHealthy); the graph daemon's record.SocketPath
// never moved to TCP and is unaffected.
func TestSocketHealthyDialsTCPForUpstreamV2Endpoints(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(tcp) error = %v, want nil", err)
	}
	endpoint := "tcp://" + listener.Addr().String()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	if !SocketHealthy(endpoint) {
		t.Fatalf("SocketHealthy(%q) = false, want true", endpoint)
	}
	<-acceptDone

	// Fork 3A requires strict "tcp://" prefix matching with no SplitHostPort
	// fallback: a bare host:port must not dial TCP even while the listener is open.
	if SocketHealthy(listener.Addr().String()) {
		t.Fatalf("SocketHealthy(%q) = true without tcp:// prefix, want false", listener.Addr().String())
	}

	if err := listener.Close(); err != nil {
		t.Fatalf("listener.Close() error = %v, want nil", err)
	}
	if SocketHealthy(endpoint) {
		t.Fatalf("SocketHealthy(%q) = true after close, want false", endpoint)
	}
	if SocketHealthy("") {
		t.Fatal("SocketHealthy(\"\") = true, want false")
	}
	if SocketHealthy("tcp://127.0.0.1:0") {
		t.Fatal("SocketHealthy(tcp://127.0.0.1:0) = true, want false")
	}
}

func TestStopEmbeddedPostgresUsesPgCtlFastStop(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	var gotBinary string
	var gotArgs []string
	pgCtlLookPath = func(file string) (string, error) {
		if file != "pg_ctl" {
			t.Fatalf("LookPath() file = %q, want %q", file, "pg_ctl")
		}
		return "/tmp/pg_ctl", nil
	}
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		gotArgs = append([]string(nil), args...)
		return nil
	}

	dataDir := filepath.Join(t.TempDir(), "postgres")
	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}

	if gotBinary != "/tmp/pg_ctl" {
		t.Fatalf("runner binary = %q, want %q", gotBinary, "/tmp/pg_ctl")
	}
	wantArgs := []string{"-D", dataDir, "stop", "-m", "fast"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("runner args = %#v, want %#v", gotArgs, wantArgs)
	}
}

func TestStopEmbeddedPostgresPrefersWorkspacePgCtl(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	pgCtlLookPath = func(file string) (string, error) {
		t.Fatal("LookPath() should not be called when workspace pg_ctl exists")
		return "", nil
	}

	var gotBinary string
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		return nil
	}

	root := t.TempDir()
	dataDir := filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(filepath.Join(root, "postgres", "binaries", "bin"), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v, want nil", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	workspacePgCtl := filepath.Join(root, "postgres", "binaries", "bin", "pg_ctl")
	if err := os.WriteFile(workspacePgCtl, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(pg_ctl) error = %v, want nil", err)
	}

	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}
	if gotBinary != workspacePgCtl {
		t.Fatalf("runner binary = %q, want %q", gotBinary, workspacePgCtl)
	}
}

// v2CacheFixture builds a standard-layout data directory with a PG_VERSION
// and, unless complete is false, a marked v2 download-cache entry whose
// asset directory carries the given major version.
func v2CacheFixture(t *testing.T, major, assetBase string, complete bool) (dataDir, pgCtl string) {
	t.Helper()

	root := t.TempDir()
	dataDir = filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "PG_VERSION"), []byte(major+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(PG_VERSION) error = %v, want nil", err)
	}
	entry := filepath.Join(root, "cache", "embedded-postgres", assetBase+"-0123456789abcdef")
	binDir := filepath.Join(entry, assetBase, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(binDir) error = %v, want nil", err)
	}
	if complete {
		if err := os.WriteFile(filepath.Join(entry, ".complete"), []byte("sha256"), 0o600); err != nil {
			t.Fatalf("WriteFile(.complete) error = %v, want nil", err)
		}
	}
	pgCtl = filepath.Join(binDir, "pg_ctl")
	if err := os.WriteFile(pgCtl, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(pg_ctl) error = %v, want nil", err)
	}
	return dataDir, pgCtl
}

func TestStopEmbeddedPostgresPrefersV2CacheOverPATH(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	dataDir, wantBinary := v2CacheFixture(t, "18", "postgresql-18.6.1-aarch64-unknown-linux-gnu", true)
	pgCtlLookPath = func(file string) (string, error) {
		t.Fatal("LookPath() should not be called when the v2 cache holds a marked, version-matched pg_ctl")
		return "", nil
	}
	var gotBinary string
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		return nil
	}

	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}
	if gotBinary != wantBinary {
		t.Fatalf("runner binary = %q, want v2 cache %q", gotBinary, wantBinary)
	}
}

func TestStopEmbeddedPostgresStillReclaimsLegacyPG16Cache(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	dataDir, wantBinary := v2CacheFixture(t, "16", "postgresql-16.15.1-aarch64-unknown-linux-gnu", true)
	pgCtlLookPath = func(file string) (string, error) {
		t.Fatal("LookPath() should not be called when the v2 cache holds a marked PG16 pg_ctl for a PG16 orphan")
		return "", nil
	}
	var gotBinary string
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		return nil
	}

	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}
	if gotBinary != wantBinary {
		t.Fatalf("runner binary = %q, want legacy v2 cache %q", gotBinary, wantBinary)
	}
}

func TestStopEmbeddedPostgresSkipsUnmarkedV2Cache(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	dataDir, _ := v2CacheFixture(t, "18", "postgresql-18.6.1-aarch64-unknown-linux-gnu", false)
	pgCtlLookPath = func(file string) (string, error) {
		if file != "pg_ctl" {
			t.Fatalf("LookPath() file = %q, want %q", file, "pg_ctl")
		}
		return "/tmp/pg_ctl", nil
	}
	var gotBinary string
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		return nil
	}

	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}
	if gotBinary != "/tmp/pg_ctl" {
		t.Fatalf("runner binary = %q, want PATH fallback without a .complete marker", gotBinary)
	}
}

func TestStopEmbeddedPostgresSkipsMajorVersionMismatch(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
	}()

	dataDir, _ := v2CacheFixture(t, "16", "postgresql-18.6.1-aarch64-unknown-linux-gnu", true)
	pgCtlLookPath = func(string) (string, error) { return "/tmp/pg_ctl", nil }
	var gotBinary string
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		return nil
	}

	if err := StopEmbeddedPostgres(dataDir); err != nil {
		t.Fatalf("StopEmbeddedPostgres() error = %v, want nil", err)
	}
	if gotBinary != "/tmp/pg_ctl" {
		t.Fatalf("runner binary = %q, want PATH fallback on major-version mismatch", gotBinary)
	}
}

// TestStopOrphanedPostgresFromLockFileReclaimsV2TCPOrphan covers the upstream
// v2 postmaster.pid shape: an empty socket-directory line with a valid port
// synthesizes a tcp:// endpoint, and a live TCP ownerless postmaster is
// reclaimed through the pg_ctl chain.
func TestStopOrphanedPostgresFromLockFileReclaimsV2TCPOrphan(t *testing.T) {
	originalLookPath := pgCtlLookPath
	originalRunner := pgCtlRunner
	originalReady := postmasterLockPostgresReady
	defer func() {
		pgCtlLookPath = originalLookPath
		pgCtlRunner = originalRunner
		postmasterLockPostgresReady = originalReady
	}()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen(tcp) error = %v, want nil", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	root := t.TempDir()
	dataDir := filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	writePostmasterPIDForTest(t, dataDir, os.Getpid(), port, "")

	stopCalled := false
	postmasterLockPostgresReady = func(lock postmasterLockFile) bool {
		if lock.port != port {
			t.Fatalf("lock.port = %d, want %d", lock.port, port)
		}
		if want := "tcp://127.0.0.1:" + strconv.Itoa(port); lock.socketPath != want {
			t.Fatalf("lock.socketPath = %q, want synthesized %q", lock.socketPath, want)
		}
		return true
	}
	pgCtlLookPath = func(file string) (string, error) { return "/tmp/pg_ctl", nil }
	pgCtlRunner = func(binary string, args ...string) error {
		stopCalled = true
		if err := listener.Close(); err != nil {
			t.Fatalf("listener.Close() error = %v, want nil", err)
		}
		return nil
	}

	if err := stopOrphanedPostgresFromLockFile(dataDir); err != nil {
		t.Fatalf("stopOrphanedPostgresFromLockFile() error = %v, want nil", err)
	}
	if !stopCalled {
		t.Fatal("pgCtlRunner not called, want reclaim of the live v2 TCP orphan")
	}
	<-acceptDone
}

func TestStopOrphanedPostgresFromLockFileStopsLiveWorkspacePostgres(t *testing.T) {
	originalRunner := pgCtlRunner
	originalReady := postmasterLockPostgresReady
	defer func() {
		pgCtlRunner = originalRunner
		postmasterLockPostgresReady = originalReady
	}()

	socketDir, err := os.MkdirTemp("/tmp", "eshu-pg-sock-")
	if err != nil {
		t.Fatalf("MkdirTemp(/tmp) error = %v, want nil", err)
	}
	defer func() {
		_ = os.RemoveAll(socketDir)
	}()
	listener, err := net.Listen("unix", postgresSocketPath(socketDir, 62261))
	if err != nil {
		t.Fatalf("net.Listen(unix) error = %v, want nil", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	root := t.TempDir()
	dataDir := filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "postgres", "binaries", "bin"), 0o755); err != nil {
		t.Fatalf("MkdirAll(binaries) error = %v, want nil", err)
	}
	workspacePgCtl := filepath.Join(root, "postgres", "binaries", "bin", "pg_ctl")
	if err := os.WriteFile(workspacePgCtl, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(pg_ctl) error = %v, want nil", err)
	}
	writePostmasterPIDForTest(t, dataDir, os.Getpid(), 62261, socketDir)

	var gotBinary string
	var gotArgs []string
	postmasterLockPostgresReady = func(lock postmasterLockFile) bool {
		return lock.port == 62261
	}
	pgCtlRunner = func(binary string, args ...string) error {
		gotBinary = binary
		gotArgs = append([]string(nil), args...)
		if err := listener.Close(); err != nil {
			t.Fatalf("listener.Close() error = %v, want nil", err)
		}
		return nil
	}

	if err := stopOrphanedPostgresFromLockFile(dataDir); err != nil {
		t.Fatalf("stopOrphanedPostgresFromLockFile() error = %v, want nil", err)
	}
	<-acceptDone

	if gotBinary != workspacePgCtl {
		t.Fatalf("runner binary = %q, want %q", gotBinary, workspacePgCtl)
	}
	wantArgs := []string{"-D", dataDir, "stop", "-m", "fast"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("runner args = %#v, want %#v", gotArgs, wantArgs)
	}
}

func TestStopOrphanedPostgresFromLockFileRequiresPostgresProtocol(t *testing.T) {
	originalRunner := pgCtlRunner
	originalReady := postmasterLockPostgresReady
	defer func() {
		pgCtlRunner = originalRunner
		postmasterLockPostgresReady = originalReady
	}()

	socketDir, err := os.MkdirTemp("/tmp", "eshu-pg-sock-")
	if err != nil {
		t.Fatalf("MkdirTemp(/tmp) error = %v, want nil", err)
	}
	defer func() {
		_ = os.RemoveAll(socketDir)
	}()
	listener, err := net.Listen("unix", postgresSocketPath(socketDir, 62261))
	if err != nil {
		t.Fatalf("net.Listen(unix) error = %v, want nil", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	root := t.TempDir()
	dataDir := filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	writePostmasterPIDForTest(t, dataDir, os.Getpid(), 62261, socketDir)

	postmasterLockPostgresReady = func(lock postmasterLockFile) bool {
		return false
	}
	pgCtlRunner = func(binary string, args ...string) error {
		t.Fatal("pgCtlRunner should not be called when the recorded port does not answer as Postgres")
		return nil
	}

	if err := stopOrphanedPostgresFromLockFile(dataDir); err != nil {
		t.Fatalf("stopOrphanedPostgresFromLockFile() error = %v, want nil", err)
	}
	<-acceptDone
}

func TestStartEmbeddedPostgresStopsOwnerlessLivePostgresBeforeStart(t *testing.T) {
	originalNewEmbeddedPostgres := newEmbeddedPostgres
	originalRunner := pgCtlRunner
	originalReady := postmasterLockPostgresReady
	defer func() {
		newEmbeddedPostgres = originalNewEmbeddedPostgres
		pgCtlRunner = originalRunner
		postmasterLockPostgresReady = originalReady
	}()

	socketDir, err := os.MkdirTemp("/tmp", "eshu-pg-sock-")
	if err != nil {
		t.Fatalf("MkdirTemp(/tmp) error = %v, want nil", err)
	}
	defer func() {
		_ = os.RemoveAll(socketDir)
	}()
	listener, err := net.Listen("unix", postgresSocketPath(socketDir, 62261))
	if err != nil {
		t.Fatalf("net.Listen(unix) error = %v, want nil", err)
	}
	defer func() {
		_ = listener.Close()
	}()

	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	root := t.TempDir()
	layout := Layout{
		WorkspaceID: "workspace-id",
		PostgresDir: filepath.Join(root, "postgres"),
		CacheDir:    filepath.Join(root, "cache"),
	}
	dataDir := filepath.Join(layout.PostgresDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	if err := os.MkdirAll(filepath.Join(layout.PostgresDir, "binaries", "bin"), 0o755); err != nil {
		t.Fatalf("MkdirAll(binaries) error = %v, want nil", err)
	}
	workspacePgCtl := filepath.Join(layout.PostgresDir, "binaries", "bin", "pg_ctl")
	if err := os.WriteFile(workspacePgCtl, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(pg_ctl) error = %v, want nil", err)
	}
	writePostmasterPIDForTest(t, dataDir, os.Getpid(), 62261, socketDir)

	stopCalled := false
	postmasterLockPostgresReady = func(lock postmasterLockFile) bool {
		return lock.port == 62261
	}
	pgCtlRunner = func(binary string, args ...string) error {
		if binary != workspacePgCtl {
			t.Fatalf("runner binary = %q, want %q", binary, workspacePgCtl)
		}
		stopCalled = true
		if err := listener.Close(); err != nil {
			t.Fatalf("listener.Close() error = %v, want nil", err)
		}
		return nil
	}
	wantErr := errors.New("start reached")
	newEmbeddedPostgres = func(config embeddedpostgres.Config) embeddedPostgresRuntime {
		return fakeEmbeddedPostgresRuntime{start: func() error {
			if !stopCalled {
				t.Fatal("StartEmbeddedPostgres started postgres before stopping ownerless live postgres")
			}
			return wantErr
		}}
	}

	_, err = StartEmbeddedPostgres(context.Background(), layout)
	if !errors.Is(err, wantErr) {
		t.Fatalf("StartEmbeddedPostgres() error = %v, want %v", err, wantErr)
	}
	<-acceptDone
}

func TestDefaultReclaimDepsUseDefaultProbes(t *testing.T) {
	deps := DefaultReclaimDeps()
	if deps.PIDAlive == nil {
		t.Fatal("DefaultReclaimDeps().PIDAlive = nil, want non-nil")
	}
	if deps.SocketHealthy == nil {
		t.Fatal("DefaultReclaimDeps().SocketHealthy = nil, want non-nil")
	}
	if deps.StopPostgres == nil {
		t.Fatal("DefaultReclaimDeps().StopPostgres = nil, want non-nil")
	}
}

type fakeEmbeddedPostgresRuntime struct {
	start func() error
}

func (f fakeEmbeddedPostgresRuntime) Start() error {
	if f.start == nil {
		return nil
	}
	return f.start()
}

func (f fakeEmbeddedPostgresRuntime) Stop() error {
	return nil
}

func (f fakeEmbeddedPostgresRuntime) Info() embeddedpostgres.InstanceInfo {
	return embeddedpostgres.InstanceInfo{}
}

func (f fakeEmbeddedPostgresRuntime) Close() error {
	return nil
}

func writePostmasterPIDForTest(t *testing.T, dataDir string, pid, port int, socketDir string) {
	t.Helper()

	content := strings.Join([]string{
		strconv.Itoa(pid),
		dataDir,
		"1715010000",
		strconv.Itoa(port),
		socketDir,
		"localhost",
		"0",
		"ready",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dataDir, "postmaster.pid"), []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(postmaster.pid) error = %v, want nil", err)
	}
}
