// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// errLiveObjectStoreUnconfigured reports a store built without a reader.
var errLiveObjectStoreUnconfigured = errors.New("kubernetes live object database is required")

// liveObjectQueryExecMode plans every read with its bound values. The
// filter set picks one of many statement texts, and a cached named statement
// would move to a generic plan from its sixth run; a generic plan cannot
// estimate labels @> $n, image_refs @> ARRAY[$n], or name ILIKE $n, and the
// live proof (resources_store_live_test.go) showed it walking the browse
// index instead of the GIN indexes. The unnamed statement keeps the custom
// plan at the cost of one replan per read (the #9586 precedent).
const liveObjectQueryExecMode = pgx.QueryExecModeCacheDescribe

// PostgresLiveObjectStore reads kubernetes_live_objects_current through a
// guarded query-only connection.
type PostgresLiveObjectStore struct {
	reader db.Queryer
}

// NewPostgresLiveObjectStoreWithReadStore builds the live object read model
// over a guarded query-only connection.
func NewPostgresLiveObjectStoreWithReadStore(reader db.Queryer) PostgresLiveObjectStore {
	return PostgresLiveObjectStore{reader: reader}
}

// ListLiveObjects returns one bounded browse-ordered page. A scoped caller
// with no grants gets no rows without a query.
func (s PostgresLiveObjectStore) ListLiveObjects(ctx context.Context, f ResourceFilter) ([]ResourceRow, error) {
	if s.reader == nil {
		return nil, errLiveObjectStoreUnconfigured
	}
	if f.Limit <= 0 || f.Limit > resourceMaxLimit+1 {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidResourceFilter, resourceMaxLimit)
	}
	if f.Grant.empty() {
		return nil, nil
	}
	query, args, err := BuildListResourcesQuery(f)
	if err != nil {
		return nil, err
	}
	return s.queryRows(ctx, "list kubernetes live objects", query, args, f.Limit)
}

// LookupLiveObjects returns live rows by exact identity, bounded by Limit.
func (s PostgresLiveObjectStore) LookupLiveObjects(ctx context.Context, l LiveObjectLookup) ([]ResourceRow, error) {
	if s.reader == nil {
		return nil, errLiveObjectStoreUnconfigured
	}
	if l.Limit <= 0 || l.Limit > RepoBindingMaxObjects+1 {
		return nil, fmt.Errorf("%w: lookup limit must be between 1 and %d", errInvalidResourceFilter, RepoBindingMaxObjects)
	}
	if l.Grant.empty() {
		return nil, nil
	}
	query, args, err := BuildLookupLiveObjectsQuery(l)
	if err != nil {
		return nil, err
	}
	return s.queryRows(ctx, "lookup kubernetes live objects", query, args, l.Limit)
}

// SummarizeLiveObjects returns grouped live object counts and freshness.
func (s PostgresLiveObjectStore) SummarizeLiveObjects(ctx context.Context, f ResourceSummaryFilter) (ResourceSummary, error) {
	if s.reader == nil {
		return ResourceSummary{}, errLiveObjectStoreUnconfigured
	}
	if f.Limit <= 0 || f.Limit > resourceMaxLimit+1 {
		return ResourceSummary{}, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidResourceFilter, resourceMaxLimit)
	}
	if f.Offset < 0 || f.Offset > resourceSummaryMaxOffset {
		return ResourceSummary{}, fmt.Errorf("%w: offset must be between 0 and %d", errInvalidResourceFilter, resourceSummaryMaxOffset)
	}
	if f.Grant.empty() {
		return ResourceSummary{Buckets: []ResourceSummaryBucket{}}, nil
	}
	query, args, err := BuildResourceSummaryQuery(f)
	if err != nil {
		return ResourceSummary{}, err
	}
	rows, err := s.reader.QueryContext(ctx, query, withExecMode(args)...)
	if err != nil {
		return ResourceSummary{}, fmt.Errorf("summarize kubernetes live objects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := ResourceSummary{Buckets: make([]ResourceSummaryBucket, 0, f.Limit)}
	for rows.Next() {
		var b ResourceSummaryBucket
		var maxObserved time.Time
		if err := rows.Scan(&b.Value, &b.Count, &b.LatestObservedAt, &b.EarliestObservedAt,
			&out.TotalBuckets, &out.TotalObjects, &maxObserved); err != nil {
			return ResourceSummary{}, fmt.Errorf("summarize kubernetes live objects: %w", err)
		}
		b.LatestObservedAt = b.LatestObservedAt.UTC()
		b.EarliestObservedAt = b.EarliestObservedAt.UTC()
		out.MaxObservedAt = maxObserved.UTC()
		out.Buckets = append(out.Buckets, b)
	}
	if err := rows.Err(); err != nil {
		return ResourceSummary{}, fmt.Errorf("summarize kubernetes live objects: %w", err)
	}
	return out, nil
}

func (s PostgresLiveObjectStore) queryRows(ctx context.Context, op, query string, args []any, limit int) ([]ResourceRow, error) {
	rows, err := s.reader.QueryContext(ctx, query, withExecMode(args)...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]ResourceRow, 0, limit)
	for rows.Next() {
		row, err := scanResourceRow(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

func scanResourceRow(rows db.Rows) (ResourceRow, error) {
	var r ResourceRow
	var labels string
	var desired, ready sql.NullInt32
	var images, hostnames, lbHostnames []string
	if err := rows.Scan(&r.ObjectID, &r.ClusterID, &r.Namespace, &r.Kind, &r.APIVersion, &r.Name,
		&labels, &desired, &ready, &r.PodPhase, array.Of(&images),
		&r.ServiceAccount, &r.NodeName, array.Of(&hostnames), array.Of(&lbHostnames), &r.OwningRepoID,
		&r.WorkloadID, &r.ArgoCDApp, &r.ObservedAt, &r.ScopeID); err != nil {
		return ResourceRow{}, err
	}
	r.Labels = map[string]string{}
	if labels != "" {
		if err := json.Unmarshal([]byte(labels), &r.Labels); err != nil {
			return ResourceRow{}, fmt.Errorf("decode labels for %s/%s: %w", r.ClusterID, r.ObjectID, err)
		}
	}
	if desired.Valid {
		v := desired.Int32
		r.DesiredReplicas = &v
	}
	if ready.Valid {
		v := ready.Int32
		r.ReadyReplicas = &v
	}
	r.Images = nonNilStrings(images)
	r.Hostnames = nonNilStrings(hostnames)
	r.LBHostnames = nonNilStrings(lbHostnames)
	r.ObservedAt = r.ObservedAt.UTC()
	return r, nil
}

// withExecMode prepends the pgx exec mode to the bound arguments.
func withExecMode(args []any) []any {
	out := make([]any, 0, len(args)+1)
	out = append(out, liveObjectQueryExecMode)
	return append(out, args...)
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
