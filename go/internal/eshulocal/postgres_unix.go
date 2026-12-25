// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	localPostgresHost            = "127.0.0.1"
	localPostgresUser            = "eshu"
	localPostgresPassword        = "change-me"
	localPostgresDatabase        = "postgres"
	localQueryProfileName        = "local_lightweight"
	embeddedPostgresMajorVersion = 18
)

var (
	newEmbeddedPostgres = func(config embeddedpostgres.Config) embeddedPostgresRuntime {
		return embeddedpostgres.NewDatabase(config)
	}
	postmasterLockPostgresReady  = postgresReadyFromPostmasterLock
	openPostgresStartupLogWriter = postgresStartupLogWriter
	pingLocalPostgres            = pingLocalPostgresDB
)

// embeddedPostgresRuntime abstracts the upstream v2 lifecycle so unit tests
// can inject fakes. Info exposes the runtime-chosen port and binary directory;
// Close tears down v2's supervisor, workdir, and data-directory lock.
type embeddedPostgresRuntime interface {
	Start() error
	Stop() error
	Info() embeddedpostgres.InstanceInfo
	Close() error
}

// ManagedPostgres captures the embedded Postgres runtime owned by one workspace.
type ManagedPostgres struct {
	DSN        string
	Port       int
	DataDir    string
	SocketDir  string
	SocketPath string
	PID        int
	CtlPath    string
	// logCloser releases LogsDir/postgres.log. It runs only after
	// runtime.Close finishes, because v2 writes its redacted 32 KiB tail to
	// the configured logger at Close time; closing earlier makes Close fail
	// with a joined "file already closed" error.
	logCloser func()
	runtime   embeddedPostgresRuntime
}

// Close stops the embedded Postgres runtime.
func (m *ManagedPostgres) Close() error {
	if m == nil {
		return nil
	}
	if m.runtime != nil {
		err := m.runtime.Close()
		if m.logCloser != nil {
			m.logCloser()
			m.logCloser = nil
		}
		if err == nil {
			return nil
		}
		if strings.TrimSpace(m.CtlPath) == "" || strings.TrimSpace(m.DataDir) == "" {
			return err
		}
		if pgErr := pgCtlRunner(m.CtlPath, "-D", m.DataDir, "stop", "-m", "fast"); pgErr != nil {
			return errors.Join(err, fmt.Errorf("stop embedded postgres with pg_ctl: %w", pgErr))
		}
		return nil
	}
	if strings.TrimSpace(m.CtlPath) != "" && strings.TrimSpace(m.DataDir) != "" {
		if err := pgCtlRunner(m.CtlPath, "-D", m.DataDir, "stop", "-m", "fast"); err != nil {
			return fmt.Errorf("stop embedded postgres with pg_ctl: %w", err)
		}
	}
	if m.logCloser != nil {
		m.logCloser()
		m.logCloser = nil
	}
	return nil
}

// StartEmbeddedPostgres boots the per-workspace embedded Postgres instance.
func StartEmbeddedPostgres(ctx context.Context, layout Layout) (*ManagedPostgres, error) {
	if err := os.MkdirAll(layout.PostgresDir, 0o700); err != nil {
		return nil, fmt.Errorf("create postgres data root: %w", err)
	}
	if err := os.MkdirAll(layout.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("create postgres cache root: %w", err)
	}

	dataDir := filepath.Join(layout.PostgresDir, "data")
	// WorkDir is a parent: v2 creates one uniquely named child per start and
	// removes it on Close. Crash residue under runtime/ is accepted (0600).
	runtimeDir := filepath.Join(layout.PostgresDir, "runtime")
	cacheDir := filepath.Join(layout.CacheDir, "embedded-postgres")
	if err := stopOrphanedPostgresFromLockFile(dataDir); err != nil {
		return nil, err
	}
	if err := validateEmbeddedPostgresDataVersion(dataDir); err != nil {
		return nil, err
	}

	postgresLog, closePostgresLog := openPostgresStartupLogWriter(layout)
	// Do not defer closePostgresLog here: v2 defers its log tail to Close, so
	// the file must stay open until the runtime is torn down. Every return
	// below closes the runtime first and the log second; the success path
	// hands the closer to ManagedPostgres for the same order.
	runtime := newEmbeddedPostgres(embeddedPostgresConfig(dataDir, runtimeDir, cacheDir, postgresLog))
	if err := runtime.Start(); err != nil {
		_ = runtime.Close()
		if closePostgresLog != nil {
			closePostgresLog()
		}
		return nil, fmt.Errorf("start embedded postgres: %w", err)
	}
	// Port(0) leaves allocation to v2, which retries bind conflicts natively;
	// the allocated port is only known after Start.
	info := runtime.Info()
	ctlPath := ""
	if strings.TrimSpace(info.BinariesDir) != "" {
		ctlPath = filepath.Join(info.BinariesDir, "bin", "pg_ctl")
	}
	managed := &ManagedPostgres{
		DataDir: dataDir,
		// SocketDir stays as a legacy record field but is always empty:
		// upstream v2 pins loopback TCP ("-h 127.0.0.1", see
		// embedded_postgres.go) and rejects unix_socket_directories, so no
		// socket directory is configured or created.
		SocketDir: "",
		CtlPath:   ctlPath,
		logCloser: closePostgresLog,
		runtime:   runtime,
	}

	port := int(info.Port)
	if port <= 0 {
		_ = managed.Close()
		return nil, fmt.Errorf("start embedded postgres: runtime reported invalid port %d", port)
	}

	dsn := PostgresDSN(localPostgresHost, port)
	if err := pingLocalPostgres(ctx, dsn); err != nil {
		_ = managed.Close()
		return nil, err
	}

	pid, err := readPostmasterPID(dataDir)
	if err != nil {
		_ = managed.Close()
		return nil, err
	}

	managed.DSN = dsn
	managed.Port = port
	// Health probes dial this endpoint; see SocketHealthy for the tcp://
	// versus Unix-socket contract.
	managed.SocketPath = fmt.Sprintf("tcp://%s:%d", localPostgresHost, port)
	managed.PID = pid
	return managed, nil
}

func pingLocalPostgresDB(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open local postgres connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("ping local postgres: %w", err)
	}
	return nil
}

func validateEmbeddedPostgresDataVersion(dataDir string) error {
	pgVersionPath := filepath.Join(dataDir, "PG_VERSION")
	content, err := os.ReadFile(pgVersionPath) // #nosec G304 -- path is program-constructed from the embedded-postgres data directory
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read embedded postgres PG_VERSION in %q: %w", dataDir, err)
	}
	raw := strings.TrimSpace(string(content))
	major, err := strconv.Atoi(raw)
	if err != nil || major <= 0 {
		return fmt.Errorf(
			"%w: %q has invalid PG_VERSION %q (expected PostgreSQL %d); remove the disposable local Postgres data directory and restart Eshu: rm -rf %q",
			ErrIncompatiblePostgresVersion,
			pgVersionPath,
			raw,
			embeddedPostgresMajorVersion,
			dataDir,
		)
	}
	if major != embeddedPostgresMajorVersion {
		return fmt.Errorf(
			"%w: data directory %q was initialized with PostgreSQL %d, but this Eshu version requires PostgreSQL %d; remove the disposable local Postgres data directory and restart Eshu: rm -rf %q",
			ErrIncompatiblePostgresVersion,
			dataDir,
			major,
			embeddedPostgresMajorVersion,
			dataDir,
		)
	}
	return nil
}

func embeddedPostgresConfig(
	dataDir string,
	workParentDir string,
	cacheDir string,
	logs io.Writer,
) embeddedpostgres.Config {
	if logs == nil {
		logs = io.Discard
	}
	return embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V18).
		Username(localPostgresUser).
		Password(localPostgresPassword).
		Database(localPostgresDatabase).
		// Fixed locale for fresh clusters; existing clusters are reused as-is
		// once PG_VERSION exists (v2 refuses version mismatches).
		Locale("C").
		Encoding("UTF8").
		// Port(0) is required: v2 retries bind conflicts natively (5 attempts)
		// only for automatically allocated ports.
		Port(0).
		// First-run Postgres bundle and supervisor downloads happen inside
		// the start context, so the timeout must cover them (v2 default).
		StartTimeout(2 * time.Minute).
		StopTimeout(10 * time.Second).
		Storage(embeddedpostgres.Storage{
			CacheDir: cacheDir,
			WorkDir:  workParentDir,
			DataDir:  dataDir,
		}).
		Logger(logs).
		// Only max_connections: v2 validateConfig rejects listen_addresses,
		// unix_socket_directories, and port/host lifecycle keys.
		StartParameters(map[string]string{
			"max_connections": strconv.Itoa(ResolveLocalPostgresMaxConnections(os.Getenv)),
		})
}

func postgresStartupLogWriter(layout Layout) (io.Writer, func()) {
	if strings.TrimSpace(layout.LogsDir) == "" {
		return io.Discard, nil
	}
	if err := os.MkdirAll(layout.LogsDir, 0o700); err != nil {
		return io.Discard, nil
	}
	logPath := filepath.Join(layout.LogsDir, "postgres.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- path is program-constructed under operator-controlled layout.LogsDir
	if err != nil {
		return io.Discard, nil
	}
	return logFile, func() { _ = logFile.Close() }
}

// PostgresDSN returns the loopback TCP connection string for the local workspace database.
func PostgresDSN(host string, port int) string {
	return fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		host,
		port,
		localPostgresUser,
		localPostgresPassword,
		localPostgresDatabase,
	)
}

// LocalQueryProfile returns the query-profile name used for local lightweight mode.
func LocalQueryProfile() string {
	return localQueryProfileName
}

// postgresSocketPath builds the legacy Unix-socket rendezvous path. It is kept
// for pre-migration owner records and postmaster.pid files whose socket
// directory line is set; new instances record tcp:// endpoints instead.
func postgresSocketPath(socketDir string, port int) string {
	return filepath.Join(socketDir, fmt.Sprintf(".s.PGSQL.%d", port))
}

func readPostmasterPID(dataDir string) (int, error) {
	content, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid")) // #nosec G304 -- path is program-constructed from the embedded-postgres data directory
	if err != nil {
		return 0, fmt.Errorf("read embedded postgres pid: %w", err)
	}
	lines := strings.Split(string(content), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return 0, fmt.Errorf("read embedded postgres pid: empty pid file")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return 0, fmt.Errorf("read embedded postgres pid: %w", err)
	}
	return pid, nil
}

// stopOrphanedPostgresFromLockFile reclaims a live Postgres left behind after
// owner metadata was removed but the workspace owner lock became available.
func stopOrphanedPostgresFromLockFile(dataDir string) error {
	lock, err := readPostmasterLockFile(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if lock.pid <= 0 || lock.port <= 0 || lock.socketPath == "" {
		return nil
	}
	if !ProcessAlive(lock.pid) || !SocketHealthy(lock.socketPath) {
		return nil
	}
	if !postmasterLockPostgresReady(lock) {
		return nil
	}
	if err := StopEmbeddedPostgres(dataDir); err != nil {
		return fmt.Errorf("stop orphaned embedded postgres: %w", err)
	}
	if SocketHealthy(lock.socketPath) {
		return fmt.Errorf("%w: pid=%d socket=%q data_dir=%q", ErrEmbeddedPostgresActive, lock.pid, lock.socketPath, dataDir)
	}
	return nil
}

type postmasterLockFile struct {
	pid        int
	port       int
	socketPath string
}

func readPostmasterLockFile(dataDir string) (postmasterLockFile, error) {
	content, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid")) // #nosec G304 -- path is program-constructed from the embedded-postgres data directory
	if err != nil {
		return postmasterLockFile{}, err
	}
	lines := strings.Split(string(content), "\n")
	if len(lines) < 5 {
		return postmasterLockFile{}, nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		return postmasterLockFile{}, nil
	}
	port, err := strconv.Atoi(strings.TrimSpace(lines[3]))
	if err != nil || port <= 0 {
		return postmasterLockFile{pid: pid}, nil
	}
	socketDir := strings.TrimSpace(lines[4])
	if socketDir == "" {
		// Upstream v2 pins loopback TCP with an empty socket directory line,
		// so an empty fifth line with a valid port is a live TCP endpoint,
		// not a missing one.
		return postmasterLockFile{
			pid:        pid,
			port:       port,
			socketPath: fmt.Sprintf("tcp://%s:%d", localPostgresHost, port),
		}, nil
	}
	return postmasterLockFile{
		pid:        pid,
		port:       port,
		socketPath: postgresSocketPath(socketDir, port),
	}, nil
}

func postgresReadyFromPostmasterLock(lock postmasterLockFile) bool {
	if lock.port <= 0 {
		return false
	}
	db, err := sql.Open("pgx", PostgresDSN(localPostgresHost, lock.port))
	if err != nil {
		return false
	}
	defer func() {
		_ = db.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), localProbeTimeout)
	defer cancel()
	return db.PingContext(ctx) == nil
}
