// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"strconv"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// resultWithRowsAffected is a sql.Result reporting a scripted row count.
type resultWithRowsAffected struct{ rowsAffected int64 }

func (r resultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r resultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// staleFingerprintRoute answers the fingerprint reap's stale-id reads
// from a per-query row map, mirroring the root fake's routing: the two
// stale-id statements always answer from the map (absent means zero rows).
func staleFingerprintRoute(rowsByQuery map[string][][]any) pgfake.Route {
	return func(query string, _ []any) (*pgfake.Rows, bool) {
		if query == staleFingerprintEntityIDsSQL || query == staleFingerprintBandEntityIDsSQL {
			return &pgfake.Rows{Data: rowsByQuery[query]}, true
		}
		return nil, false
	}
}

// contentFilePathsRoute answers the full-snapshot reap's stored-path
// read with a fixed row set.
func contentFilePathsRoute(rows [][]any) pgfake.Route {
	return func(query string, _ []any) (*pgfake.Rows, bool) {
		if query == listContentFilePathsSQL {
			return &pgfake.Rows{Data: rows}, true
		}
		return nil, false
	}
}

// itoa formats an int for fixture ids.
func itoa(n int) string { return strconv.Itoa(n) }

// contentFakeRoutes are the content writer's pre-FIFO routes, mirroring
// the root fake: the stale-fingerprint reads and the stored-paths read
// answer from their staged maps (empty by default) independent of FIFO
// order.
func contentFakeRoutes() []pgfake.Route {
	return []pgfake.Route{
		staleFingerprintRoute(nil),
		contentFilePathsRoute(nil),
	}
}

// contentFakeFallbackRoutes are tried only once staged responses run
// out: the single-row metadata-only UPDATE touches nothing by default,
// so the row falls through to the guarded upsert.
func contentFakeFallbackRoutes() []pgfake.Route {
	return []pgfake.Route{
		func(query string, _ []any) (*pgfake.Rows, bool) {
			if query == updateSingleMetadataOnlyContentFileQuery {
				return &pgfake.Rows{}, true
			}
			return nil, false
		},
	}
}
