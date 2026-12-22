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
       COALESCE(active.delta_union_base_commit_sha, '')
FROM ingestion_scopes AS scope
JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.scope_id = $1
  AND active.is_delta = true
  AND active.status = 'active'
`

type eshuSearchDocumentDeltaTarget struct {
	generationID string
	commits      deltaUnionCommits
}

// ListActiveDocuments returns the curated documents for the scope's active
// generation, bounded by the filter. When GenerationID is set, the query reads
// that exact generation so paged readers can stay anchored after their first
// active-generation lookup. When GenerationID is empty and the active
// generation is a delta with a resolvable, non-pruned base full generation,
// the query overlays the delta's live documents over the base full generation
// in SQL so bounded LIMIT/OFFSET pagination stays exact; a delta with no
// resolvable base fails closed to returning the delta's own rows.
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
	if filter.GenerationID != "" {
		query, args := buildEshuSearchDocumentQuery(filter)
		return listEshuSearchDocumentsQuery(ctx, queryer, query, args)
	}

	target, isDelta, err := readEshuSearchDocumentActiveDeltaTarget(ctx, queryer, filter.ScopeID)
	if err != nil {
		return nil, fmt.Errorf("list active eshu search documents: %w", err)
	}
	if !isDelta {
		query, args := buildEshuSearchDocumentQuery(filter)
		return listEshuSearchDocumentsQuery(ctx, queryer, query, args)
	}

	if beginner, ok := queryer.(db.ReadOnlyRepeatableReadBeginner); ok {
		var rows []EshuSearchDocumentRow
		err := withReadOnlyRepeatableReadQueryer(ctx, beginner, func(tx db.Queryer) error {
			txTarget, txIsDelta, txErr := readEshuSearchDocumentActiveDeltaTarget(ctx, tx, filter.ScopeID)
			if txErr != nil {
				return fmt.Errorf("list active eshu search documents: %w", txErr)
			}
			if !txIsDelta {
				query, args := buildEshuSearchDocumentQuery(filter)
				rows, txErr = listEshuSearchDocumentsQuery(ctx, tx, query, args)
				return txErr
			}
			rows, txErr = listEshuSearchDocumentsDeltaOverlay(ctx, tx, filter, txTarget)
			return txErr
		})
		return rows, err
	}
	return listEshuSearchDocumentsDeltaOverlay(ctx, queryer, filter, target)
}

func withReadOnlyRepeatableReadQueryer(
	ctx context.Context,
	beginner db.ReadOnlyRepeatableReadBeginner,
	load func(db.Queryer) error,
) (err error) {
	tx, err := beginner.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return fmt.Errorf("begin read-only repeatable-read transaction: %w", err)
	}
	if tx == nil {
		return fmt.Errorf("begin read-only repeatable-read transaction: nil transaction")
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback read-only repeatable-read transaction: %w", rollbackErr))
		}
	}()
	if err := load(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit read-only repeatable-read transaction: %w", err)
	}
	committed = true
	return nil
}

func readEshuSearchDocumentActiveDeltaTarget(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
) (eshuSearchDocumentDeltaTarget, bool, error) {
	rows, err := queryer.QueryContext(ctx, eshuSearchDocumentActiveDeltaTargetQuery, scopeID)
	if err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return eshuSearchDocumentDeltaTarget{}, false, err
		}
		return eshuSearchDocumentDeltaTarget{}, false, nil
	}
	var generationID, baseline, unionBase string
	if err := rows.Scan(&generationID, &baseline, &unionBase); err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	if err := rows.Err(); err != nil {
		return eshuSearchDocumentDeltaTarget{}, false, err
	}
	return eshuSearchDocumentDeltaTarget{
		generationID: strings.TrimSpace(generationID),
		commits:      deltaUnionCommitsFor(baseline, unionBase),
	}, true, nil
}

func listEshuSearchDocumentsDeltaOverlay(
	ctx context.Context,
	queryer db.Queryer,
	filter EshuSearchDocumentFilter,
	target eshuSearchDocumentDeltaTarget,
) ([]EshuSearchDocumentRow, error) {
	base, err := resolveDeltaBaseFromCommits(ctx, queryer, filter.ScopeID, target.generationID, target.commits, false)
	if err != nil {
		return nil, fmt.Errorf("list active eshu search documents: %w", err)
	}
	if !base.resolved {
		anchored := filter
		anchored.GenerationID = target.generationID
		query, args := buildEshuSearchDocumentQuery(anchored)
		return listEshuSearchDocumentsQuery(ctx, queryer, query, args)
	}
	query, args := buildEshuSearchDocumentDeltaOverlayQuery(filter, target.generationID, base.baseGenerationID, base.touchedPaths)
	return listEshuSearchDocumentsQuery(ctx, queryer, query, args)
}

func listEshuSearchDocumentsQuery(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	args []any,
) ([]EshuSearchDocumentRow, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active eshu search documents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var documents []EshuSearchDocumentRow
	for rows.Next() {
		var row EshuSearchDocumentRow
		var payload []byte
		if err := rows.Scan(
			&row.FactID,
			&row.ScopeID,
			&row.GenerationID,
			&row.SourceSystem,
			&row.ObservedAt,
			&payload,
		); err != nil {
			return nil, fmt.Errorf("scan active eshu search document: %w", err)
		}
		if err := decodeEshuSearchDocumentPayload(payload, &row); err != nil {
			return nil, err
		}
		documents = append(documents, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active eshu search documents: %w", err)
	}
	return documents, nil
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

func buildEshuSearchDocumentQuery(filter EshuSearchDocumentFilter) (string, []any) {
	args := []any{EshuSearchDocumentFactKind}
	conditions := []string{
		"fact.fact_kind = $1",
		"fact.is_tombstone = false",
	}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	conditions = append(conditions, "fact.scope_id = "+addArg(filter.ScopeID))
	if filter.GenerationID != "" {
		conditions = append(conditions, "fact.generation_id = "+addArg(filter.GenerationID))
	}
	if filter.RepoID != "" {
		conditions = append(conditions, "fact.payload->>'repo_id' = "+addArg(filter.RepoID))
	}
	if len(filter.SourceKinds) > 0 {
		placeholders := make([]string, 0, len(filter.SourceKinds))
		for _, kind := range filter.SourceKinds {
			placeholders = append(placeholders, addArg(string(kind)))
		}
		conditions = append(conditions, "fact.payload->>'source_kind' IN ("+strings.Join(placeholders, ", ")+")")
	}
	if len(filter.Languages) > 0 {
		langs := make([]string, 0, len(filter.Languages))
		for _, lang := range filter.Languages {
			if lang != "" {
				langs = append(langs, "language:"+lang)
			}
		}
		if len(langs) > 0 {
			conditions = append(conditions, "EXISTS (SELECT 1 FROM jsonb_array_elements_text(fact.payload->'document'->'Labels') AS lbl WHERE lbl = ANY("+addArg(langs)+"::text[]))")
		}
	}

	var builder strings.Builder
	builder.WriteString("SELECT\n    fact.fact_id,\n    fact.scope_id,\n    fact.generation_id,\n    fact.source_system,\n    fact.observed_at,\n    fact.payload\n")
	builder.WriteString("FROM fact_records AS fact\n")
	builder.WriteString("JOIN ingestion_scopes AS scope\n")
	builder.WriteString("  ON scope.scope_id = fact.scope_id\n")
	if filter.GenerationID == "" {
		builder.WriteString(" AND scope.active_generation_id = fact.generation_id\n")
	}
	builder.WriteString("WHERE ")
	builder.WriteString(strings.Join(conditions, "\n  AND "))
	builder.WriteString("\n")
	limit := addArg(filter.Limit)
	offset := addArg(filter.Offset)
	builder.WriteString("ORDER BY fact.observed_at DESC, fact.fact_id ASC\n")
	_, _ = fmt.Fprintf(&builder, "LIMIT %s OFFSET %s\n", limit, offset)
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
	var shared []string
	if filter.RepoID != "" {
		shared = append(shared, "fact.payload->>'repo_id' = "+addArg(filter.RepoID))
	}
	if len(filter.SourceKinds) > 0 {
		placeholders := make([]string, 0, len(filter.SourceKinds))
		for _, kind := range filter.SourceKinds {
			placeholders = append(placeholders, addArg(string(kind)))
		}
		shared = append(shared, "fact.payload->>'source_kind' IN ("+strings.Join(placeholders, ", ")+")")
	}
	if len(filter.Languages) > 0 {
		langs := make([]string, 0, len(filter.Languages))
		for _, lang := range filter.Languages {
			if lang != "" {
				langs = append(langs, "language:"+lang)
			}
		}
		if len(langs) > 0 {
			shared = append(shared, "EXISTS (SELECT 1 FROM jsonb_array_elements_text(fact.payload->'document'->'Labels') AS lbl WHERE lbl = ANY("+addArg(langs)+"::text[]))")
		}
	}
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
		touchedClause = fmt.Sprintf("\n      AND NOT (COALESCE(NULLIF(regexp_replace(TRIM(fact.payload->'document'->>'Path'), '^\\./+', ''), ''), '') = ANY(%s::text[]))", touchedArg)
	}

	var builder strings.Builder
	builder.WriteString("WITH delta_override AS (\n")
	builder.WriteString("    SELECT\n")
	builder.WriteString("        stable_fact_key,\n")
	builder.WriteString("        COALESCE(NULLIF(payload->'document'->>'ID', ''), NULLIF(payload->>'document_id', '')) AS document_id\n")
	builder.WriteString("    FROM fact_records\n")
	builder.WriteString("    WHERE scope_id = $2\n")
	builder.WriteString("      AND generation_id = $3\n")
	builder.WriteString("      AND fact_kind = $1\n")
	builder.WriteString("),\n")
	builder.WriteString("effective_docs AS (\n")
	builder.WriteString("    SELECT\n")
	builder.WriteString("        fact.fact_id,\n")
	builder.WriteString("        fact.scope_id,\n")
	builder.WriteString("        fact.generation_id,\n")
	builder.WriteString("        fact.source_system,\n")
	builder.WriteString("        fact.observed_at,\n")
	builder.WriteString("        fact.payload\n")
	builder.WriteString("    FROM fact_records AS fact\n")
	builder.WriteString("    WHERE fact.fact_kind = $1\n")
	builder.WriteString("      AND fact.is_tombstone = false\n")
	builder.WriteString("      AND fact.scope_id = $2\n")
	builder.WriteString("      AND fact.generation_id = $3")
	builder.WriteString(sharedClause)
	builder.WriteString("\n    UNION ALL\n")
	builder.WriteString("    SELECT\n")
	builder.WriteString("        fact.fact_id,\n")
	builder.WriteString("        fact.scope_id,\n")
	builder.WriteString("        fact.generation_id,\n")
	builder.WriteString("        fact.source_system,\n")
	builder.WriteString("        fact.observed_at,\n")
	builder.WriteString("        fact.payload\n")
	builder.WriteString("    FROM fact_records AS fact\n")
	builder.WriteString("    WHERE fact.fact_kind = $1\n")
	builder.WriteString("      AND fact.is_tombstone = false\n")
	builder.WriteString("      AND fact.scope_id = $2\n")
	builder.WriteString("      AND fact.generation_id = $4")
	builder.WriteString(sharedClause)
	builder.WriteString("\n      AND NOT EXISTS (\n")
	builder.WriteString("          SELECT 1\n")
	builder.WriteString("          FROM delta_override AS ov\n")
	builder.WriteString("          WHERE ov.stable_fact_key <> ''\n")
	builder.WriteString("            AND ov.stable_fact_key = fact.stable_fact_key\n")
	builder.WriteString("      )\n")
	builder.WriteString("      AND NOT EXISTS (\n")
	builder.WriteString("          SELECT 1\n")
	builder.WriteString("          FROM delta_override AS ov\n")
	builder.WriteString("          WHERE ov.document_id IS NOT NULL\n")
	builder.WriteString("            AND ov.document_id = COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', ''))\n")
	builder.WriteString("      )")
	builder.WriteString(touchedClause)
	builder.WriteString("\n)\n")
	builder.WriteString("SELECT\n")
	builder.WriteString("    fact_id,\n")
	builder.WriteString("    scope_id,\n")
	builder.WriteString("    generation_id,\n")
	builder.WriteString("    source_system,\n")
	builder.WriteString("    observed_at,\n")
	builder.WriteString("    payload\n")
	builder.WriteString("FROM effective_docs\n")
	builder.WriteString("ORDER BY observed_at DESC, fact_id ASC\n")
	_, _ = fmt.Fprintf(&builder, "LIMIT %s OFFSET %s\n", limit, offset)
	return builder.String(), args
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
