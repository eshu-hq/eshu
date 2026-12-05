// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ContainerImageIdentityClaimedExecer adapts the shared Postgres query surface
// to reducer statements that must return an exact-claim verdict and cleanup
// count from the same database statement.
type ContainerImageIdentityClaimedExecer struct {
	DB db.Queryer
}

// ExecContainerImageIdentityClaimed runs one exact-claim statement and reports
// whether it returned the locked claim row.
func (e ContainerImageIdentityClaimedExecer) ExecContainerImageIdentityClaimed(
	ctx context.Context,
	query string,
	args ...any,
) (int, bool, error) {
	if e.DB == nil {
		return 0, false, fmt.Errorf(
			"container image identity claimed executor database is required",
		)
	}
	return execContainerImageIdentityClaimed(ctx, e.DB, query, args...)
}

// ExecContainerImageIdentitySupportPublish runs the two-statement digest-v3
// support-set publish transaction (#8284, #12152): prepareQuery validates the
// scope activation/work-item claim and locks or upserts the target support-set
// row (refreshing created_at on conflict so concurrent retention sweeps cannot
// delete or partially drain the set behind a stale snapshot), and publishQuery
// installs any missing support rows, cleans legacy rows, and advances
// scope_state on a fresh READ COMMITTED snapshot inside the same transaction.
func (e ContainerImageIdentityClaimedExecer) ExecContainerImageIdentitySupportPublish(
	ctx context.Context,
	prepareQuery string,
	prepareArgs []any,
	publishQuery string,
	publishArgs ...any,
) (containerimage.ContainerImageIdentitySupportPublishResult, error) {
	if e.DB == nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, fmt.Errorf(
			"container image identity claimed executor database is required",
		)
	}
	beginner, ok := e.DB.(db.Beginner)
	if !ok {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, fmt.Errorf(
			"container image identity support publish executor database must support transactions",
		)
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, fmt.Errorf(
			"begin container image identity support publish transaction: %w", err,
		)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	resolvedSetID, ok, err := execContainerImageIdentitySupportPrepare(ctx, tx, prepareQuery, prepareArgs...)
	if err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, err
	}
	if !ok {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, nil
	}

	execArgs := append([]any(nil), publishArgs...)
	if len(execArgs) > 0 {
		execArgs[0] = resolvedSetID
	}
	publish, err := execContainerImageIdentitySupportPublishStatement(ctx, tx, publishQuery, execArgs...)
	if err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, err
	}
	if !publish.ClaimValid {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, nil
	}
	if err := tx.Commit(); err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, fmt.Errorf(
			"commit container image identity support publish transaction: %w", err,
		)
	}
	committed = true
	return publish, nil
}

func execContainerImageIdentitySupportPrepare(
	ctx context.Context,
	database db.Queryer,
	query string,
	args ...any,
) ([]byte, bool, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	var resolvedSetID []byte
	if err := rows.Scan(&resolvedSetID); err != nil {
		return nil, false, err
	}
	if rows.Next() {
		return nil, false, fmt.Errorf(
			"container image identity support prepare statement returned multiple rows",
		)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return resolvedSetID, true, nil
}

func execContainerImageIdentitySupportPublishStatement(
	ctx context.Context,
	database db.Queryer,
	query string,
	args ...any,
) (containerimage.ContainerImageIdentitySupportPublishResult, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return containerimage.ContainerImageIdentitySupportPublishResult{}, err
		}
		return containerimage.ContainerImageIdentitySupportPublishResult{}, nil
	}
	var publish containerimage.ContainerImageIdentitySupportPublishResult
	if err := rows.Scan(
		&publish.LegacyRowsDeleted,
		&publish.SupportChanged,
		&publish.PrevHadSemanticHash,
		&publish.PrevSupportsJSON,
	); err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, err
	}
	if rows.Next() {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, fmt.Errorf(
			"container image identity support publish statement returned multiple rows",
		)
	}
	if err := rows.Err(); err != nil {
		return containerimage.ContainerImageIdentitySupportPublishResult{}, err
	}
	publish.ClaimValid = true
	return publish, nil
}

func execContainerImageIdentityClaimed(
	ctx context.Context,
	database db.Queryer,
	query string,
	args ...any,
) (int, bool, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, false, err
		}
		return 0, false, nil
	}
	var deleted int
	if err := rows.Scan(&deleted); err != nil {
		return 0, false, err
	}
	if rows.Next() {
		return 0, false, fmt.Errorf(
			"container image identity claimed statement returned multiple rows",
		)
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	return deleted, true, nil
}
