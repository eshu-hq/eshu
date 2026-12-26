// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
)

// EshuSearchDocumentFactKind is the durable fact kind for curated search
// documents. It mirrors reducer.EshuSearchDocumentFactKind without importing the
// reducer package, keeping the storage layer free of a reducer dependency.
const EshuSearchDocumentFactKind = "reducer_eshu_search_document"

const (
	eshuSearchDocumentDefaultLimit = 100
	eshuSearchDocumentMaxLimit     = 500
)

// EshuSearchDocumentFilter bounds active search-document reads. The store
// rejects filters without a ScopeID and caps list pages.
type EshuSearchDocumentFilter struct {
	ScopeID      string
	GenerationID string
	RepoID       string
	SourceKinds  []searchdocs.SourceKind
	// Languages restricts the candidate set to documents whose Labels array
	// contains a "language:<lang>" entry for one of the requested values.
	// An empty slice means no language filter.
	Languages []string
	Limit     int
	Offset    int
}

// EshuSearchDocumentRow is one active curated search document loaded from
// fact_records for the scope's active generation or an explicitly anchored
// generation.
type EshuSearchDocumentRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	SourceSystem string
	ObservedAt   time.Time
	ContentHash  string
	Document     searchdocs.Document
}

// EshuSearchDocumentStore reads curated search documents from the shared fact
// store, scoped to each scope's active generation so superseded generations are
// excluded.
type EshuSearchDocumentStore struct {
	database db.ExecQueryer
	reader   db.Queryer
}

// NewEshuSearchDocumentStore builds a search-document reader over db.
func NewEshuSearchDocumentStore(database db.ExecQueryer) EshuSearchDocumentStore {
	return EshuSearchDocumentStore{database: database}
}

// NewEshuSearchDocumentReader builds a curated-document reader over a guarded
// query-only connection.
func NewEshuSearchDocumentReader(reader db.Queryer) EshuSearchDocumentStore {
	return EshuSearchDocumentStore{reader: reader}
}

const eshuSearchDocumentActiveDeltaTargetQuery = `
SELECT active.generation_id,
       COALESCE(active.delta_baseline_commit_sha, ''),
       COALESCE(active.delta_union_base_commit_sha, ''),
       COALESCE(active.payload ->> 'delta_incremental', '') = 'true'
FROM ingestion_scopes AS scope
JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.scope_id = $1
  AND active.is_delta = true
  AND active.status = 'active'
`

type eshuSearchDocumentDeltaTarget struct {
	generationID     string
	commits          deltaUnionCommits
	deltaIncremental bool
}

// ListActiveDocuments returns the curated documents for the scope's active
// generation (or an explicitly anchored GenerationID), bounded by the filter.
// On a non-empty full generation it completes in a single SQL statement that
// reads COALESCE(gen.is_delta, false) alongside the rows from the same MVCC
// snapshot so a concurrent full->delta switch cannot return delta-only rows as
// a full set. When the active or anchored generation is a delta with a
// resolvable, non-pruned base full generation, it opens a repeatable-read
// snapshot (supporting both ReadSnapshotBeginner and
// ReadOnlyRepeatableReadBeginner) and overlays the delta over the base in SQL
// with unified delta GenerationID projection so anchored LIMIT/OFFSET paging
// stays consistent; a delta with no resolvable base fails closed to returning
// the delta's own rows.
func (s EshuSearchDocumentStore) ListActiveDocuments(
	ctx context.Context,
	filter EshuSearchDocumentFilter,
) ([]EshuSearchDocumentRow, error) {
	if s.database == nil && s.reader == nil {
		return nil, fmt.Errorf("eshu search document store database is required")
	}
	filter = normalizeEshuSearchDocumentFilter(filter)
	if strings.TrimSpace(filter.ScopeID) == "" {
		return nil, fmt.Errorf("eshu search document filter requires a scope id")
	}

	queryer := db.Queryer(s.database)
	if s.reader != nil {
		queryer = s.reader
	}

	query, args := buildEshuSearchDocumentQuery(filter)
	rows, isDelta, err := scanEshuSearchDocuments(ctx, queryer, query, args, true)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 && !isDelta {
		return rows, nil
	}

	var resolved []EshuSearchDocumentRow
	err = withEshuSearchDocumentSnapshot(ctx, queryer, func(tx db.Queryer) error {
		target, txIsDelta, txErr := readEshuSearchDocumentDeltaTarget(ctx, tx, filter.ScopeID, filter.GenerationID)
		if txErr != nil {
			return fmt.Errorf("list active eshu search documents: %w", txErr)
		}
		if !txIsDelta {
			if filter.GenerationID != "" {
				return nil
			}
			q, a := buildEshuSearchDocumentQuery(filter)
			resolved, _, txErr = scanEshuSearchDocuments(ctx, tx, q, a, true)
			return txErr
		}
		resolved, txErr = listEshuSearchDocumentsDeltaOverlay(ctx, tx, filter, target)
		return txErr
	})
	return resolved, err
}

type eshuSearchReadOnlyTx interface {
	db.Queryer
	Commit() error
	Rollback() error
}

func withEshuSearchDocumentSnapshot(
	ctx context.Context,
	queryer db.Queryer,
	load func(db.Queryer) error,
) error {
	if beginner, ok := queryer.(db.ReadSnapshotBeginner); ok {
		tx, err := beginner.BeginReadOnlySnapshot(ctx)
		if err != nil {
			return fmt.Errorf("begin read-only snapshot transaction: %w", err)
		}
		if tx == nil {
			return fmt.Errorf("begin read-only snapshot transaction: nil transaction")
		}
		return runEshuSearchDocumentReadTx(tx, load)
	}
	if beginner, ok := queryer.(db.ReadOnlyRepeatableReadBeginner); ok {
		tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
		if err != nil {
			return fmt.Errorf("begin read-only repeatable-read transaction: %w", err)
		}
		if tx == nil {
			return fmt.Errorf("begin read-only repeatable-read transaction: nil transaction")
		}
		return runEshuSearchDocumentReadTx(tx, load)
	}
	return load(queryer)
}

func runEshuSearchDocumentReadTx(tx eshuSearchReadOnlyTx, load func(db.Queryer) error) (err error) {
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback read-only snapshot transaction: %w", rollbackErr))
		}
	}()
	if err := load(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit read-only snapshot transaction: %w", err)
	}
	committed = true
	return nil
}

func readEshuSearchDocumentDeltaTarget(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	generationID string,
) (eshuSearchDocumentDeltaTarget, bool, error) {
	if generationID != "" {
		rows, err := queryer.QueryContext(ctx, deltaUnionTargetQuery, scopeID, generationID)
		if err != nil {
			return eshuSearchDocumentDeltaTarget{}, false, err
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return eshuSearchDocumentDeltaTarget{}, false, rows.Err()
		}
		var (
			isDelta, deltaIncremental            bool
			baseline, unionBase, status, activeG string
		)
		if err := rows.Scan(&isDelta, &baseline, &unionBase, &deltaIncremental, &status, &activeG); err != nil {
			return eshuSearchDocumentDeltaTarget{}, false, err
		}
		if err := rows.Err(); err != nil || !isDelta {
			return eshuSearchDocumentDeltaTarget{}, false, err
		}
		return eshuSearchDocumentDeltaTarget{
			generationID:     generationID,
			commits:          deltaUnionCommitsFor(baseline, unionBase),
			deltaIncremental: deltaIncremental,
		}, true, nil
	}
	rows, err := queryer.QueryContext(ctx, eshuSearchDocumentActiveDeltaTargetQuery, scopeID)
	if err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return eshuSearchDocumentDeltaTarget{}, false, rows.Err()
	}
	var activeGenID, baseline, unionBase string
	var deltaIncremental bool
	if err := rows.Scan(&activeGenID, &baseline, &unionBase, &deltaIncremental); err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	if err := rows.Err(); err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	return eshuSearchDocumentDeltaTarget{
		generationID:     strings.TrimSpace(activeGenID),
		commits:          deltaUnionCommitsFor(baseline, unionBase),
		deltaIncremental: deltaIncremental,
	}, true, nil
}

func listEshuSearchDocumentsDeltaOverlay(
	ctx context.Context,
	queryer db.Queryer,
	filter EshuSearchDocumentFilter,
	target eshuSearchDocumentDeltaTarget,
) ([]EshuSearchDocumentRow, error) {
	base, err := resolveDeltaChainForRead(ctx, queryer, filter.ScopeID, target.generationID, target.commits, target.deltaIncremental, false)
	if err != nil {
		return nil, fmt.Errorf("list active eshu search documents: %w", err)
	}
	if !base.resolved {
		anchored := filter
		anchored.GenerationID = target.generationID
		query, args := buildEshuSearchDocumentQuery(anchored)
		rows, _, err := scanEshuSearchDocuments(ctx, queryer, query, args, true)
		return rows, err
	}
	var (
		query string
		args  []any
	)
	if len(base.chain) > 2 {
		genIDs, ords, touchedOrds, touchedPaths := base.chainSQLParams(target.generationID)
		query, args = buildEshuSearchDocumentDeltaChainOverlayQuery(filter, target.generationID, genIDs, ords, touchedOrds, touchedPaths)
	} else {
		query, args = buildEshuSearchDocumentDeltaOverlayQuery(filter, target.generationID, base.baseGenerationID, base.touchedPaths)
	}
	rows, _, err := scanEshuSearchDocuments(ctx, queryer, query, args, false)
	return rows, err
}

func scanEshuSearchDocuments(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	args []any,
	withDeltaFlag bool,
) ([]EshuSearchDocumentRow, bool, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list active eshu search documents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var documents []EshuSearchDocumentRow
	anyDelta := false
	for rows.Next() {
		var row EshuSearchDocumentRow
		var payload []byte
		var rowIsDelta bool
		dest := []any{&row.FactID, &row.ScopeID, &row.GenerationID, &row.SourceSystem, &row.ObservedAt, &payload}
		if withDeltaFlag {
			dest = append(dest, &rowIsDelta)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, false, fmt.Errorf("scan active eshu search document: %w", err)
		}
		if rowIsDelta {
			anyDelta = true
		}
		if err := decodeEshuSearchDocumentPayload(payload, &row); err != nil {
			return nil, false, err
		}
		documents = append(documents, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate active eshu search documents: %w", err)
	}
	return documents, anyDelta, nil
}

type eshuSearchDocumentPayload struct {
	ContentHash string              `json:"content_hash"`
	Document    searchdocs.Document `json:"document"`
}

func decodeEshuSearchDocumentPayload(payload []byte, row *EshuSearchDocumentRow) error {
	var decoded eshuSearchDocumentPayload
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return fmt.Errorf("decode eshu search document payload: %w", err)
	}
	if decoded.ContentHash != "" {
		row.ContentHash = decoded.ContentHash
	}
	row.Document = decoded.Document
	return nil
}

func appendEshuSearchDocumentFilterPredicates(filter EshuSearchDocumentFilter, addArg func(any) string) []string {
	var preds []string
	if filter.RepoID != "" {
		preds = append(preds, "fact.payload->>'repo_id' = "+addArg(filter.RepoID))
	}
	if len(filter.SourceKinds) > 0 {
		placeholders := make([]string, 0, len(filter.SourceKinds))
		for _, kind := range filter.SourceKinds {
			placeholders = append(placeholders, addArg(string(kind)))
		}
		preds = append(preds, "fact.payload->>'source_kind' IN ("+strings.Join(placeholders, ", ")+")")
	}
	if len(filter.Languages) > 0 {
		langs := make([]string, 0, len(filter.Languages))
		for _, lang := range filter.Languages {
			if lang != "" {
				langs = append(langs, "language:"+lang)
			}
		}
		if len(langs) > 0 {
			preds = append(preds, "EXISTS (SELECT 1 FROM jsonb_array_elements_text(fact.payload->'document'->'Labels') AS lbl WHERE lbl = ANY("+addArg(langs)+"::text[]))")
		}
	}
	return preds
}

func buildEshuSearchDocumentQuery(filter EshuSearchDocumentFilter) (string, []any) {
	args := []any{EshuSearchDocumentFactKind}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	conditions := []string{
		"fact.fact_kind = $1",
		"fact.is_tombstone = false",
		"fact.scope_id = " + addArg(filter.ScopeID),
	}
	if filter.GenerationID != "" {
		conditions = append(conditions, "fact.generation_id = "+addArg(filter.GenerationID))
	}
	conditions = append(conditions, appendEshuSearchDocumentFilterPredicates(filter, addArg)...)

	var builder strings.Builder
	builder.WriteString("SELECT\n    fact.fact_id,\n    fact.scope_id,\n    fact.generation_id,\n    fact.source_system,\n    fact.observed_at,\n    fact.payload,\n    COALESCE(gen.is_delta, false)\n")
	builder.WriteString("FROM fact_records AS fact\n")
	builder.WriteString("JOIN ingestion_scopes AS scope\n")
	builder.WriteString("  ON scope.scope_id = fact.scope_id\n")
	if filter.GenerationID == "" {
		builder.WriteString(" AND scope.active_generation_id = fact.generation_id\n")
		builder.WriteString("LEFT JOIN scope_generations AS gen\n  ON gen.generation_id = scope.active_generation_id\n")
	} else {
		builder.WriteString("LEFT JOIN scope_generations AS gen\n  ON gen.generation_id = fact.generation_id\n")
	}
	builder.WriteString("WHERE ")
	builder.WriteString(strings.Join(conditions, "\n  AND "))
	limit := addArg(filter.Limit)
	offset := addArg(filter.Offset)
	_, _ = fmt.Fprintf(&builder, "\nORDER BY fact.observed_at DESC, fact.fact_id ASC\nLIMIT %s OFFSET %s\n", limit, offset)
	return builder.String(), args
}

func buildEshuSearchDocumentDeltaOverlayQuery(
	filter EshuSearchDocumentFilter,
	deltaGenerationID string,
	baseGenerationID string,
	touchedPaths []string,
) (string, []any) {
	args := []any{EshuSearchDocumentFactKind, filter.ScopeID, deltaGenerationID, baseGenerationID}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	shared := appendEshuSearchDocumentFilterPredicates(filter, addArg)
	var touchedArg string
	if len(touchedPaths) > 0 {
		touchedArg = addArg(touchedPaths)
	}
	limit := addArg(filter.Limit)
	offset := addArg(filter.Offset)

	sharedClause := ""
	if len(shared) > 0 {
		sharedClause = "\n      AND " + strings.Join(shared, "\n      AND ")
	}
	touchedClause := ""
	if touchedArg != "" {
		touchedClause = fmt.Sprintf("\n      AND NOT (%s = ANY(%s::text[]))", deltaNormalizedPathSQL("fact.payload->'document'->>'Path'"), touchedArg)
	}

	return fmt.Sprintf(`WITH delta_override AS (
    SELECT
        stable_fact_key,
        COALESCE(NULLIF(payload->'document'->>'ID', ''), NULLIF(payload->>'document_id', '')) AS document_id
    FROM fact_records
    WHERE scope_id = $2
      AND generation_id = $3
      AND fact_kind = $1
),
effective_docs AS (
    SELECT fact.fact_id, fact.scope_id, fact.source_system, fact.observed_at, fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind = $1
      AND fact.is_tombstone = false
      AND fact.scope_id = $2
      AND fact.generation_id = $3%s
    UNION ALL
    SELECT fact.fact_id, fact.scope_id, fact.source_system, fact.observed_at, fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind = $1
      AND fact.is_tombstone = false
      AND fact.scope_id = $2
      AND fact.generation_id = $4%s
      AND NOT EXISTS (
          SELECT 1
          FROM delta_override AS ov
          WHERE ov.stable_fact_key <> ''
            AND ov.stable_fact_key = fact.stable_fact_key
      )
      AND NOT EXISTS (
          SELECT 1
          FROM delta_override AS ov
          WHERE ov.document_id IS NOT NULL
            AND ov.document_id = COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', ''))
      )%s
)
SELECT fact_id, scope_id, $3::text AS generation_id, source_system, observed_at, payload
FROM effective_docs
ORDER BY observed_at DESC, fact_id ASC
LIMIT %s OFFSET %s
`, sharedClause, sharedClause, touchedClause, limit, offset), args
}

// buildEshuSearchDocumentDeltaChainOverlayQuery folds a multi-link incremental
// delta chain [F, D1, ..., Dk] in SQL, suppressing any row from link j whose
// stable_fact_key, document_id, or normalized document path is overridden,
// tombstoned, or touched by a strictly later link m > j.
func buildEshuSearchDocumentDeltaChainOverlayQuery(
	filter EshuSearchDocumentFilter,
	targetGenerationID string,
	chainGenIDs []string,
	chainOrds []int32,
	touchedOrds []int32,
	touchedPaths []string,
) (string, []any) {
	args := []any{EshuSearchDocumentFactKind, filter.ScopeID, targetGenerationID, chainGenIDs, chainOrds, touchedOrds, touchedPaths}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	shared := appendEshuSearchDocumentFilterPredicates(filter, addArg)
	limit := addArg(filter.Limit)
	offset := addArg(filter.Offset)

	sharedClause := ""
	if len(shared) > 0 {
		sharedClause = "\n      AND " + strings.Join(shared, "\n      AND ")
	}
	return fmt.Sprintf(`WITH chain_links AS (
    SELECT gen_id, ord
    FROM unnest($4::text[], $5::int[]) AS link(gen_id, ord)
),
chain_touched AS (
    SELECT ord, path
    FROM unnest($6::int[], $7::text[]) AS t(ord, path)
),
chain_overrides AS MATERIALIZED (
    SELECT
        link.ord,
        fact.stable_fact_key,
        COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', '')) AS document_id
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $2
     AND fact.generation_id = link.gen_id
     AND fact.fact_kind = $1
    WHERE link.ord > 0
),
effective_docs AS (
    SELECT fact.fact_id, fact.scope_id, fact.source_system, fact.observed_at, fact.payload
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $2
     AND fact.generation_id = link.gen_id
     AND fact.fact_kind = $1
    WHERE fact.is_tombstone = false%s
      AND NOT EXISTS (
          SELECT 1
          FROM chain_overrides AS ov
          WHERE ov.ord > link.ord
            AND ov.stable_fact_key <> ''
            AND ov.stable_fact_key = fact.stable_fact_key
      )
      AND NOT EXISTS (
          SELECT 1
          FROM chain_overrides AS ov
          WHERE ov.ord > link.ord
            AND ov.document_id IS NOT NULL
            AND ov.document_id = COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', ''))
      )
      AND NOT EXISTS (
          SELECT 1
          FROM chain_touched AS ct
          WHERE ct.ord > link.ord
            AND %s = ct.path
      )
)
SELECT fact_id, scope_id, $3::text AS generation_id, source_system, observed_at, payload
FROM effective_docs
ORDER BY observed_at DESC, fact_id ASC
LIMIT %s OFFSET %s
`, sharedClause, deltaNormalizedPathSQL("fact.payload->'document'->>'Path'"), limit, offset), args
}

func normalizeEshuSearchDocumentFilter(filter EshuSearchDocumentFilter) EshuSearchDocumentFilter {
	filter.ScopeID = strings.TrimSpace(filter.ScopeID)
	filter.GenerationID = strings.TrimSpace(filter.GenerationID)
	filter.RepoID = strings.TrimSpace(filter.RepoID)
	if filter.Limit <= 0 {
		filter.Limit = eshuSearchDocumentDefaultLimit
	}
	if filter.Limit > eshuSearchDocumentMaxLimit {
		filter.Limit = eshuSearchDocumentMaxLimit
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return filter
}
