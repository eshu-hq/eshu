// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentstore

import (
	"context"
	"fmt"

	graphmodel "github.com/eshu-hq/eshu/go/internal/contract/incident"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ListActiveIncidentURLsQuery selects the id and URL of every active,
// non-tombstoned incident.record fact, across scopes, for the #12263
// TRACKED_BY bridge. The URL is sanitized_html_url, else source_url, the
// choice the PagerDuty topology writer makes for the Incident node. Only the
// active generation of each scope is read, so a retired incident drops out.
//
// The read is broad by design: an exact URL fingerprint join needs the
// sanitized URL, which only Go computes. The fact_kind and is_tombstone
// predicates imply the partial index
// fact_records_incident_context_record_lookup_idx, so the planner can read
// incident records without scanning other fact kinds. The projector runs it
// only when a work item link carries a fingerprint. Not EXPLAINed against a
// live database in this change (NOT_CHECKED).
const ListActiveIncidentURLsQuery = `
SELECT
    fact.payload->>'provider_incident_id' AS provider_incident_id,
    COALESCE(NULLIF(fact.payload->>'sanitized_html_url', ''), fact.payload->>'source_url') AS incident_url
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'incident.record'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
ORDER BY fact.fact_id ASC
`

// PostgresActiveIncidentURLLoader implements graphmodel.IncidentURLs.
type PostgresActiveIncidentURLLoader struct {
	DB db.Queryer
}

// ListActiveIncidentURLs returns each active incident's id and URL. A row
// without an id or a URL cannot anchor TRACKED_BY and is dropped.
func (l PostgresActiveIncidentURLLoader) ListActiveIncidentURLs(ctx context.Context) ([]graphmodel.IncidentURL, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("active incident url database is required")
	}
	rows, err := l.DB.QueryContext(ctx, ListActiveIncidentURLsQuery)
	if err != nil {
		return nil, fmt.Errorf("list active incident urls: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []graphmodel.IncidentURL
	for rows.Next() {
		var id, url *string
		if err := rows.Scan(&id, &url); err != nil {
			return nil, fmt.Errorf("scan active incident url: %w", err)
		}
		incident := graphmodel.IncidentURL{ProviderIncidentID: derefTrim(id), URL: derefTrim(url)}
		if incident.ProviderIncidentID == "" || incident.URL == "" {
			continue
		}
		out = append(out, incident)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active incident urls: %w", err)
	}
	return out, nil
}
