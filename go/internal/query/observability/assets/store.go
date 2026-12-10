// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// assetQueryExecMode plans every read with its bound values so Postgres keeps
// custom plans for ILIKE trigram, partial-index, and ANY key predicates rather
// than falling back to a generic plan after the fifth run.
const assetQueryExecMode = pgx.QueryExecModeCacheDescribe

// PostgresAssetStore reads observability_assets_current through a guarded
// query-only connection.
type PostgresAssetStore struct {
	reader db.Queryer
}

// NewPostgresAssetStoreWithReadStore builds the observability asset read model
// over a guarded query-only connection.
func NewPostgresAssetStoreWithReadStore(reader db.Queryer) PostgresAssetStore {
	return PostgresAssetStore{reader: reader}
}

// ListAssets returns one bounded fleet-browse-ordered page. A scoped caller
// with no grants or an empty graph-bound key set gets an empty slice without
// issuing a Postgres query.
func (s PostgresAssetStore) ListAssets(ctx context.Context, f AssetFilter) ([]AssetRow, error) {
	if s.reader == nil {
		return nil, errAssetStoreUnconfigured
	}
	if f.Limit <= 0 || f.Limit > MaxLimit+1 {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidAssetFilter, MaxLimit)
	}
	if f.Grant.Empty() {
		return []AssetRow{}, nil
	}
	if f.Match.HasBoundKeys && len(f.Match.BoundKeys) == 0 {
		return []AssetRow{}, nil
	}
	query, args, err := BuildListAssetsQuery(f)
	if err != nil {
		return nil, err
	}
	return s.queryRows(ctx, "list observability assets", query, args, f.Limit)
}

// LookupAssets returns observability asset rows by exact identity, bounded by
// Grant and Limit.
func (s PostgresAssetStore) LookupAssets(ctx context.Context, l AssetLookup) ([]AssetRow, error) {
	if s.reader == nil {
		return nil, errAssetStoreUnconfigured
	}
	if l.Limit <= 0 || l.Limit > GraphBindingMaxAssets+1 {
		return nil, fmt.Errorf("%w: lookup limit must be between 1 and %d", errInvalidAssetFilter, GraphBindingMaxAssets)
	}
	if l.Grant.Empty() {
		return []AssetRow{}, nil
	}
	query, args, err := BuildLookupAssetsQuery(l)
	if err != nil {
		return nil, err
	}
	return s.queryRows(ctx, "lookup observability assets", query, args, l.Limit)
}

func (s PostgresAssetStore) queryRows(ctx context.Context, op, query string, args []any, limit int) ([]AssetRow, error) {
	rows, err := s.reader.QueryContext(ctx, query, withExecMode(args)...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]AssetRow, 0, limit)
	for rows.Next() {
		row, err := scanAssetRow(rows)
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

func scanAssetRow(rows db.Rows) (AssetRow, error) {
	var r AssetRow
	var tags, datasourceUIDs, referencedMetrics []string
	var labelsJSON, summaryJSON string
	if err := rows.Scan(
		&r.AssetID, &r.AssetKind, &r.Provider, &r.SourceClass, &r.SourceInstanceID,
		&r.ProviderObjectUID, &r.Title, &r.Name, &r.FolderTitle, &r.ServiceName,
		&r.Namespace, &r.Environment, &r.ClusterName, &r.State, &r.Severity,
		&r.SanitizedURL, array.Of(&tags), array.Of(&datasourceUIDs), array.Of(&referencedMetrics),
		&labelsJSON, &summaryJSON, &r.ObservedAt, &r.ScopeID,
	); err != nil {
		return AssetRow{}, err
	}
	r.Tags = nonNilStrings(tags)
	r.DatasourceUIDs = nonNilStrings(datasourceUIDs)
	r.ReferencedMetrics = nonNilStrings(referencedMetrics)
	r.Labels = map[string]string{}
	if labelsJSON != "" {
		if err := json.Unmarshal([]byte(labelsJSON), &r.Labels); err != nil {
			return AssetRow{}, fmt.Errorf("decode labels for %s/%s: %w", r.ScopeID, r.AssetID, err)
		}
	}
	r.MetadataSummary = map[string]any{}
	if summaryJSON != "" {
		if err := json.Unmarshal([]byte(summaryJSON), &r.MetadataSummary); err != nil {
			return AssetRow{}, fmt.Errorf("decode metadata_summary for %s/%s: %w", r.ScopeID, r.AssetID, err)
		}
		r.MetadataSummary = SanitizeMetadataSummary(r.MetadataSummary)
	}
	r.ObservedAt = r.ObservedAt.UTC()
	return r, nil
}

// withExecMode prepends the pgx exec mode to the bound arguments.
func withExecMode(args []any) []any {
	out := make([]any, 0, len(args)+1)
	out = append(out, assetQueryExecMode)
	return append(out, args...)
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
