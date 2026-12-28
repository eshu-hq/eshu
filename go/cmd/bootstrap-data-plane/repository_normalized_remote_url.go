// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// repositoryNormalizedRemoteURLPageSize bounds how many Repository candidates
// one backfill read returns and one compare-and-set write updates. Each page
// is its own auto-commit statement under ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT,
// so a timeout keeps the pages already committed and a rerun resumes.
const repositoryNormalizedRemoteURLPageSize = 500

// repositoryNormalizedRemoteURLReadCypher reads the next page of Repository
// nodes that have a remote_url but no normalized_remote_url, in id order after
// the previous page's last id. The id range and the ORDER BY are served by the
// Repository id uniqueness constraint's index, so each page seeks instead of
// re-scanning the nodes earlier pages passed. It has no evidence_source
// filter: every Repository the URL bridges match needs the property.
const repositoryNormalizedRemoteURLReadCypher = `MATCH (r:Repository)
WHERE r.id > $after
  AND r.normalized_remote_url IS NULL
  AND r.remote_url IS NOT NULL AND r.remote_url <> ''
RETURN r.id AS id, r.remote_url AS remote_url
ORDER BY r.id
LIMIT $limit`

// repositoryNormalizedRemoteURLWriteCypher sets normalized_remote_url as a
// compare-and-set: only on a node that still has none and whose remote_url is
// the value the backfill normalized. A projector that wrote the node after the
// read (with its own normalized value, or a new remote) wins, and the row
// counts as a compare-and-set miss instead of overwriting it.
const repositoryNormalizedRemoteURLWriteCypher = "UNWIND $rows AS row\n" +
	"MATCH (r:Repository {id: row.id})\n" +
	"WHERE r.normalized_remote_url IS NULL AND r.remote_url = row.remote_url\n" +
	"SET r.normalized_remote_url = row.normalized_remote_url\n" +
	"RETURN count(r) AS updated"

// repositoryNormalizedRemoteURLStats are the operator counts of one backfill.
type repositoryNormalizedRemoteURLStats struct {
	scanned   int64
	set       int64
	skipped   int64
	oversized int64
	casMiss   int64
	pages     int64
	pageSize  int
}

// backfillRepositoryNormalizedRemoteURLs fills Repository.normalized_remote_url
// on nodes a projector before #12263 wrote. The URL bridges (AlertRule to
// Repository DOCUMENTED_IN, DocumentationDocument DOCUMENTS_REPO) match on that
// property, and only the Repository upsert writes it, so a Repository that is
// never re-projected would otherwise never match and the observability stale
// sweep would delete its edges for good. It runs after the graph DDL (which
// creates the repository_normalized_remote_url index) and before the schema
// marker. The value comes from repositoryidentity.NormalizeRemoteURL, the
// normalizer the canonical writer uses. A remote that normalizes to "" is left
// null and counted, as the writer leaves it. Every write is a compare-and-set,
// so a rerun resumes and writes only what is still missing.
func backfillRepositoryNormalizedRemoteURLs(ctx context.Context, runner search.Runner, logger *slog.Logger) error {
	return backfillRepositoryNormalizedRemoteURLsPaged(ctx, runner, logger, repositoryNormalizedRemoteURLPageSize)
}

// backfillRepositoryNormalizedRemoteURLsPaged is the backfill with an explicit
// page size. The keyset cursor only moves forward, so it ends after the first
// short page whatever writers do meanwhile.
func backfillRepositoryNormalizedRemoteURLsPaged(ctx context.Context, runner search.Runner, logger *slog.Logger, pageSize int) error {
	if runner == nil {
		return errors.New("repository normalized_remote_url backfill requires a graph query runner")
	}
	if pageSize < 1 {
		return fmt.Errorf("repository normalized_remote_url backfill page size %d must be positive", pageSize)
	}
	started := time.Now()
	stats := repositoryNormalizedRemoteURLStats{pageSize: pageSize}
	after := ""
	for {
		page, err := runner.Run(ctx, repositoryNormalizedRemoteURLReadCypher, map[string]any{
			"after": after, "limit": int64(pageSize),
		})
		if err != nil {
			return fmt.Errorf("repository normalized_remote_url backfill read: %w", err)
		}
		stats.pages++
		stats.scanned += int64(len(page))
		rows, lastID, skipped, err := buildRepositoryNormalizedRemoteURLRows(page)
		if err != nil {
			return fmt.Errorf("repository normalized_remote_url backfill read: %w", err)
		}
		stats.skipped += skipped
		rows, dropped, err := guardRepositoryNormalizedRemoteURLRows(rows)
		if err != nil {
			return fmt.Errorf("repository normalized_remote_url backfill write after id %q: %w", after, err)
		}
		stats.oversized += dropped
		if len(rows) > 0 {
			result, err := runner.Run(ctx, repositoryNormalizedRemoteURLWriteCypher, map[string]any{"rows": rows})
			if err != nil {
				return fmt.Errorf("repository normalized_remote_url backfill write after id %q: %w", after, err)
			}
			updated := firstRowInt(result, "updated")
			stats.set += updated
			stats.casMiss += int64(len(rows)) - updated
		}
		if len(page) < pageSize {
			break
		}
		after = lastID
	}
	logger.InfoContext(ctx, "repository normalized_remote_url backfill complete",
		telemetry.EventAttr("bootstrap.graph.repository_normalized_remote_url.backfilled"),
		"scanned", stats.scanned,
		"set", stats.set,
		"skipped_unnormalizable", stats.skipped,
		"skipped_oversized", stats.oversized,
		"cas_skipped", stats.casMiss,
		"pages", stats.pages,
		"page_size", stats.pageSize,
		"duration_seconds", time.Since(started).Seconds(),
	)
	return nil
}

// buildRepositoryNormalizedRemoteURLRows turns one read page into the write
// rows and returns the page's last id for the keyset cursor. A remote_url
// that is not a string or normalizes to "" is skipped and counted. A row with
// no string id fails the page: the cursor cannot advance past it.
func buildRepositoryNormalizedRemoteURLRows(page []map[string]any) (rows []any, lastID string, skipped int64, err error) {
	rows = make([]any, 0, len(page))
	for i, candidate := range page {
		id, ok := candidate["id"].(string)
		if !ok || id == "" {
			return nil, "", 0, fmt.Errorf("row %d has no string Repository id (got %T)", i, candidate["id"])
		}
		lastID = id
		raw, ok := candidate["remote_url"].(string)
		if !ok {
			skipped++
			continue
		}
		normalized := repositoryidentity.NormalizeRemoteURL(raw)
		if normalized == "" {
			skipped++
			continue
		}
		rows = append(rows, map[string]any{
			"id":                    id,
			"remote_url":            raw,
			"normalized_remote_url": normalized,
		})
	}
	return rows, lastID, skipped, nil
}

// guardRepositoryNormalizedRemoteURLRows runs the write rows through
// graph.GuardIndexKeyWrites, as storage/cypher.InstrumentedExecutor does for
// every production writer. The backfill writes through a plain runner, so
// without it one normalized value over graph.MaxIndexKeyBytes would make Neo4j
// reject the page's transaction on every rerun and keep the marker unset. A
// dropped row stays null, as the writer's guard would leave it, and is
// counted.
func guardRepositoryNormalizedRemoteURLRows(rows []any) ([]any, int64, error) {
	if len(rows) == 0 {
		return rows, 0, nil
	}
	guarded, dropped, skip := graph.GuardIndexKeyWrites(repositoryNormalizedRemoteURLWriteCypher, map[string]any{"rows": rows})
	if skip {
		return nil, 0, errors.New("index key guard refused the whole statement")
	}
	if len(dropped) == 0 {
		return rows, 0, nil
	}
	kept, ok := guarded["rows"].([]any)
	if !ok {
		return nil, 0, fmt.Errorf("index key guard returned rows of type %T", guarded["rows"])
	}
	return kept, int64(len(rows) - len(kept)), nil
}
