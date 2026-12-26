// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	sqlite3 "github.com/ncruces/go-sqlite3"
	_ "github.com/ncruces/go-sqlite3/driver"
)

// Compile-time check that *Store satisfies Reader.
var _ Reader = (*Store)(nil)

type storeConfig struct {
	autoRebuild   bool
	busyTimeoutMS int
	identity      WorktreeIdentity
	worktreeRoot  string
	logger        *slog.Logger
}

// Option configures Store behavior on Open.
type Option func(*storeConfig)

// WithAutoRebuild controls whether Open rebuilds the cache DB cleanly when
// PRAGMA user_version does not match SchemaVersion. Defaults to true.
func WithAutoRebuild(enabled bool) Option {
	return func(cfg *storeConfig) {
		cfg.autoRebuild = enabled
	}
}

// WithWorktreeIdentity binds the store to a resolved WorktreeIdentity.
func WithWorktreeIdentity(id WorktreeIdentity) Option {
	return func(cfg *storeConfig) {
		cfg.identity = id
		if id.WorktreeRoot != "" {
			cfg.worktreeRoot = id.WorktreeRoot
		}
	}
}

// WithWorktreeRoot sets the default worktree root associated with the store.
func WithWorktreeRoot(root string) Option {
	return func(cfg *storeConfig) {
		cfg.worktreeRoot = root
	}
}

// WithLogger sets a structured logger for store telemetry.
func WithLogger(logger *slog.Logger) Option {
	return func(cfg *storeConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// WithBusyTimeoutMS overrides the DSN busy_timeout PRAGMA in milliseconds.
func WithBusyTimeoutMS(ms int) Option {
	return func(cfg *storeConfig) {
		if ms > 0 {
			cfg.busyTimeoutMS = ms
		}
	}
}

// Store is an embedded pure-Go SQLite code-graph store with separated writer
// and read-only reader connection pools.
type Store struct {
	dbPath        string
	busyTimeoutMS int
	writer        *sql.DB
	reader        *sql.DB
	logger        *slog.Logger

	mu           sync.RWMutex
	worktreeID   string
	commonDir    string
	worktreeRoot string

	indexRuns    atomic.Int64
	filesIndexed atomic.Int64
	filesSkipped atomic.Int64
	filesDeleted atomic.Int64
	busyRetries  atomic.Int64
	lastIndexMS  atomic.Int64
	goASTFiles   atomic.Int64
	lexicalFiles atomic.Int64
}

// Open opens or initializes a localgraph SQLite store at dbPath.
func Open(ctx context.Context, dbPath string, opts ...Option) (*Store, error) {
	trimmedPath := strings.TrimSpace(dbPath)
	if trimmedPath == "" {
		return nil, fmt.Errorf("open localgraph store: empty db path")
	}

	cfg := storeConfig{
		autoRebuild:   true,
		busyTimeoutMS: defaultBusyTimeoutMS,
		logger:        slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	absDBPath, err := filepath.Abs(trimmedPath)
	if err != nil {
		return nil, fmt.Errorf("resolve db path %q: %w", trimmedPath, err)
	}
	parentDir := filepath.Dir(absDBPath)

	if err := checkSupportedFilesystem(parentDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return nil, fmt.Errorf("create db parent directory %q: %w", parentDir, err)
	}

	writer, err := openAndPrepareWriter(ctx, absDBPath, cfg)
	if err != nil {
		return nil, err
	}

	reader, err := openReaderPool(ctx, absDBPath, cfg.busyTimeoutMS)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}

	s := &Store{
		dbPath:        absDBPath,
		busyTimeoutMS: cfg.busyTimeoutMS,
		writer:        writer,
		reader:        reader,
		logger:        cfg.logger,
		worktreeID:    cfg.identity.WorktreeID,
		commonDir:     cfg.identity.CommonDir,
		worktreeRoot:  cfg.worktreeRoot,
	}

	if err := s.hydrateWorktreeMetadata(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func openAndPrepareWriter(ctx context.Context, absDBPath string, cfg storeConfig) (*sql.DB, error) {
	writerDSN := buildSQLiteDSN(absDBPath, cfg.busyTimeoutMS, false)
	writer, err := openWriterHandle(ctx, writerDSN)
	if err != nil {
		return nil, err
	}

	userVersion, tableCount, err := inspectSchemaState(ctx, writer)
	if err != nil {
		_ = writer.Close()
		return nil, wrapOpenErr("inspect localgraph schema", err)
	}

	switch {
	case userVersion == 0 && tableCount == 0:
		if err := initializeSchema(ctx, writer); err != nil {
			_ = writer.Close()
			return nil, wrapOpenErr("initialize localgraph schema", err)
		}
	case userVersion == SchemaVersion && tableCount > 0:
		if err := initializeSchema(ctx, writer); err != nil {
			_ = writer.Close()
			return nil, wrapOpenErr("ensure localgraph schema", err)
		}
	default:
		_ = writer.Close()
		if !cfg.autoRebuild {
			return nil, fmt.Errorf(
				"%w: found user_version=%d (tables=%d), expected %d",
				ErrSchemaMismatch,
				userVersion,
				tableCount,
				SchemaVersion,
			)
		}
		cfg.logger.Warn(
			"rebuilding localgraph sqlite cache after schema version mismatch",
			"db_path", absDBPath,
			"found_user_version", userVersion,
			"expected_user_version", SchemaVersion,
		)
		if err := removeSQLiteFiles(absDBPath); err != nil {
			return nil, err
		}
		writer, err = openWriterHandle(ctx, writerDSN)
		if err != nil {
			return nil, err
		}
		if err := initializeSchema(ctx, writer); err != nil {
			_ = writer.Close()
			return nil, wrapOpenErr("reinitialize localgraph schema", err)
		}
	}

	return writer, nil
}

func openWriterHandle(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, wrapOpenErr("ping sqlite writer", err)
	}
	return db, nil
}

func openReaderPool(ctx context.Context, absDBPath string, busyTimeoutMS int) (*sql.DB, error) {
	readerDSN := buildSQLiteDSN(absDBPath, busyTimeoutMS, true)
	db, err := sql.Open("sqlite3", readerDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite reader: %w", err)
	}

	conns := max(2, min(8, runtime.GOMAXPROCS(0)))
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, wrapOpenErr("ping sqlite reader", err)
	}
	return db, nil
}

func removeSQLiteFiles(dbPath string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		target := dbPath + suffix
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove stale sqlite file %q: %w", target, err)
		}
	}
	return nil
}

func (s *Store) hydrateWorktreeMetadata(ctx context.Context) error {
	s.mu.RLock()
	hasID := s.worktreeID != ""
	hasRoot := s.worktreeRoot != ""
	s.mu.RUnlock()

	if hasID && hasRoot {
		return nil
	}

	var id, commonDir, root string
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT worktree_id, common_dir, worktree_root FROM worktrees ORDER BY indexed_at DESC LIMIT 1`,
	).Scan(&id, &commonDir, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return s.wrapDBErr("load worktree metadata", err)
	}

	s.mu.Lock()
	if s.worktreeID == "" {
		s.worktreeID = id
	}
	if s.commonDir == "" {
		s.commonDir = commonDir
	}
	if s.worktreeRoot == "" {
		s.worktreeRoot = root
	}
	s.mu.Unlock()
	return nil
}

// Close closes both the reader and writer SQLite connection pools.
func (s *Store) Close() error {
	var errs []error
	if s.reader != nil {
		if err := s.reader.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close reader pool: %w", err))
		}
	}
	if s.writer != nil {
		if err := s.writer.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close writer pool: %w", err))
		}
	}
	return errors.Join(errs...)
}

// WorktreeRoot returns the worktree root path bound to this store.
func (s *Store) WorktreeRoot() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.worktreeRoot
}

// WorktreeID returns the worktree ID bound to this store.
func (s *Store) WorktreeID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.worktreeID
}

// DBPath returns the absolute path to the SQLite database file.
func (s *Store) DBPath() string {
	return s.dbPath
}

// Metrics returns a snapshot of in-process operator telemetry counters.
func (s *Store) Metrics() StoreMetrics {
	return StoreMetrics{
		IndexRuns:    s.indexRuns.Load(),
		FilesIndexed: s.filesIndexed.Load(),
		FilesSkipped: s.filesSkipped.Load(),
		FilesDeleted: s.filesDeleted.Load(),
		BusyRetries:  s.busyRetries.Load(),
		LastIndexMS:  s.lastIndexMS.Load(),
		GoASTFiles:   s.goASTFiles.Load(),
		LexicalFiles: s.lexicalFiles.Load(),
	}
}

func (s *Store) setWorktreeIdentity(id WorktreeIdentity) {
	s.mu.Lock()
	s.worktreeID = id.WorktreeID
	s.commonDir = id.CommonDir
	s.worktreeRoot = id.WorktreeRoot
	s.mu.Unlock()
}

func (s *Store) wrapDBErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if isBusyOrLockedErr(err) {
		s.busyRetries.Add(1)
		return fmt.Errorf("%s: %w: %w", op, ErrStoreBusy, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func wrapOpenErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if isBusyOrLockedErr(err) {
		return fmt.Errorf("%s: %w: %w", op, ErrStoreBusy, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func isBusyOrLockedErr(err error) bool {
	if errors.Is(err, sqlite3.BUSY) || errors.Is(err, sqlite3.LOCKED) {
		return true
	}
	var sqlErr *sqlite3.Error
	if errors.As(err, &sqlErr) {
		code := sqlErr.Code()
		return code == sqlite3.BUSY || code == sqlite3.LOCKED
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked")
}
