// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// WriterSessionSQL marks a connection as derive-aware. Migration 109's
// content_entities triggers skip rows written by such a connection; every
// other connection that writes an infra-typed content row (a binary from
// before the read model, during a rolling upgrade, or manual SQL) marks the
// repository in infra_resource_entity_dirty_repos in the same statement.
// Only binaries whose content_entities writes keep the table in step (the
// ContentWriter's derive, generation retention's orphan delete) may run it;
// runtime.OpenPostgres does, through WriterConnectOption.
//
// A pooler that drops session state loses the setting. That fails safe for
// this binary: its writes are marked dirty, reads stay on the graph, and the
// reconcile repairs the repositories. A transaction-mode pooler can also
// hand this setting to another client's transaction, so an older binary
// sharing such a pooler could write unmarked; Eshu's deployment has no
// pooler, and one placed in front of the DSN must forward the setting.
const WriterSessionSQL = "SET eshu.infra_inventory_writer = '" + writerSessionValue + "'"

// writerSessionValue is the setting WriterSessionSQL stores and the fence
// triggers skip.
const writerSessionValue = "derive"

// ConnectHook is a per-connection step a binary runs after the session SQL of
// WriterConnectOption. A hook that returns an error fails the connection:
// WriterConnectOptionWithHooks closes the session itself, because the pgx
// stdlib connector returns an AfterConnect error without closing, and any
// session-scoped state the hook took (an advisory lock) must die with it.
type ConnectHook func(ctx context.Context, conn *pgx.Conn) error

// WriterConnectOption runs WriterSessionSQL on every new pool connection, then
// each extraSessionSQL statement in order. The extras carry other per-session
// writer settings a binary opts into, such as the bulk-load setting
// bootstrap-index adds for the hardcoded-secret side table (#7125).
func WriterConnectOption(extraSessionSQL ...string) stdlib.OptionOpenDB {
	return WriterConnectOptionWithHooks(nil, extraSessionSQL...)
}

// WriterConnectOptionWithHooks is WriterConnectOption that also runs each hook,
// in order, after the extra statements. bootstrap-index uses a hook for the
// secret-lines deferred-writer lock and birth fence (#8833), which need a
// parameter that only exists at run time and so cannot be a fixed statement.
// When any statement or hook fails it closes the connection before returning
// the error, because the pgx stdlib connector leaves it open.
func WriterConnectOptionWithHooks(hooks []ConnectHook, extraSessionSQL ...string) stdlib.OptionOpenDB {
	return stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
		err := prepareWriterConn(ctx, conn, hooks, extraSessionSQL)
		if err != nil {
			// Close on any failure: the driver would hand the error back and leave
			// the session open, still holding whatever a hook took.
			closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connCloseTimeout)
			defer cancel()
			_ = conn.Close(closeCtx)
		}
		return err
	})
}

// connCloseTimeout bounds the close of a connection a hook refused.
const connCloseTimeout = 2 * time.Second

// prepareWriterConn runs the writer session statements and then each hook.
func prepareWriterConn(ctx context.Context, conn *pgx.Conn, hooks []ConnectHook, extraSessionSQL []string) error {
	if _, err := conn.Exec(ctx, WriterSessionSQL); err != nil {
		return fmt.Errorf("mark connection as infra inventory writer: %w", err)
	}
	for _, statement := range extraSessionSQL {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("apply writer session setting %q: %w", statement, err)
		}
	}
	for _, hook := range hooks {
		if err := hook(ctx, conn); err != nil {
			return err
		}
	}
	return nil
}

// OpenWriterDB opens a database/sql pool over the pgx driver whose
// connections are marked derive-aware (WriterConnectOption), then run each
// extraSessionSQL statement. It does not connect; the first use or a ping does.
func OpenWriterDB(dsn string, extraSessionSQL ...string) (*sql.DB, error) {
	return OpenWriterDBWithHooks(dsn, nil, extraSessionSQL...)
}

// OpenWriterDBWithHooks is OpenWriterDB with connect hooks
// (WriterConnectOptionWithHooks).
func OpenWriterDBWithHooks(dsn string, hooks []ConnectHook, extraSessionSQL ...string) (*sql.DB, error) {
	return OpenWriterDBWithRoleAttestorHooks(dsn, nil, hooks, extraSessionSQL...)
}

// WriterConnectorWithRoleAttestorHooks builds a pgx driver.Connector that
// verifies each physical connection through attestor (when non-nil) before
// any derive-aware session statement or caller hook runs. A non-nil configure
// changes the parsed connection config before the connector copies it; the
// service runtimes add the dead-client startup parameters there. Callers that need
// to wrap the connector at the database/sql boundary (such as
// boundederr.NewConnector for serving pools) use this instead of
// OpenWriterDBWithRoleAttestorHooks.
func WriterConnectorWithRoleAttestorHooks(dsn string, configure func(*pgconn.Config), attestor pgconn.ValidateConnectFunc, hooks []ConnectHook, extraSessionSQL ...string) (driver.Connector, error) {
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse postgres dsn: %w", err)
	}
	if configure != nil {
		configure(&config.Config)
	}
	if attestor != nil {
		parsedValidator := config.ValidateConnect
		config.ValidateConnect = func(ctx context.Context, conn *pgconn.PgConn) error {
			if err := attestor(ctx, conn); err != nil {
				return err
			}
			if parsedValidator != nil {
				return parsedValidator(ctx, conn)
			}
			return nil
		}
	}
	return stdlib.GetConnector(*config, WriterConnectOptionWithHooks(hooks, extraSessionSQL...)), nil
}

// OpenWriterDBWithRoleAttestorHooks verifies each physical connection before
// any derive-aware session statement or caller hook runs. An attestor error
// keeps the rejected connection out of the database/sql pool.
func OpenWriterDBWithRoleAttestorHooks(dsn string, attestor pgconn.ValidateConnectFunc, hooks []ConnectHook, extraSessionSQL ...string) (*sql.DB, error) {
	connector, err := WriterConnectorWithRoleAttestorHooks(dsn, nil, attestor, hooks, extraSessionSQL...)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
}

// readModelReadySQL is the readers' gate: no repository waits for a fence
// repair.
const readModelReadySQL = `
SELECT NOT EXISTS (
    SELECT 1 FROM infra_resource_entity_dirty_repos
)`

// dirtyReposSQL lists the oldest fence marks first, up to $1.
const dirtyReposSQL = `
SELECT repo_id FROM infra_resource_entity_dirty_repos
ORDER BY marked_at, repo_id
LIMIT $1`

// clearDirtySQL drops a repository's fence mark inside the repair
// transaction, after the repository lock and before the re-derive. An
// unaware write whose statement is still open holds the mark's row lock
// (the trigger upserts it), so this DELETE waits for that write to commit
// and the re-derive that follows reads its rows. An unaware write that
// starts after this DELETE inserts a new mark that survives the repair.
const clearDirtySQL = `DELETE FROM infra_resource_entity_dirty_repos WHERE repo_id = $1`

// undefinedTableSQLState is Postgres' undefined_table error code.
const undefinedTableSQLState = "42P01"

// IsNotInstalled reports whether err means the read model tables do not exist
// yet (SQLSTATE 42P01): migration 109 has not been applied to this database.
func IsNotInstalled(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == undefinedTableSQLState
}

// ReadModelReady reports whether readers may trust the table: no repository is
// marked dirty by an unaware writer. A missing table (migration 109 not
// applied) reports false with no error.
func ReadModelReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	rows, err := queryer.QueryContext(ctx, readModelReadySQL)
	if err != nil {
		if IsNotInstalled(err) {
			return false, nil
		}
		return false, fmt.Errorf("check infra inventory read model readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ready bool
	if rows.Next() {
		if err := rows.Scan(&ready); err != nil {
			return false, fmt.Errorf("scan infra inventory read model readiness: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check infra inventory read model readiness: %w", err)
	}
	return ready, nil
}

func dirtyRepositories(ctx context.Context, queryer db.Queryer, limit int) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, dirtyReposSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("list infra inventory dirty repositories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var repos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return nil, fmt.Errorf("scan infra inventory dirty repository: %w", err)
		}
		repos = append(repos, repo)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list infra inventory dirty repositories: %w", err)
	}
	return repos, nil
}

// repairDirty re-derives a fence-marked repository in one transaction: lock,
// clear the mark, delete, insert. The mark proves an unaware writer changed
// content without deriving, so the repair needs no second check. Every
// reducer replica lists the same marks; the replica whose DELETE finds the
// mark already gone (another replica discharged it under the lock) rolls back
// and reports skipped, so each mark is re-derived and counted once.
func repairDirty(ctx context.Context, database db.ExecQueryer, repoID string) (result RepoReconcile, skipped bool) {
	start := time.Now()
	result = RepoReconcile{RepoID: repoID, Outcome: ReconcileFenced}
	defer func() { result.Duration = time.Since(start) }()
	stats, cleared, err := repairDirtyTx(ctx, database, repoID)
	if err != nil {
		result.Outcome = ReconcileError
		result.Err = fmt.Errorf("infra inventory fence repair repo %q: %w", repoID, err)
		return result, false
	}
	if !cleared {
		return result, true
	}
	result.Repair = stats
	return result, false
}

func repairDirtyTx(ctx context.Context, database db.ExecQueryer, repoID string) (stats Stats, cleared bool, err error) {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return Stats{}, false, errors.New("database must support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return Stats{}, false, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, repoLockSQL, repoID); err != nil {
		return Stats{}, false, fmt.Errorf("lock repo: %w", err)
	}
	clearedResult, err := tx.ExecContext(ctx, clearDirtySQL, repoID)
	if err != nil {
		return Stats{}, false, fmt.Errorf("clear dirty mark: %w", err)
	}
	markRows, err := clearedResult.RowsAffected()
	if err != nil {
		return Stats{}, false, fmt.Errorf("clear dirty mark: rows affected: %w", err)
	}
	if markRows == 0 {
		// Another replica discharged the mark first.
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			return Stats{}, false, fmt.Errorf("rollback skipped repair: %w", rollbackErr)
		}
		return Stats{}, false, nil
	}
	deleted, err := tx.ExecContext(ctx, mirrorRepoDeleteSQL, repoID)
	if err != nil {
		return Stats{}, false, fmt.Errorf("delete: %w", err)
	}
	inserted, err := tx.ExecContext(ctx, mirrorRepoInsertSQL, repoID, array.StringArray(Labels), "", "")
	if err != nil {
		return Stats{}, false, fmt.Errorf("insert: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return Stats{}, false, fmt.Errorf("commit: %w", err)
	}
	stats.Deleted, _ = deleted.RowsAffected()
	stats.Inserted, _ = inserted.RowsAffected()
	return stats, true, nil
}
