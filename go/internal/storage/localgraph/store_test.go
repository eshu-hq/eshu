// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
)

func WithWorktreeRoot(root string) Option {
	return func(cfg *storeConfig) {
		cfg.worktreeRoot = root
	}
}

func WithBusyTimeoutMS(ms int) Option {
	return func(cfg *storeConfig) {
		if ms > 0 {
			cfg.busyTimeoutMS = ms
		}
	}
}

func TestOpenVerifiesWALAndPRAGMAs(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nested", "graph.sqlite")

	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("Close() failed: %v", closeErr)
		}
	}()

	var journalMode string
	if err := store.writer.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}

	var synchronous int
	if err := store.writer.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatalf("query synchronous: %v", err)
	}
	if synchronous != 1 {
		t.Fatalf("expected synchronous=1 (NORMAL), got %d", synchronous)
	}

	var foreignKeys int
	if err := store.writer.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", foreignKeys)
	}

	var busyTimeout int
	if err := store.writer.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("query busy_timeout: %v", err)
	}
	if busyTimeout != defaultBusyTimeoutMS {
		t.Fatalf("expected busy_timeout=%d, got %d", defaultBusyTimeoutMS, busyTimeout)
	}

	var tempStore int
	if err := store.writer.QueryRowContext(ctx, `PRAGMA temp_store`).Scan(&tempStore); err != nil {
		t.Fatalf("query temp_store: %v", err)
	}
	if tempStore != 2 {
		t.Fatalf("expected temp_store=2 (MEMORY), got %d", tempStore)
	}

	var userVersion int
	if err := store.writer.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatalf("query user_version: %v", err)
	}
	if userVersion != SchemaVersion {
		t.Fatalf("expected user_version=%d, got %d", SchemaVersion, userVersion)
	}

	// Reader pool must be read-only (mode=ro).
	if _, err := store.reader.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('ro_test', 'fail')`); err == nil {
		t.Fatal("expected write on reader pool to fail under mode=ro")
	}
}

func TestOpenSchemaVersionMismatchFailClosedAndAutoRebuild(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "graph.sqlite")

	// Seed a DB with an incompatible user_version.
	rawDB, err := sql.Open("sqlite3", buildSQLiteDSN(dbPath, 1000, false))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	if _, err := rawDB.ExecContext(ctx, `CREATE TABLE legacy (id INTEGER PRIMARY KEY); PRAGMA user_version = 99;`); err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close raw sqlite: %v", err)
	}

	// AutoRebuild=false must fail closed with ErrSchemaMismatch.
	if _, err := Open(ctx, dbPath, WithAutoRebuild(false)); !errors.Is(err, ErrSchemaMismatch) {
		t.Fatalf("expected ErrSchemaMismatch when auto-rebuild disabled, got %v", err)
	}

	// Default (AutoRebuild=true) must cleanly rebuild to SchemaVersion.
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open() with auto-rebuild failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	var userVersion int
	if err := store.reader.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatalf("read user_version after rebuild: %v", err)
	}
	if userVersion != SchemaVersion {
		t.Fatalf("expected user_version=%d after rebuild, got %d", SchemaVersion, userVersion)
	}

	var legacyCount int
	if err := store.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'legacy'`).Scan(&legacyCount); err != nil {
		t.Fatalf("check legacy table removed: %v", err)
	}
	if legacyCount != 0 {
		t.Fatalf("expected legacy table to be removed on rebuild, found %d", legacyCount)
	}
}

func TestResolveWorktreeIdentityLinkedGitWorktrees(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	eshuHome := t.TempDir()
	t.Setenv("ESHU_HOME", eshuHome)

	baseDir := t.TempDir()
	mainWT := filepath.Join(baseDir, "repo-main")
	linkedWT := filepath.Join(baseDir, "repo-linked")

	if err := os.MkdirAll(mainWT, 0o755); err != nil {
		t.Fatalf("mkdir mainWT: %v", err)
	}
	runGitTestCmd(t, mainWT, "init", "-b", "main")
	runGitTestCmd(t, mainWT, "config", "user.email", "test@eshu.local")
	runGitTestCmd(t, mainWT, "config", "user.name", "Eshu Test")

	writeTestFile(t, mainWT, "main.go", "package main\nfunc main() {}\n")
	runGitTestCmd(t, mainWT, "add", "main.go")
	runGitTestCmd(t, mainWT, "commit", "-m", "init")
	runGitTestCmd(t, mainWT, "worktree", "add", "-b", "feature", linkedWT)

	idMain, err := ResolveWorktreeIdentity(mainWT)
	if err != nil {
		t.Fatalf("ResolveWorktreeIdentity(mainWT): %v", err)
	}
	idLinked, err := ResolveWorktreeIdentity(linkedWT)
	if err != nil {
		t.Fatalf("ResolveWorktreeIdentity(linkedWT): %v", err)
	}

	if idMain.CommonDirID != idLinked.CommonDirID {
		t.Fatalf("linked worktrees must share CommonDirID: main=%q linked=%q", idMain.CommonDirID, idLinked.CommonDirID)
	}
	if idMain.WorktreeID == idLinked.WorktreeID {
		t.Fatalf("linked worktrees must have distinct WorktreeID: both=%q", idMain.WorktreeID)
	}
	if idMain.DBPath == idLinked.DBPath {
		t.Fatalf("linked worktrees must have distinct DBPath: both=%q", idMain.DBPath)
	}
	if len(idMain.CommonDirID) != 40 || len(idMain.WorktreeID) != 40 {
		t.Fatalf("expected 40-char hex IDs, got common=%d worktree=%d", len(idMain.CommonDirID), len(idMain.WorktreeID))
	}

	expectedPrefix := filepath.Join(eshuHome, "local", "codegraph")
	if !strings.HasPrefix(idMain.DBPath, expectedPrefix) || !strings.HasPrefix(idLinked.DBPath, expectedPrefix) {
		t.Fatalf("DB paths must live under %q: main=%q linked=%q", expectedPrefix, idMain.DBPath, idLinked.DBPath)
	}
	if strings.HasPrefix(idMain.DBPath, idMain.WorktreeRoot) || strings.HasPrefix(idLinked.DBPath, idLinked.WorktreeRoot) {
		t.Fatalf("DB paths must NEVER live inside worktrees: main=%q linked=%q", idMain.DBPath, idLinked.DBPath)
	}

	// Non-git directory falls back cleanly without error.
	nonGitDir := t.TempDir()
	idNonGit, err := ResolveWorktreeIdentity(nonGitDir)
	if err != nil {
		t.Fatalf("ResolveWorktreeIdentity(nonGitDir): %v", err)
	}
	if idNonGit.CommonDir != idNonGit.WorktreeRoot {
		t.Fatalf("expected non-git CommonDir == WorktreeRoot, got %q vs %q", idNonGit.CommonDir, idNonGit.WorktreeRoot)
	}
}

func TestOpenRefusesNetworkFilesystems(t *testing.T) {
	ctx := context.Background()
	unsupported := []string{"nfs", "smbfs", "cifs", "afpfs", "sshfs", "fuse.sshfs", "9p", "webdav"}

	orig := detectFilesystemType
	t.Cleanup(func() { detectFilesystemType = orig })

	for _, fsType := range unsupported {
		t.Run(fsType, func(t *testing.T) {
			detectFilesystemType = func(string) (string, error) {
				return fsType, nil
			}
			dbPath := filepath.Join(t.TempDir(), "should-not-create", "graph.sqlite")
			_, err := Open(ctx, dbPath)
			if !errors.Is(err, ErrUnsupportedFilesystem) {
				t.Fatalf("expected ErrUnsupportedFilesystem for %q, got %v", fsType, err)
			}
			if _, statErr := os.Stat(dbPath); !os.IsNotExist(statErr) {
				t.Fatalf("DB file must not be created on refused filesystem %q", fsType)
			}
		})
	}
}

func TestStoreBusyErrorWrappingAndMetric(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "busy.sqlite")
	worktreeDir := t.TempDir()
	writeTestFile(t, worktreeDir, "a.go", "package a\nfunc A() {}\n")

	store, err := Open(ctx, dbPath, WithBusyTimeoutMS(40))
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	// Hold an EXCLUSIVE write lock from a second connection.
	locker, err := sql.Open("sqlite3", buildSQLiteDSN(dbPath, 50, false))
	if err != nil {
		t.Fatalf("open locker connection: %v", err)
	}
	defer func() { _ = locker.Close() }()

	conn, err := locker.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire locker conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
		t.Fatalf("BEGIN EXCLUSIVE: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
	}()

	_, idxErr := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: worktreeDir})
	if !errors.Is(idxErr, ErrStoreBusy) {
		t.Fatalf("expected ErrStoreBusy while writer lock held, got %v", idxErr)
	}
	if got := testStoreMetrics(store).BusyRetries; got < 1 {
		t.Fatalf("expected BusyRetries metric >= 1, got %d", got)
	}
}

func TestConcurrentReadersAndIncrementalWriter(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "a.go", "package a\nfunc Alpha() { Beta() }\nfunc Beta() {}\n")

	store, err := Open(ctx, filepath.Join(t.TempDir(), "concurrent.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("initial index: %v", err)
	}

	errCh := make(chan error, 8)
	for i := 0; i < 4; i++ {
		go func() {
			for j := 0; j < 20; j++ {
				if _, err := testFindSymbols(ctx, store, "Alpha", ""); err != nil {
					errCh <- err
					return
				}
				if _, _, _, err := testGraphCounts(ctx, store); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
	}

	for j := 0; j < 5; j++ {
		writeTestFile(t, repoDir, "a.go", "package a\n// edit\nfunc Alpha() { Beta() }\nfunc Beta() {}\n")
		if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
			t.Fatalf("concurrent IndexWorktree: %v", err)
		}
	}

	for i := 0; i < 4; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent reader error: %v", err)
		}
	}
}

func runGitTestCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = cleanGitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeTestFile(t *testing.T, root, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(root, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(fullPath), err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write %q: %v", fullPath, err)
	}
}

func TestWorktreeCleanMetaFlagDuringIndexWorktree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	repoDir := t.TempDir()
	runGitTestCmd(t, repoDir, "init")
	runGitTestCmd(t, repoDir, "config", "user.email", "test@eshu.local")
	runGitTestCmd(t, repoDir, "config", "user.name", "Eshu Test")

	writeTestFile(t, repoDir, "pkg/a.go", "package pkg\nfunc Original() {}\n")
	runGitTestCmd(t, repoDir, "add", ".")
	runGitTestCmd(t, repoDir, "commit", "-m", "init")

	dbPath := filepath.Join(t.TempDir(), "freshness.sqlite")
	store, err := Open(ctx, dbPath, WithWorktreeRoot(repoDir))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 1. Clean repo + untracked file inside pruned dir (vendor/) -> worktree_clean=1.
	writeTestFile(t, repoDir, "vendor/dep/dep.go", "package dep\nfunc Dep() {}\n")
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("clean IndexWorktree: %v", err)
	}
	wid := testWorktreeID(store)
	cleanVal, ok, err := testMetaValue(ctx, store, worktreeCleanMetaKey(wid))
	if err != nil || !ok || cleanVal != "1" {
		t.Fatalf("clean tree with vendor file: meta=%q ok=%v err=%v, want \"1\"", cleanVal, ok, err)
	}

	// 2. Rename tracked source file to non-source file -> worktree_clean=0.
	runGitTestCmd(t, repoDir, "mv", "pkg/a.go", "pkg/a.txt")
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("renamed IndexWorktree: %v", err)
	}
	cleanVal, ok, err = testMetaValue(ctx, store, worktreeCleanMetaKey(wid))
	if err != nil || !ok || cleanVal != "0" {
		t.Fatalf("renamed tree: meta=%q ok=%v err=%v, want \"0\"", cleanVal, ok, err)
	}
	runGitTestCmd(t, repoDir, "reset", "--hard", "HEAD")

	// 3. Dirty uncommitted source edit -> worktree_clean=0.
	writeTestFile(t, repoDir, "pkg/a.go", "package pkg\nfunc DirtyEdit() {}\n")
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("dirty IndexWorktree: %v", err)
	}
	cleanVal, ok, err = testMetaValue(ctx, store, worktreeCleanMetaKey(wid))
	if err != nil || !ok || cleanVal != "0" {
		t.Fatalf("dirty tree: meta=%q ok=%v err=%v, want \"0\"", cleanVal, ok, err)
	}

	// 4. Revert to clean HEAD -> worktree_clean=1 again.
	runGitTestCmd(t, repoDir, "checkout", "--", "pkg/a.go")
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("reverted IndexWorktree: %v", err)
	}
	cleanVal, ok, err = testMetaValue(ctx, store, worktreeCleanMetaKey(wid))
	if err != nil || !ok || cleanVal != "1" {
		t.Fatalf("reverted clean tree: meta=%q ok=%v err=%v, want \"1\"", cleanVal, ok, err)
	}
}

func TestIndexWorktreeDoesNotHoldWriteLockDuringParsing(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
		writeTestFile(t, repoDir, name, "package demo\nfunc F_"+strings.TrimSuffix(name, ".go")+"() {}\n")
	}

	dbPath := filepath.Join(t.TempDir(), "parse-outside-tx.sqlite")
	store, err := Open(ctx, dbPath, WithWorktreeRoot(repoDir), WithBusyTimeoutMS(50))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Second writer connection with a very short busy timeout. If IndexWorktree
	// held a SQLite write lock across file reading/parsing, this BEGIN IMMEDIATE
	// inside the parse hook would immediately fail with SQLITE_BUSY / deadlock.
	probeDB, err := sql.Open("sqlite3", buildSQLiteDSN(dbPath, 50, false))
	if err != nil {
		t.Fatalf("open probe writer: %v", err)
	}
	t.Cleanup(func() { _ = probeDB.Close() })

	var probeErr error
	var probeRuns int
	probeEveryFile := func(relPath string) {
		probeRuns++
		tx, err := probeDB.BeginTx(ctx, nil)
		if err != nil {
			probeErr = err
			return
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO meta(key, value) VALUES ('parse_lock_probe', ?)`, relPath); err != nil {
			_ = tx.Rollback()
			probeErr = err
			return
		}
		if err := tx.Commit(); err != nil {
			probeErr = err
		}
	}

	origHook := testBeforeParseFileHook
	origBatchSize := parseBatchSize
	t.Cleanup(func() {
		testBeforeParseFileHook = origHook
		parseBatchSize = origBatchSize
	})

	// 1. Single-batch path (<= parseBatchSize): parsing must not hold write lock.
	testBeforeParseFileHook = probeEveryFile
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Workers: 1}); err != nil {
		t.Fatalf("single-batch IndexWorktree: %v", err)
	}
	if probeRuns != 5 || probeErr != nil {
		t.Fatalf("single-batch parse lock probe failed (runs=%d, err=%v): write lock held during parsing", probeRuns, probeErr)
	}

	// 2. Multi-batch path (> parseBatchSize): parsing every batch (1, 2, 3) must not hold write lock.
	parseBatchSize = 2
	probeRuns = 0
	probeErr = nil
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Full: true, Workers: 1}); err != nil {
		t.Fatalf("multi-batch IndexWorktree: %v", err)
	}
	if probeRuns != 5 || probeErr != nil {
		t.Fatalf("multi-batch parse lock probe failed (runs=%d, err=%v): write lock held during parsing", probeRuns, probeErr)
	}
}
