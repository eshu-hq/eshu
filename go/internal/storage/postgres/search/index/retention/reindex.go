// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ConnOpener acquires a dedicated session connection from the underlying pool
// for session-scoped advisory locks and non-transactional REINDEX CONCURRENTLY.
type ConnOpener interface {
	Conn(context.Context) (*sql.Conn, error)
}

// ReindexOutcome classifies one automated per-leaf PK reindex attempt.
type ReindexOutcome string

const (
	// ReindexOutcomeReindexed indicates REINDEX INDEX CONCURRENTLY succeeded.
	ReindexOutcomeReindexed ReindexOutcome = "reindexed"
	// ReindexOutcomeSkippedLockHeld indicates pg_locks showed a conflicting
	// ShareUpdateExclusiveLock (or stronger) on the target leaf or PK.
	ReindexOutcomeSkippedLockHeld ReindexOutcome = "skipped_lock_held"
	// ReindexOutcomeSkippedAdvisoryBusy indicates another session already holds
	// the per-leaf reindex advisory lock.
	ReindexOutcomeSkippedAdvisoryBusy ReindexOutcome = "skipped_advisory_busy"
	// ReindexOutcomeSkippedStaleStats indicates EstimatedRows <= 0 while the
	// O(1) probe observed live rows in the leaf (stale/reset stats).
	ReindexOutcomeSkippedStaleStats ReindexOutcome = "skipped_stale_stats"
	// ReindexOutcomeFailed indicates REINDEX INDEX CONCURRENTLY errored or timed out.
	ReindexOutcomeFailed ReindexOutcome = "failed"
)

// ReindexRequest configures one bounded per-leaf primary-key reindex run.
type ReindexRequest struct {
	Leaf          string
	EstimatedRows int64
	Timeout       time.Duration
}

// ReindexReport summarizes the outcome and PK size change of one reindex run.
type ReindexReport struct {
	Leaf             string
	Partition        string
	IndexBytesBefore int64
	IndexBytesAfter  int64
	BytesReclaimed   int64
	Duration         time.Duration
	Outcome          ReindexOutcome
	CleanupErr       error
}

type catalogIdent struct {
	schema string
	name   string
}

type reindexSession interface {
	db.Queryer
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Taint()
	Close() error
}

type sqlConnSession struct{ conn *sql.Conn }

func (s sqlConnSession) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return s.conn.QueryContext(ctx, query, args...)
}

func (s sqlConnSession) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.conn.ExecContext(ctx, query, args...)
}

func (s sqlConnSession) Taint() {
	_ = s.conn.Raw(func(any) error { return driver.ErrBadConn })
}

func (s sqlConnSession) Close() error {
	return s.conn.Close()
}

// ReindexPartition runs an online bounded REINDEX INDEX CONCURRENTLY on the
// target eshu_search_index_terms leaf's primary key using a dedicated *sql.Conn
// with lock_timeout = '0' and a session advisory lock under LockClass 7427.
func ReindexPartition(ctx context.Context, opener ConnOpener, req ReindexRequest) (ReindexReport, error) {
	if opener == nil {
		return ReindexReport{}, errors.New("search index partition reindex: connection opener is required")
	}
	return reindexPartitionWithOpener(ctx, func(openCtx context.Context) (reindexSession, error) {
		conn, err := opener.Conn(openCtx)
		if err != nil {
			return nil, err
		}
		return sqlConnSession{conn: conn}, nil
	}, req)
}

func reindexPartitionWithOpener(
	ctx context.Context,
	openSession func(context.Context) (reindexSession, error),
	req ReindexRequest,
) (ReindexReport, error) {
	if !reindexLeafPattern.MatchString(req.Leaf) {
		return ReindexReport{}, fmt.Errorf("search index partition reindex: unexpected leaf %q", req.Leaf)
	}
	if err := ctx.Err(); err != nil {
		return ReindexReport{}, fmt.Errorf("search index partition reindex: %w", err)
	}
	if req.Timeout <= 0 {
		req.Timeout = DefaultReindexTimeout
	}

	started := time.Now()
	session, err := openSession(ctx)
	if err != nil {
		return ReindexReport{}, fmt.Errorf("search index partition reindex: open connection: %w", err)
	}

	closed := false
	closeClean := func() {
		if !closed {
			closed = true
			_ = session.Close()
		}
	}
	defer closeClean()

	leaf, err := resolveTermsLeaf(ctx, session, req.Leaf)
	if err != nil {
		return ReindexReport{}, err
	}
	canonicalLeaf := leaf.schema + "." + leaf.name
	partition := partitionLabelFromLeaf(leaf.name)
	report := ReindexReport{Leaf: canonicalLeaf, Partition: partition}

	if req.EstimatedRows <= 0 {
		empty, emptyErr := isLeafEmpty(ctx, session, leaf)
		if emptyErr != nil {
			return report, emptyErr
		}
		if !empty {
			report.Outcome = ReindexOutcomeSkippedStaleStats
			report.Duration = time.Since(started)
			return report, nil
		}
	}

	locked, lockErr := tryLockReindex(ctx, session, canonicalLeaf)
	if lockErr != nil {
		// Server may have granted the lock before the response failed; discard conn.
		session.Taint()
		return report, fmt.Errorf("search index partition reindex %s: acquire advisory lock: %w", canonicalLeaf, lockErr)
	}
	if !locked {
		report.Outcome = ReindexOutcomeSkippedAdvisoryBusy
		report.Duration = time.Since(started)
		return report, nil
	}

	timeoutsDirty := false
	defer func() {
		if closed {
			return
		}
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reindexUnlockTimeout)
		defer cancel()
		if timeoutsDirty {
			if resetErr := resetSessionTimeouts(unlockCtx, session); resetErr != nil {
				session.Taint()
			}
		}
		unlocked, unlockErr := unlockReindex(unlockCtx, session, canonicalLeaf)
		if unlockErr != nil || !unlocked {
			session.Taint()
		}
	}()

	report, reindexErr := runLockedReindex(ctx, openSession, session, leaf, canonicalLeaf, partition, req.Timeout, &timeoutsDirty, &closed, started)
	return report, reindexErr
}

func runLockedReindex(
	ctx context.Context,
	openSession func(context.Context) (reindexSession, error),
	session reindexSession,
	leaf catalogIdent,
	canonicalLeaf string,
	partition string,
	timeout time.Duration,
	timeoutsDirty *bool,
	closed *bool,
	started time.Time,
) (ReindexReport, error) {
	report := ReindexReport{Leaf: canonicalLeaf, Partition: partition}

	pk, err := resolveLeafPrimaryKey(ctx, session, leaf)
	if err != nil {
		return report, err
	}

	contended, err := isLeafLockContended(ctx, session, leaf, pk)
	if err != nil {
		return report, fmt.Errorf("search index partition reindex %s: check pg_locks: %w", canonicalLeaf, err)
	}
	if contended {
		report.Outcome = ReindexOutcomeSkippedLockHeld
		report.Duration = time.Since(started)
		return report, nil
	}

	*timeoutsDirty = true
	if err := setSessionTimeouts(ctx, session, timeout); err != nil {
		return report, fmt.Errorf("search index partition reindex %s: %w", canonicalLeaf, err)
	}
	if err := dropInvalidReindexIndexes(ctx, session, leaf); err != nil {
		return report, fmt.Errorf("search index partition reindex %s: pre-cleanup: %w", canonicalLeaf, err)
	}

	beforeBytes, err := readRelationSize(ctx, session, pk)
	if err != nil {
		return report, fmt.Errorf("search index partition reindex %s: read pk size before: %w", canonicalLeaf, err)
	}
	report.IndexBytesBefore = beforeBytes

	execCtx, execCancel := context.WithTimeout(ctx, timeout)
	_, reindexErr := session.ExecContext(execCtx, reindexIndexConcurrentlyQuery(pk.schema, pk.name))
	execCancel()
	if reindexErr != nil {
		report.CleanupErr = cleanupInvalidIndexesAfterFailure(ctx, openSession, session, leaf, canonicalLeaf, timeoutsDirty, closed)
		report.Outcome = ReindexOutcomeFailed
		report.Duration = time.Since(started)
		return report, fmt.Errorf("search index partition reindex %s: %w", canonicalLeaf, reindexErr)
	}

	afterBytes, err := readRelationSize(ctx, session, pk)
	if err != nil {
		return report, fmt.Errorf("search index partition reindex %s: read pk size after: %w", canonicalLeaf, err)
	}
	report.IndexBytesAfter = afterBytes
	if beforeBytes > afterBytes {
		report.BytesReclaimed = beforeBytes - afterBytes
	}
	report.Outcome = ReindexOutcomeReindexed
	report.Duration = time.Since(started)
	return report, nil
}

func cleanupInvalidIndexesAfterFailure(
	ctx context.Context,
	openSession func(context.Context) (reindexSession, error),
	session reindexSession,
	leaf catalogIdent,
	canonicalLeaf string,
	timeoutsDirty *bool,
	closed *bool,
) error {
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), reindexCleanupTimeout)
	defer cleanupCancel()

	var primaryErr error
	if err := setSessionTimeouts(cleanupCtx, session, reindexCleanupTimeout); err != nil {
		primaryErr = fmt.Errorf("primary cleanup set timeouts: %w", err)
	} else if dropErr := dropInvalidReindexIndexes(cleanupCtx, session, leaf); dropErr != nil {
		primaryErr = fmt.Errorf("primary cleanup drop invalid indexes: %w", dropErr)
	} else {
		return nil
	}

	// If client cancellation killed the underlying transport, close this
	// session first so Postgres drops the backend and its session advisory
	// lock, then clean up leftover invalid indexes on a fresh connection.
	session.Taint()
	*closed = true
	*timeoutsDirty = false
	_ = session.Close()

	fallback, err := openSession(cleanupCtx)
	if err != nil {
		return fmt.Errorf("cleanup invalid indexes after failure: %w", errors.Join(primaryErr, fmt.Errorf("fallback open session: %w", err)))
	}
	defer func() { _ = fallback.Close() }()

	locked, lockErr := acquireCleanupAdvisoryLock(cleanupCtx, fallback, canonicalLeaf)
	if lockErr != nil {
		return fmt.Errorf("cleanup invalid indexes after failure: %w", errors.Join(primaryErr, fmt.Errorf("fallback acquire advisory lock: %w", lockErr)))
	}
	if !locked {
		return fmt.Errorf("cleanup invalid indexes after failure: %w", errors.Join(primaryErr, errors.New("fallback acquire advisory lock: busy after retries")))
	}
	defer func() {
		if resetErr := resetSessionTimeouts(cleanupCtx, fallback); resetErr != nil {
			fallback.Taint()
		}
		unlocked, unlockErr := unlockReindex(cleanupCtx, fallback, canonicalLeaf)
		if unlockErr != nil || !unlocked {
			fallback.Taint()
		}
	}()

	if err := setSessionTimeouts(cleanupCtx, fallback, reindexCleanupTimeout); err != nil {
		fallback.Taint()
		return fmt.Errorf("cleanup invalid indexes after failure: %w", errors.Join(primaryErr, fmt.Errorf("fallback set timeouts: %w", err)))
	}
	if dropErr := dropInvalidReindexIndexes(cleanupCtx, fallback, leaf); dropErr != nil {
		return fmt.Errorf("cleanup invalid indexes after failure: %w", errors.Join(primaryErr, fmt.Errorf("fallback drop invalid indexes: %w", dropErr)))
	}
	return nil
}

func acquireCleanupAdvisoryLock(ctx context.Context, session reindexSession, canonicalLeaf string) (bool, error) {
	for attempt := 0; attempt < 20; attempt++ {
		locked, err := tryLockReindex(ctx, session, canonicalLeaf)
		if err != nil {
			session.Taint()
			return false, err
		}
		if locked {
			return true, nil
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-timer.C:
		}
	}
	return false, nil
}

func resolveTermsLeaf(ctx context.Context, q db.Queryer, leafArg string) (catalogIdent, error) {
	rows, err := q.QueryContext(ctx, resolveLeafQuery, leafArg)
	if err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex: resolve leaf %s: %w", leafArg, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return catalogIdent{}, fmt.Errorf("search index partition reindex: resolve leaf %s: %w", leafArg, err)
		}
		return catalogIdent{}, fmt.Errorf("search index partition reindex: leaf %q not found", leafArg)
	}
	var out catalogIdent
	if err := rows.Scan(&out.schema, &out.name); err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex: scan leaf %s: %w", leafArg, err)
	}
	if err := rows.Err(); err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex: resolve leaf %s: %w", leafArg, err)
	}
	return out, nil
}

func resolveLeafPrimaryKey(ctx context.Context, q db.Queryer, leaf catalogIdent) (catalogIdent, error) {
	rows, err := q.QueryContext(ctx, resolveLeafPKQuery, leaf.schema, leaf.name)
	if err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex %s.%s: resolve pk: %w", leaf.schema, leaf.name, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return catalogIdent{}, fmt.Errorf("search index partition reindex %s.%s: resolve pk: %w", leaf.schema, leaf.name, err)
		}
		return catalogIdent{}, fmt.Errorf("search index partition reindex %s.%s: no valid primary key index", leaf.schema, leaf.name)
	}
	var out catalogIdent
	if err := rows.Scan(&out.schema, &out.name); err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex %s.%s: scan pk: %w", leaf.schema, leaf.name, err)
	}
	if err := rows.Err(); err != nil {
		return catalogIdent{}, fmt.Errorf("search index partition reindex %s.%s: resolve pk: %w", leaf.schema, leaf.name, err)
	}
	return out, nil
}

func isLeafEmpty(ctx context.Context, q db.Queryer, leaf catalogIdent) (bool, error) {
	empty, err := queryBool(ctx, q, leafEmptyQuery(leaf.schema, leaf.name))
	if err != nil {
		return false, fmt.Errorf("search index partition reindex %s.%s: probe emptiness: %w", leaf.schema, leaf.name, err)
	}
	return empty, nil
}

func tryLockReindex(ctx context.Context, q db.Queryer, canonicalLeaf string) (bool, error) {
	return queryBool(ctx, q, tryReindexLockQuery, canonicalLeaf)
}

func unlockReindex(ctx context.Context, q db.Queryer, canonicalLeaf string) (bool, error) {
	return queryBool(ctx, q, unlockReindexQuery, canonicalLeaf)
}

func isLeafLockContended(ctx context.Context, q db.Queryer, leaf, pk catalogIdent) (bool, error) {
	return queryBool(ctx, q, leafLockContendedQuery, leaf.schema, leaf.name, pk.schema, pk.name)
}

func setSessionTimeouts(ctx context.Context, session reindexSession, statementTimeout time.Duration) error {
	if _, err := session.ExecContext(ctx, setLockTimeoutSessionQuery, "0"); err != nil {
		return fmt.Errorf("set lock_timeout: %w", err)
	}
	ms := statementTimeout.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	if _, err := session.ExecContext(ctx, setStatementTimeoutSessionQuery, fmt.Sprintf("%dms", ms)); err != nil {
		return fmt.Errorf("set statement_timeout: %w", err)
	}
	return nil
}

func resetSessionTimeouts(ctx context.Context, session reindexSession) error {
	var firstErr error
	if _, err := session.ExecContext(ctx, setLockTimeoutSessionQuery, "0"); err != nil {
		firstErr = fmt.Errorf("reset lock_timeout: %w", err)
	}
	if _, err := session.ExecContext(ctx, setStatementTimeoutSessionQuery, "0"); err != nil && firstErr == nil {
		firstErr = fmt.Errorf("reset statement_timeout: %w", err)
	}
	return firstErr
}

func dropInvalidReindexIndexes(ctx context.Context, session reindexSession, leaf catalogIdent) error {
	rows, err := session.QueryContext(ctx, findInvalidReindexIndexesQuery, leaf.schema, leaf.name)
	if err != nil {
		return fmt.Errorf("list invalid indexes: %w", err)
	}
	var invalid []catalogIdent
	for rows.Next() {
		var idx catalogIdent
		if scanErr := rows.Scan(&idx.schema, &idx.name); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan invalid index: %w", scanErr)
		}
		invalid = append(invalid, idx)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return fmt.Errorf("iterate invalid indexes: %w", rowsErr)
	}
	for _, idx := range invalid {
		if _, err := session.ExecContext(ctx, dropIndexConcurrentlyQuery(idx.schema, idx.name)); err != nil {
			return fmt.Errorf("drop invalid index %s.%s: %w", idx.schema, idx.name, err)
		}
	}
	return nil
}

func readRelationSize(ctx context.Context, q db.Queryer, rel catalogIdent) (int64, error) {
	rows, err := q.QueryContext(ctx, readRelationSizeQuery, rel.schema, rel.name)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("relation %s.%s not found", rel.schema, rel.name)
	}
	var size int64
	if err := rows.Scan(&size); err != nil {
		return 0, err
	}
	return size, rows.Err()
}

func partitionLabelFromLeaf(leafName string) string {
	const prefix = "eshu_search_index_terms_p"
	trimmed := strings.TrimPrefix(leafName, "public.")
	if len(trimmed) == len(prefix)+2 && strings.HasPrefix(trimmed, prefix) {
		suffix := trimmed[len(prefix):]
		if suffix[0] >= '0' && suffix[0] <= '9' && suffix[1] >= '0' && suffix[1] <= '9' {
			return "p" + suffix
		}
	}
	return leafName
}
