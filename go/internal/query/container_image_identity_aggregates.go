// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// PostgresContainerImageIdentityAggregateStore reads aggregate counts directly
// from reducer-owned container image identity facts.
type PostgresContainerImageIdentityAggregateStore struct {
	DB     containerImageIdentityAggregateQueryer
	reader aggregateReadQueryer
}

type containerImageIdentityAggregateQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type aggregateReadQueryer interface {
	db.Queryer
	db.RowQueryer
}

type sqlAggregateQueryer struct {
	inner containerImageIdentityAggregateQueryer
}

func (q sqlAggregateQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.inner.QueryContext(ctx, query, args...)
}

func (q sqlAggregateQueryer) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return q.inner.QueryRowContext(ctx, query, args...)
}

// NewPostgresContainerImageIdentityAggregateStore creates the Postgres-backed
// aggregate store.
func NewPostgresContainerImageIdentityAggregateStore(
	db containerImageIdentityAggregateQueryer,
) PostgresContainerImageIdentityAggregateStore {
	return PostgresContainerImageIdentityAggregateStore{DB: db}
}

// NewPostgresContainerImageIdentityAggregateStoreWithReadStore routes aggregates through a
// guarded query-only reader.
func NewPostgresContainerImageIdentityAggregateStoreWithReadStore(reader db.ReadStore) PostgresContainerImageIdentityAggregateStore {
	return PostgresContainerImageIdentityAggregateStore{reader: reader}
}

func (s PostgresContainerImageIdentityAggregateStore) queryer() aggregateReadQueryer {
	if s.reader != nil {
		return s.reader
	}
	return sqlAggregateQueryer{inner: s.DB}
}

// CountContainerImageIdentities returns the cheap-summary totals envelope for
// the scoped identity slice.
func (s PostgresContainerImageIdentityAggregateStore) CountContainerImageIdentities(
	ctx context.Context,
	filter ContainerImageIdentityAggregateFilter,
) (ContainerImageIdentityAggregateCount, error) {
	if s.DB == nil && s.reader == nil {
		return ContainerImageIdentityAggregateCount{}, fmt.Errorf("container image identity aggregate database is required")
	}

	args := []any{
		filter.Digest,
		filter.ImageRef,
		filter.SourceRepositoryID,
		filter.RepositoryID,
		filter.Outcome,
		array.Of(filter.AllowedSourceRepositoryIDs),
	}

	rows, err := s.queryer().QueryContext(ctx, containerImageIdentityAggregateRollupQuery, args...)
	if err != nil {
		return ContainerImageIdentityAggregateCount{}, fmt.Errorf("count container image identities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	rollup := make([]containerImageIdentityRollupRow, 0, 16)
	for rows.Next() {
		var r containerImageIdentityRollupRow
		if err := rows.Scan(
			&r.groupingOutcome,
			&r.groupingIdentityStrength,
			&r.outcome,
			&r.identityStrength,
			&r.count,
		); err != nil {
			return ContainerImageIdentityAggregateCount{}, fmt.Errorf("scan container image identity rollup: %w", err)
		}
		rollup = append(rollup, r)
	}
	if err := rows.Err(); err != nil {
		return ContainerImageIdentityAggregateCount{}, fmt.Errorf("count container image identities: %w", err)
	}
	return buildContainerImageIdentityAggregateCount(rollup), nil
}

// containerImageIdentityRollupRow is one GROUPING SETS row from
// containerImageIdentityAggregateRollupQuery. groupingOutcome and
// groupingIdentityStrength are Postgres GROUPING() flags (0 = grouped column,
// 1 = rolled up / NULL). Bucket strings use sql.NullString so rolled-up NULLs
// scan cleanly.
type containerImageIdentityRollupRow struct {
	groupingOutcome          int
	groupingIdentityStrength int
	outcome                  sql.NullString
	identityStrength         sql.NullString
	count                    int64
}

func buildContainerImageIdentityAggregateCount(
	rows []containerImageIdentityRollupRow,
) ContainerImageIdentityAggregateCount {
	out := ContainerImageIdentityAggregateCount{
		ByOutcome:          map[string]int{},
		ByIdentityStrength: map[string]int{},
	}
	for _, r := range rows {
		switch {
		case r.groupingOutcome == 1 && r.groupingIdentityStrength == 1:
			out.TotalIdentities = int(r.count)
		case r.groupingOutcome == 0:
			out.ByOutcome[r.outcome.String] = int(r.count)
		case r.groupingIdentityStrength == 0:
			out.ByIdentityStrength[r.identityStrength.String] = int(r.count)
		}
	}
	return out
}

// ContainerImageIdentityInventory returns a paginated grouped count along the
// requested dimension. Limit and offset must already be normalized by the
// caller.
func (s PostgresContainerImageIdentityAggregateStore) ContainerImageIdentityInventory(
	ctx context.Context,
	filter ContainerImageIdentityAggregateFilter,
	dimension ContainerImageIdentityInventoryDimension,
	limit int,
	offset int,
) ([]ContainerImageIdentityInventoryRow, error) {
	if s.DB == nil && s.reader == nil {
		return nil, fmt.Errorf("container image identity aggregate database is required")
	}
	groupExpr, err := containerImageIdentityInventoryGroupExpression(dimension)
	if err != nil {
		return nil, err
	}
	// The handler asks for one extra row to detect truncation, so the store
	// accepts up to MaxLimit+1 for that internal pagination probe.
	if limit <= 0 || limit > ContainerImageIdentityAggregateMaxLimit+1 {
		return nil, fmt.Errorf("limit must be between 1 and %d for internal pagination", ContainerImageIdentityAggregateMaxLimit+1)
	}
	if offset < 0 {
		offset = 0
	}
	q := containerImageIdentityInventoryQueryTemplate
	if dimension != ContainerImageIdentityInventoryByRepository {
		q = fmt.Sprintf(containerImageIdentityCanonicalInventoryQueryTemplate, groupExpr)
	}
	rows, err := s.queryer().QueryContext(
		ctx,
		q,
		filter.Digest,
		filter.ImageRef,
		filter.SourceRepositoryID,
		filter.RepositoryID,
		filter.Outcome,
		array.Of(filter.AllowedSourceRepositoryIDs),
		limit,
		offset,
	)
	if err != nil {
		return nil, fmt.Errorf("inventory container image identities: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]ContainerImageIdentityInventoryRow, 0, limit)
	for rows.Next() {
		var bucket string
		var bucketCount int64
		if err := rows.Scan(&bucket, &bucketCount); err != nil {
			return nil, fmt.Errorf("scan container image identity inventory row: %w", err)
		}
		out = append(out, ContainerImageIdentityInventoryRow{
			Dimension: dimension,
			Value:     strings.TrimSpace(bucket),
			Count:     int(bucketCount),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate container image identity inventory rows: %w", err)
	}
	return out, nil
}

// containerImageIdentityInventoryGroupExpression maps the dimension enum to
// the safe SQL expression substituted into the inventory query template. Only
// known enum values are accepted, so the substitution stays parameter-safe;
// filter values flow through bound parameters only.
func containerImageIdentityInventoryGroupExpression(
	dimension ContainerImageIdentityInventoryDimension,
) (string, error) {
	switch dimension {
	case ContainerImageIdentityInventoryByOutcome:
		return "COALESCE(NULLIF(canonical.outcome, ''), 'unknown')", nil
	case ContainerImageIdentityInventoryByIdentityStrength:
		return "COALESCE(NULLIF(canonical.canonical_identity_strength, ''), 'unknown')", nil
	case ContainerImageIdentityInventoryByRepository:
		return "COALESCE(NULLIF(support.repository_id, ''), 'unknown')", nil
	default:
		return "", fmt.Errorf("unsupported container image identity inventory dimension: %q", dimension)
	}
}
