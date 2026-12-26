// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
)

func TestPostgresDSNUsesLoopbackTCP(t *testing.T) {
	t.Parallel()

	got := PostgresDSN("127.0.0.1", 15439)
	want := "host=127.0.0.1 port=15439 user=eshu password=change-me dbname=postgres sslmode=disable"
	if got != want {
		t.Fatalf("PostgresDSN() = %q, want %q", got, want)
	}
}

func TestEmbeddedPostgresConfigUsesUpstreamV2Storage(t *testing.T) {
	t.Parallel()

	// The config carries only v2 value builders: Storage instead of the
	// removed BinariesPath/RuntimePath/CachePath/DataPath setters, Port(0)
	// for native bind-conflict retry, and a long StartTimeout covering
	// first-run bundle downloads. Construction must accept it; the live
	// bootstrap test proves a real runtime starts from it.
	config := embeddedPostgresConfig(
		"/workspace/postgres/data",
		"/workspace/postgres/runtime",
		"/workspace/cache/embedded-postgres",
		io.Discard,
	)
	runtime := embeddedpostgres.NewDatabase(config)
	if runtime == nil {
		t.Fatal("NewDatabase() = nil, want runtime from v2 storage config")
	}
}

// TestEmbeddedPostgresConfigAvoidsV1LifecycleKeys pins the v2 validateConfig
// contract: listen_addresses, unix_socket_directories, and BinariesPath are
// rejected, so their absence here is load-bearing, not stylistic.
func TestEmbeddedPostgresConfigAvoidsV1LifecycleKeys(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("postgres_unix.go")
	if err != nil {
		t.Fatalf("ReadFile(postgres_unix.go) error = %v, want nil", err)
	}
	for _, key := range []string{"Version(embeddedpostgres.V18)", `Locale("C")`, `Encoding("UTF8")`, "Port(0)", "Storage(embeddedpostgres.Storage{", "StartTimeout(2 * time.Minute)"} {
		if !strings.Contains(string(source), key) {
			t.Fatalf("postgres_unix.go does not contain %q; v2 requires V18, Locale(C), Encoding(UTF8), Port(0) allocation, Storage, and a >= 2m start timeout", key)
		}
	}
	// Quoted keys: the prose comment above StartParameters names the same
	// lifecycle keys, so only a quoted map key counts as carrying one.
	for _, banned := range []string{`"listen_addresses"`, `"unix_socket_directories"`, "BinariesPath(", "RuntimePath(", "CachePath(", "DataPath("} {
		if strings.Contains(string(source), banned) {
			t.Fatalf("postgres_unix.go contains %q; v2 validateConfig rejects it", banned)
		}
	}
}

// TestLocalPostgresPoolHoldersCoverEveryLocalProcessThatOpensAPool pins the
// enumerated holder list against the processes that actually open a pool on
// this server.
//
// This is the assertion that carries the budget. The ceiling is DEFINED as
// len(holders)*perProcess+reserved, so a test comparing the ceiling to that
// product proves nothing on its own -- it is the same expression twice. What
// can go wrong is the list falling behind the code that starts these
// processes, or someone shortening it to make a budget complaint go away. This
// test fails in both cases.
//
// Sources for the list, to check it against when a process is added:
//   - internal/cli/localsupervisor/host.go starts eshu-reducer and
//     eshu-ingester as supervised children, and StartMCPSession starts one
//     session eshu-api per MCP session (the satellite eshu-mcp-server
//     holds no pool; it reads through the session API).
//   - external CLI workflows (such as `eshu vuln-scan repo` in eshu-cli) may
//     attach to a running owner and launch a short-lived eshu-api plus
//     eshu-bootstrap-index against that owner's Postgres.
func TestLocalPostgresPoolHoldersCoverEveryLocalProcessThatOpensAPool(t *testing.T) {
	t.Parallel()

	want := []string{
		"eshu-reducer",
		"eshu-ingester",
		"eshu-api",
		"eshu-api", // vulnscan one-shot; shares the binary with the session child.
		"eshu-bootstrap-index",
	}
	// Compare multisets, not sets: two holders share the eshu-api
	// binary, so a set fold would let a swapped duplicate pass silently.
	got := make(map[string]int, len(localPostgresPoolHolders))
	for _, holder := range localPostgresPoolHolders {
		got[holder]++
	}
	for _, holder := range want {
		if got[holder] == 0 {
			t.Fatalf("localPostgresPoolHolders is missing %q; it holds %v. Every process that opens a pool against the embedded server must be listed, because the ceiling is derived from len()",
				holder, localPostgresPoolHolders)
		}
		got[holder]--
	}
	if len(localPostgresPoolHolders) != len(want) {
		t.Fatalf("localPostgresPoolHolders = %v (%d entries), want the %d known holders; add the new holder to `want` here and to the budget note in docs/public/reference/postgres-operations.md",
			localPostgresPoolHolders, len(localPostgresPoolHolders), len(want))
	}
}

// TestEmbeddedPostgresMaxConnectionsCoversLocalPoolBudget extends the #4456
// connection-budget invariant to the embedded local server.
//
// internal/runtime enforces this for the Compose stacks
// (TestComposePostgresMaxConnectionsCoversPoolBudget). The embedded server was
// exempt and carried a bare "35" literal, which is below the budget for even a
// single pool-holding process (30 + 20 reserved = 50).
//
// What this test can and cannot prove, stated plainly: the ceiling is derived
// from the same three figures it is compared against, so this catches a literal
// substituted for the derivation and nothing subtler. The list itself is pinned
// by TestLocalPostgresPoolHoldersCoverEveryLocalProcessThatOpensAPool above,
// which is where the real coverage lives.
func TestEmbeddedPostgresMaxConnectionsCoversLocalPoolBudget(t *testing.T) {
	t.Parallel()

	peakDemand := len(localPostgresPoolHolders) * localPostgresPerProcessPoolConns
	want := peakDemand + localPostgresReservedConns

	if LocalPostgresMaxConnections < want {
		t.Fatalf("LocalPostgresMaxConnections = %d, want >= %d (%d pool-holding services * %d per-process pool + %d reserved/admin)",
			LocalPostgresMaxConnections, want,
			len(localPostgresPoolHolders), localPostgresPerProcessPoolConns, localPostgresReservedConns)
	}
}

// TestEmbeddedPostgresConfigCarriesDerivedMaxConnections pins the start
// parameters to the derived constant.
//
// It reads this package's own source because embeddedpostgres.Config keeps
// startParameters unexported with no getter, so the value cannot be read back
// off the config. That makes this a weak check by construction: it proves the
// call site still spells the constant, not that the server honours it. The
// running server is covered by
// TestStartEmbeddedPostgresBootstrapsThroughUpstreamV2Live, which asserts
// SHOW max_connections against a real postmaster.
func TestEmbeddedPostgresConfigCarriesDerivedMaxConnections(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile("postgres_unix.go")
	if err != nil {
		t.Fatalf("ReadFile(postgres_unix.go) error = %v, want nil", err)
	}
	want := `"max_connections": strconv.Itoa(ResolveLocalPostgresMaxConnections(os.Getenv)),`
	if !strings.Contains(string(source), want) {
		t.Fatalf("postgres_unix.go start parameters do not carry %s; max_connections must stay derived from the budget, not a literal", want)
	}
}

// TestResolveLocalPostgresMaxConnectionsFollowsConfiguredPool covers the gap a
// compile-time ceiling cannot: localsupervisor.ChildEnv passes
// ESHU_POSTGRES_MAX_OPEN_CONNS through to every child untouched, so an operator
// who raises the documented knob raises each child's pool while a fixed ceiling
// stays put. postgres-tuning.md states the invariant as
// sum(pool-holding services * ESHU_POSTGRES_MAX_OPEN_CONNS); this asserts the
// embedded server actually satisfies it for a configured pool rather than only
// for the default (#6603 review).
func TestResolveLocalPostgresMaxConnectionsFollowsConfiguredPool(t *testing.T) {
	t.Parallel()

	holders := len(localPostgresPoolHolders)
	for _, tc := range []struct {
		name string
		set  string
		want int
	}{
		{name: "unset uses the derived floor", set: "", want: LocalPostgresMaxConnections},
		{name: "default restates the floor", set: "30", want: LocalPostgresMaxConnections},
		{name: "raised pool raises the ceiling", set: "60", want: holders*60 + localPostgresReservedConns},
		{name: "large pool raises the ceiling", set: "100", want: holders*100 + localPostgresReservedConns},
		{name: "lowered pool cannot lower the floor", set: "5", want: LocalPostgresMaxConnections},
		{name: "zero is not honoured", set: "0", want: LocalPostgresMaxConnections},
		{name: "negative is not honoured", set: "-8", want: LocalPostgresMaxConnections},
		{name: "unparseable is not honoured", set: "sixty", want: LocalPostgresMaxConnections},
		{name: "whitespace is not a value", set: "   ", want: LocalPostgresMaxConnections},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string {
				if key != localPostgresMaxOpenConnsEnv {
					t.Fatalf("read unexpected env key %q, want only %q", key, localPostgresMaxOpenConnsEnv)
				}
				return tc.set
			}
			if got := ResolveLocalPostgresMaxConnections(getenv); got != tc.want {
				t.Fatalf("ResolveLocalPostgresMaxConnections(%q) = %d, want %d", tc.set, got, tc.want)
			}
		})
	}
}

// TestResolveLocalPostgresMaxConnectionsCoversTheConfiguredPoolBudget states the
// invariant itself rather than the arithmetic, so it still fails if the formula
// is changed to something that happens to match the cases above.
func TestResolveLocalPostgresMaxConnectionsCoversTheConfiguredPoolBudget(t *testing.T) {
	t.Parallel()

	for _, perProcess := range []int{1, 30, 45, 60, 100, 250} {
		getenv := func(string) string { return strconv.Itoa(perProcess) }
		got := ResolveLocalPostgresMaxConnections(getenv)
		demand := len(localPostgresPoolHolders)*perProcess + localPostgresReservedConns
		if got < demand {
			t.Fatalf("ESHU_POSTGRES_MAX_OPEN_CONNS=%d: ceiling %d is below the pool budget %d (%d holders * %d + %d reserved)",
				perProcess, got, demand, len(localPostgresPoolHolders), perProcess, localPostgresReservedConns)
		}
		if got < LocalPostgresMaxConnections {
			t.Fatalf("ESHU_POSTGRES_MAX_OPEN_CONNS=%d: ceiling %d fell below the documented floor %d",
				perProcess, got, LocalPostgresMaxConnections)
		}
	}
}

// TestResolveLocalPostgresMaxConnectionsNilGetenvUsesFloor pins the nil case,
// which the config path does not take but a caller could.
func TestResolveLocalPostgresMaxConnectionsNilGetenvUsesFloor(t *testing.T) {
	t.Parallel()

	if got := ResolveLocalPostgresMaxConnections(nil); got != LocalPostgresMaxConnections {
		t.Fatalf("ResolveLocalPostgresMaxConnections(nil) = %d, want %d", got, LocalPostgresMaxConnections)
	}
}

// stubEmbeddedPostgresRuntime fakes the upstream v2 lifecycle: Start reports
// the scripted error, Info reports the scripted allocation, and Close records
// its order relative to the log-file close so tests can pin the deferred-tail
// lifetime (log must stay open until runtime Close finishes).
type stubEmbeddedPostgresRuntime struct {
	startFn func() error
	closeFn func() error
	info    embeddedpostgres.InstanceInfo
}

func (s *stubEmbeddedPostgresRuntime) Start() error {
	if s.startFn == nil {
		return nil
	}
	return s.startFn()
}
func (s *stubEmbeddedPostgresRuntime) Stop() error { return nil }
func (s *stubEmbeddedPostgresRuntime) Info() embeddedpostgres.InstanceInfo {
	return s.info
}

func (s *stubEmbeddedPostgresRuntime) Close() error {
	if s.closeFn == nil {
		return nil
	}
	return s.closeFn()
}

func TestStartEmbeddedPostgresFailsFastWithoutRetryingPortCollision(t *testing.T) {
	root := t.TempDir()
	layout := Layout{
		WorkspaceID: "ws-no-retry",
		PostgresDir: filepath.Join(root, "pg"),
		CacheDir:    filepath.Join(root, "cache"),
		LogsDir:     filepath.Join(root, "logs"),
	}

	origNew := newEmbeddedPostgres
	origOpenLog := openPostgresStartupLogWriter
	t.Cleanup(func() {
		newEmbeddedPostgres = origNew
		openPostgresStartupLogWriter = origOpenLog
	})

	// Port(0) leaves allocation and bind-conflict retry to upstream v2, so
	// this package must attempt Start exactly once: even a "process already
	// listening on port" error is terminal here.
	var events []string
	attempts := 0
	newEmbeddedPostgres = func(embeddedpostgres.Config) embeddedPostgresRuntime {
		return &stubEmbeddedPostgresRuntime{
			startFn: func() error {
				attempts++
				return errors.New("process already listening on port 15433")
			},
			closeFn: func() error {
				events = append(events, "runtime-close")
				return nil
			},
		}
	}
	openPostgresStartupLogWriter = func(got Layout) (io.Writer, func()) {
		writer, closeFn := postgresStartupLogWriter(got)
		if closeFn == nil {
			t.Fatalf("postgresStartupLogWriter(%+v) returned nil closer, want file closer", got)
		}
		return writer, func() {
			events = append(events, "log-close")
			closeFn()
		}
	}

	_, err := StartEmbeddedPostgres(context.Background(), layout)
	if err == nil || !strings.Contains(err.Error(), "process already listening on port 15433") {
		t.Fatalf("StartEmbeddedPostgres() error = %v, want port collision surfaced without retry", err)
	}
	if attempts != 1 {
		t.Fatalf("Start() attempts = %d, want 1 (v2 retries Port(0) bind conflicts natively)", attempts)
	}
	// The runtime closes first so v2 can flush its deferred tail to the
	// still-open log; the file closes second. Reversing that order makes
	// Close fail with a joined "file already closed" error.
	if want := []string{"runtime-close", "log-close"}; !slices.Equal(events, want) {
		t.Fatalf("close order = %#v, want %#v (runtime close before log close)", events, want)
	}
	if _, statErr := os.Stat(filepath.Join(layout.LogsDir, "postgres.log")); statErr != nil {
		t.Fatalf("Stat(postgres.log) error = %v, want created log file", statErr)
	}
}

// TestManagedPostgresCloseWritesDeferredTailToWorkspaceLog pins the log-file
// lifetime fix: v2 writes its redacted 32 KiB tail to the configured logger
// at Close time, so the log must stay open until runtime Close finishes. The
// fake writes like v2 does; if the implementation closed the file first, the
// write fails and Close returns a joined "file already closed" error.
func TestManagedPostgresCloseWritesDeferredTailToWorkspaceLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "postgres.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("OpenFile(postgres.log) error = %v, want nil", err)
	}
	managed := &ManagedPostgres{
		DataDir:   t.TempDir(),
		logCloser: func() { _ = logFile.Close() },
		runtime: &stubEmbeddedPostgresRuntime{
			closeFn: func() error {
				_, err := logFile.WriteString("deferred-tail")
				return err
			},
		},
	}

	if err := managed.Close(); err != nil {
		t.Fatalf("Close() error = %v, want nil (log must stay open until runtime Close finishes)", err)
	}
	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile(postgres.log) error = %v, want nil", err)
	}
	if string(content) != "deferred-tail" {
		t.Fatalf("postgres.log = %q, want deferred tail written at Close", content)
	}
}

func TestManagedPostgresCloseFallsBackToPgCtlOnRuntimeError(t *testing.T) {
	originalRunner := pgCtlRunner
	defer func() { pgCtlRunner = originalRunner }()

	t.Run("runtime error falls back to pg_ctl and succeeds", func(t *testing.T) {
		var gotBinary string
		var gotArgs []string
		pgCtlRunner = func(binary string, args ...string) error {
			gotBinary = binary
			gotArgs = append([]string(nil), args...)
			return nil
		}

		dataDir := t.TempDir()
		ctlPath := filepath.Join(t.TempDir(), "bin", "pg_ctl")
		logClosed := false
		managed := &ManagedPostgres{
			DataDir:   dataDir,
			CtlPath:   ctlPath,
			logCloser: func() { logClosed = true },
			runtime: &stubEmbeddedPostgresRuntime{
				closeFn: func() error { return errors.New("supervisor gone") },
			},
		}

		if err := managed.Close(); err != nil {
			t.Fatalf("Close() error = %v, want nil when pg_ctl fallback succeeds", err)
		}
		if !logClosed {
			t.Fatal("logCloser was not called")
		}
		if gotBinary != ctlPath {
			t.Fatalf("pg_ctl binary = %q, want %q", gotBinary, ctlPath)
		}
		wantArgs := []string{"-D", dataDir, "stop", "-m", "fast"}
		if strings.Join(gotArgs, " ") != strings.Join(wantArgs, " ") {
			t.Fatalf("pg_ctl args = %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("runtime error and pg_ctl error are joined", func(t *testing.T) {
		runtimeErr := errors.New("supervisor gone")
		pgCtlErr := errors.New("pg_ctl failed")
		pgCtlRunner = func(string, ...string) error { return pgCtlErr }

		managed := &ManagedPostgres{
			DataDir: t.TempDir(),
			CtlPath: filepath.Join(t.TempDir(), "bin", "pg_ctl"),
			runtime: &stubEmbeddedPostgresRuntime{
				closeFn: func() error { return runtimeErr },
			},
		}

		err := managed.Close()
		if !errors.Is(err, runtimeErr) || !errors.Is(err, pgCtlErr) {
			t.Fatalf("Close() error = %v, want joined runtimeErr and pgCtlErr", err)
		}
	})

	t.Run("nil runtime falls back to pg_ctl", func(t *testing.T) {
		called := false
		pgCtlRunner = func(string, ...string) error {
			called = true
			return nil
		}

		managed := &ManagedPostgres{
			DataDir: t.TempDir(),
			CtlPath: filepath.Join(t.TempDir(), "bin", "pg_ctl"),
		}

		if err := managed.Close(); err != nil {
			t.Fatalf("Close() error = %v, want nil", err)
		}
		if !called {
			t.Fatal("pg_ctl fallback was not called for nil runtime")
		}
	})
}

func TestReadPostmasterLockFileWithEmptySocketDirSynthesizesTCP(t *testing.T) {
	dataDir := t.TempDir()
	content := strings.Join([]string{
		strconv.Itoa(os.Getpid()),
		dataDir,
		"1715010000",
		"54321",
		"",
		"localhost",
		"0",
		"ready",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dataDir, "postmaster.pid"), []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(postmaster.pid) error = %v, want nil", err)
	}

	// Upstream v2 pins loopback TCP with an empty socket-directory line, so an
	// empty fifth line with a valid port synthesizes a tcp:// endpoint rather
	// than reporting no lock.
	lock, err := readPostmasterLockFile(dataDir)
	if err != nil {
		t.Fatalf("readPostmasterLockFile() error = %v, want nil", err)
	}
	if lock.port != 54321 {
		t.Fatalf("lock.port = %d, want 54321", lock.port)
	}
	if want := "tcp://127.0.0.1:54321"; lock.socketPath != want {
		t.Fatalf("lock.socketPath = %q, want %q", lock.socketPath, want)
	}
}

func TestReadPostmasterLockFileWithSocketDirUsesUnixPath(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "postgres", "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
	}
	writePostmasterPIDForTest(t, dataDir, os.Getpid(), 54321, filepath.Join(root, "sock"))

	// Legacy v1 postmaster.pid files carry a socket directory and keep
	// resolving to the Unix rendezvous path.
	lock, err := readPostmasterLockFile(dataDir)
	if err != nil {
		t.Fatalf("readPostmasterLockFile() error = %v, want nil", err)
	}
	if want := postgresSocketPath(filepath.Join(root, "sock"), 54321); lock.socketPath != want {
		t.Fatalf("lock.socketPath = %q, want %q", lock.socketPath, want)
	}
}

func TestStartEmbeddedPostgresPreStartPGVersionGuard(t *testing.T) {
	tests := []struct {
		name           string
		writePGVersion bool
		pgVersion      string
		wantVersionErr bool
	}{
		{
			name:           "pg 16 fails before start with reset guidance",
			writePGVersion: true,
			pgVersion:      "16\n",
			wantVersionErr: true,
		},
		{
			name:           "pg 17 fails before start with reset guidance",
			writePGVersion: true,
			pgVersion:      "17\n",
			wantVersionErr: true,
		},
		{
			name:           "malformed PG_VERSION fails before start",
			writePGVersion: true,
			pgVersion:      "not-a-version\n",
			wantVersionErr: true,
		},
		{
			name:           "empty PG_VERSION fails before start",
			writePGVersion: true,
			pgVersion:      "   \n",
			wantVersionErr: true,
		},
		{
			name:           "pg 18 proceeds to runtime start",
			writePGVersion: true,
			pgVersion:      "18\n",
			wantVersionErr: false,
		},
		{
			name:           "missing PG_VERSION proceeds to runtime start",
			writePGVersion: false,
			wantVersionErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			layout := Layout{
				WorkspaceID: "ws-pg-version",
				PostgresDir: filepath.Join(root, "postgres"),
				CacheDir:    filepath.Join(root, "cache"),
				LogsDir:     filepath.Join(root, "logs"),
			}
			dataDir := filepath.Join(layout.PostgresDir, "data")
			pgVersionPath := filepath.Join(dataDir, "PG_VERSION")
			if tc.writePGVersion {
				if err := os.MkdirAll(dataDir, 0o700); err != nil {
					t.Fatalf("MkdirAll(dataDir) error = %v, want nil", err)
				}
				if err := os.WriteFile(pgVersionPath, []byte(tc.pgVersion), 0o600); err != nil {
					t.Fatalf("WriteFile(PG_VERSION) error = %v, want nil", err)
				}
			}

			origNew := newEmbeddedPostgres
			t.Cleanup(func() { newEmbeddedPostgres = origNew })

			startCalled := false
			sentinelStartErr := errors.New("start reached")
			newEmbeddedPostgres = func(embeddedpostgres.Config) embeddedPostgresRuntime {
				return &stubEmbeddedPostgresRuntime{
					startFn: func() error {
						startCalled = true
						return sentinelStartErr
					},
				}
			}

			_, err := StartEmbeddedPostgres(context.Background(), layout)
			if tc.wantVersionErr {
				if !errors.Is(err, ErrIncompatiblePostgresVersion) {
					t.Fatalf("StartEmbeddedPostgres() error = %v, want ErrIncompatiblePostgresVersion", err)
				}
				if startCalled {
					t.Fatal("runtime.Start() was called despite incompatible PG_VERSION")
				}
				if !strings.Contains(err.Error(), dataDir) {
					t.Fatalf("error = %q, want dataDir %q named in guidance", err.Error(), dataDir)
				}
				if !strings.Contains(strings.ToLower(err.Error()), "remove") {
					t.Fatalf("error = %q, want reset/remove guidance", err.Error())
				}
				// Must never auto-delete the existing data directory.
				if _, statErr := os.Stat(pgVersionPath); statErr != nil {
					t.Fatalf("Stat(%q) error = %v, want existing dataDir preserved without auto-delete", pgVersionPath, statErr)
				}
				return
			}
			if !errors.Is(err, sentinelStartErr) {
				t.Fatalf("StartEmbeddedPostgres() error = %v, want %v", err, sentinelStartErr)
			}
			if !startCalled {
				t.Fatal("runtime.Start() was not called for compatible/fresh dataDir")
			}
		})
	}
}

func TestStartEmbeddedPostgresCleansUpRuntimeOnPostStartFailure(t *testing.T) {
	t.Run("ping failure closes runtime before log and falls back to pg_ctl on close error", func(t *testing.T) {
		root := t.TempDir()
		layout := Layout{
			WorkspaceID: "ws-ping-fail",
			PostgresDir: filepath.Join(root, "postgres"),
			CacheDir:    filepath.Join(root, "cache"),
			LogsDir:     filepath.Join(root, "logs"),
		}

		origNew := newEmbeddedPostgres
		origOpenLog := openPostgresStartupLogWriter
		origPing := pingLocalPostgres
		origPgCtl := pgCtlRunner
		t.Cleanup(func() {
			newEmbeddedPostgres = origNew
			openPostgresStartupLogWriter = origOpenLog
			pingLocalPostgres = origPing
			pgCtlRunner = origPgCtl
		})

		var events []string
		binariesDir := filepath.Join(root, "binaries")
		newEmbeddedPostgres = func(embeddedpostgres.Config) embeddedPostgresRuntime {
			return &stubEmbeddedPostgresRuntime{
				info: embeddedpostgres.InstanceInfo{
					Port:        15439,
					BinariesDir: binariesDir,
				},
				closeFn: func() error {
					events = append(events, "runtime-close")
					return errors.New("supervisor already gone")
				},
			}
		}
		openPostgresStartupLogWriter = func(got Layout) (io.Writer, func()) {
			writer, closeFn := postgresStartupLogWriter(got)
			return writer, func() {
				events = append(events, "log-close")
				closeFn()
			}
		}
		pingErr := errors.New("dial tcp 127.0.0.1:15439: connection refused")
		pingLocalPostgres = func(context.Context, string) error {
			return pingErr
		}
		var pgCtlBinary string
		var pgCtlArgs []string
		pgCtlRunner = func(binary string, args ...string) error {
			events = append(events, "pg-ctl-stop")
			pgCtlBinary = binary
			pgCtlArgs = append([]string(nil), args...)
			return nil
		}

		_, err := StartEmbeddedPostgres(context.Background(), layout)
		if !errors.Is(err, pingErr) {
			t.Fatalf("StartEmbeddedPostgres() error = %v, want %v", err, pingErr)
		}
		if want := []string{"runtime-close", "log-close", "pg-ctl-stop"}; !slices.Equal(events, want) {
			t.Fatalf("cleanup sequence = %#v, want %#v", events, want)
		}
		wantBinary := filepath.Join(binariesDir, "bin", "pg_ctl")
		if pgCtlBinary != wantBinary {
			t.Fatalf("pg_ctl binary = %q, want %q", pgCtlBinary, wantBinary)
		}
		wantArgs := []string{"-D", filepath.Join(layout.PostgresDir, "data"), "stop", "-m", "fast"}
		if !slices.Equal(pgCtlArgs, wantArgs) {
			t.Fatalf("pg_ctl args = %#v, want %#v", pgCtlArgs, wantArgs)
		}
	})

	t.Run("missing postmaster.pid closes runtime before log", func(t *testing.T) {
		root := t.TempDir()
		layout := Layout{
			WorkspaceID: "ws-pid-fail",
			PostgresDir: filepath.Join(root, "postgres"),
			CacheDir:    filepath.Join(root, "cache"),
			LogsDir:     filepath.Join(root, "logs"),
		}

		origNew := newEmbeddedPostgres
		origOpenLog := openPostgresStartupLogWriter
		origPing := pingLocalPostgres
		t.Cleanup(func() {
			newEmbeddedPostgres = origNew
			openPostgresStartupLogWriter = origOpenLog
			pingLocalPostgres = origPing
		})

		var events []string
		newEmbeddedPostgres = func(embeddedpostgres.Config) embeddedPostgresRuntime {
			return &stubEmbeddedPostgresRuntime{
				info: embeddedpostgres.InstanceInfo{
					Port: 15439,
				},
				closeFn: func() error {
					events = append(events, "runtime-close")
					return nil
				},
			}
		}
		openPostgresStartupLogWriter = func(got Layout) (io.Writer, func()) {
			writer, closeFn := postgresStartupLogWriter(got)
			return writer, func() {
				events = append(events, "log-close")
				closeFn()
			}
		}
		pingLocalPostgres = func(context.Context, string) error {
			return nil
		}

		_, err := StartEmbeddedPostgres(context.Background(), layout)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("StartEmbeddedPostgres() error = %v, want os.ErrNotExist for missing postmaster.pid", err)
		}
		if want := []string{"runtime-close", "log-close"}; !slices.Equal(events, want) {
			t.Fatalf("cleanup sequence = %#v, want %#v", events, want)
		}
	})
}
