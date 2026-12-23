// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// terraformBackendReadRemoteStateReaders is the closed read label of the
// terraform_remote_state reader scan on
// eshu_dp_terraform_backend_canonical_read_duration_seconds (issue #12701).
const terraformBackendReadRemoteStateReaders = "remote_state_readers"

// listActiveTerraformRemoteStateReadersQuery returns one row per active git
// file fact whose terraform_data_sources holds a terraform_remote_state data
// source (issue #12701). The containment predicate is the load-bearing filter
// and is byte-aligned (modulo table alias) with the partial index of
// migration 496 and its Go DDL entry; keep the three in lockstep. Containment
// of an array in a non-array value is false, so no type guard is needed. The
// scope and generation come with each row (both are index columns) so a
// consumer knows which generation of the reader declared the read.
const listActiveTerraformRemoteStateReadersQuery = `
SELECT
    COALESCE(fact.payload->>'repo_id', '') AS repo_id,
    fact.scope_id AS scope_id,
    fact.generation_id AS generation_id,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    fact.payload->'parsed_file_data'->'terraform_data_sources' AS terraform_data_sources
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND (fact.payload->'parsed_file_data'->'terraform_data_sources') @> '[{"data_type": "terraform_remote_state"}]'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

// LoadTerraformRemoteStateIndex returns every terraform_remote_state read in
// the active git corpus and every canonical owner of the state keys those
// reads name. Owners come from ListTerraformBackendsByStateKeys, so they are
// evaluated with variable defaults and locals and are never pre-filtered:
// ambiguity is judged against the full owner set. A corpus with no
// remote-state read issues only the reader query.
func (q PostgresTerraformBackendQuery) LoadTerraformRemoteStateIndex(
	ctx context.Context,
) (relationships.TerraformRemoteStateIndex, error) {
	var index relationships.TerraformRemoteStateIndex
	if q.DB == nil {
		return index, fmt.Errorf("terraform backend canonical database is required")
	}
	reads, err := q.listActiveTerraformRemoteStateReads(ctx)
	if err != nil {
		return index, err
	}
	if len(reads) == 0 {
		return index, nil
	}
	keys := make([]tfstatebackend.BackendStateKey, 0, len(reads))
	for _, read := range reads {
		keys = append(keys, read.Request.Key)
	}
	owners, err := q.ListTerraformBackendsByStateKeys(ctx, keys)
	if err != nil {
		return index, fmt.Errorf("list terraform_remote_state key owners: %w", err)
	}
	index.Reads = reads
	index.Owners = owners
	return index, nil
}

// listActiveTerraformRemoteStateReads runs the reader scan and extracts each
// row's literal-key S3 reads.
func (q PostgresTerraformBackendQuery) listActiveTerraformRemoteStateReads(
	ctx context.Context,
) (_ []relationships.TerraformRemoteStateRead, err error) {
	start := time.Now()
	defer func() {
		recordBackendRead(ctx, q.Instruments, terraformBackendReadRemoteStateReaders, q.Caller, start, err != nil)
	}()
	rows, err := q.DB.QueryContext(
		db.WithQuerySummary(ctx, terraformBackendReadRemoteStateReaders),
		listActiveTerraformRemoteStateReadersQuery,
	)
	if err != nil {
		return nil, fmt.Errorf("list terraform_remote_state readers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var reads []relationships.TerraformRemoteStateRead
	for rows.Next() {
		var repoID, scopeID, generationID, relativePath string
		var raw []byte
		if err := rows.Scan(&repoID, &scopeID, &generationID, &relativePath, &raw); err != nil {
			return nil, fmt.Errorf("scan terraform_remote_state reader: %w", err)
		}
		var dataSources []any
		if err := json.Unmarshal(raw, &dataSources); err != nil {
			return nil, fmt.Errorf("decode terraform_data_sources for repo %q: %w", repoID, err)
		}
		reads = append(reads, relationships.ExtractTerraformRemoteStateReads(repoID, scopeID, generationID, relativePath, dataSources)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terraform_remote_state readers: %w", err)
	}
	return reads, nil
}
