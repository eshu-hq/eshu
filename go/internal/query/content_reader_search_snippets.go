// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// snippetReReadTimeout bounds the shape-B keyed snippet re-read (05a
// amendment): one second is ~100x the shim's 8.99 ms p95 at limit 200, so a
// trip means genuinely pathological rows, and the page still serves without
// snippets instead of eating the request budget.
const snippetReReadTimeout = time.Second

// searchFileContentScoped executes a bounded file-content query using a fixed
// WHERE fragment selected by the caller.
func (cr *ContentReader) searchFileContentScoped(
	ctx context.Context,
	operation string,
	pattern string,
	where string,
	args []any,
	limit int,
	offset int,
) (results []FileContent, err error) {
	start := time.Now()
	patternClass := scopedSearchPatternClass(pattern)
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", operation),
			attribute.String("db.sql.table", "content_files"),
		),
	)
	defer span.End()
	defer func() {
		recordScopedSearch(ctx, cr.instruments, cr.unscoped.logger, span, operation, scopedSearchScopeClass(operation), patternClass, start, len(results), err, limit, offset)
	}()

	rawPatternArg := len(args) + 1
	limitArg := len(args) + 2
	offsetArg := len(args) + 3
	// Assembled from fileContentScopedQuery so the serving statement cannot
	// drift from the builder the derivation guard pins. The raw pattern
	// rides its own bind (position is literal); the WHERE fragment binds the
	// escaped LIKE literal (#10604).
	query := fileContentScopedQuery(where, rawPatternArg, limitArg, offsetArg)
	args = append(args, pattern, limit, offset)
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		err = contentSubstringIndexReadError(err)
		span.RecordError(err)
		return nil, fmt.Errorf("search paged file content: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var file FileContent
		var snippet sql.NullString
		var line sql.NullInt64
		if err := rows.Scan(&file.RepoID, &file.RelativePath, &file.CommitSHA, &file.Content,
			&file.ContentHash, &file.LineCount, &file.Language, &file.ArtifactType,
			&snippet, &line); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("scan paged file search result: %w", err)
		}
		// NULLs stay zero-valued (omitted on the wire): exact or absent,
		// never approximate.
		if snippet.Valid {
			file.MatchSnippet = snippet.String
		}
		if line.Valid {
			file.MatchLine = int(line.Int64)
		}
		results = append(results, file)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return results, err
	}
	return results, nil
}

// snippetReReadQuery builds the shape-B enrichment statement for n hit keys:
// the same snippet/line derivation as the scoped path, keyed by the exact
// (repo_id, relative_path, content_hash) triple. A row purged or rewritten
// between the walk and the re-read matches nothing and keeps its zero
// fields. patternArg is the 1-based position of the single raw-pattern bind
// after the 3n key binds.
func snippetReReadQuery(n int, patternArg int) string {
	tuples := make([]string, 0, n)
	for i := 0; i < n; i++ {
		base := i*3 + 1
		tuples = append(tuples, fmt.Sprintf("($%d,$%d,$%d)", base, base+1, base+2))
	}
	// #nosec G201 -- the tuple list is positional placeholders and patternArg is an integer; the pattern itself stays a bind
	return fmt.Sprintf(`
		SELECT repo_id, relative_path,
		       CASE WHEN spos.pos = 0 THEN NULL
		            ELSE substring(content FROM greatest(spos.pos - 40, 1) FOR 120) END AS match_snippet,
		       CASE WHEN spos.pos = 0 OR spos.pos - 1 > %d THEN NULL
		            ELSE (1 + (length(shead.head) - length(replace(shead.head, chr(10), '')))) END AS match_line
		FROM content_files,
		     LATERAL (SELECT position(lower($%d) IN content_lower) AS pos) AS spos,
		     LATERAL (SELECT substring(content_lower FROM 1 FOR greatest(spos.pos - 1, 0)) AS head) AS shead
		WHERE (repo_id, relative_path, content_hash) IN (%s)
	`, snippetMaxMatchLinePrefix, patternArg, strings.Join(tuples, ","))
}

// enrichFileSnippets fills match snippets and lines for unscoped walk hits
// in place (shape B, 05a amendment): one bounded keyed re-read under its own
// statement timeout. Best-effort by contract: a timeout, a stale key, or any
// re-read error leaves the row in place with both fields omitted, never
// fails the search, and never reorders the page.
func (cr *ContentReader) enrichFileSnippets(ctx context.Context, pattern string, files []querycontract.FileContent) {
	cr.enrichFileSnippetsWithTimeout(ctx, pattern, files, snippetReReadTimeout)
}

// enrichFileSnippetsWithTimeout is the timeout-injectable seam of
// enrichFileSnippets; production always passes snippetReReadTimeout.
func (cr *ContentReader) enrichFileSnippetsWithTimeout(ctx context.Context, pattern string, files []querycontract.FileContent, timeout time.Duration) {
	if len(files) == 0 {
		return
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "search_file_content_snippet_enrich"),
			attribute.String("db.sql.table", "content_files"),
		),
	)
	defer span.End()

	enriched, timedOut, runErr := cr.runSnippetReRead(ctx, pattern, files, timeout)
	// The pattern never enters a span attribute, span event, label, or log
	// line: spans record only counts, timeout classification, and (on
	// non-timeout errors) the closed error_class plus validated SQLSTATE;
	// warnings log the same redacted fields.
	span.SetAttributes(
		attribute.Int("search.snippet_rows", len(files)),
		attribute.Int("search.snippet_enriched", enriched),
		attribute.Bool("search.snippet_timeout", timedOut),
	)
	if runErr != nil && !timedOut {
		errClass, sqlstate := classifySnippetReReadError(runErr)
		spanAttrs := []attribute.KeyValue{
			attribute.String("search.snippet_error_class", errClass),
		}
		if sqlstate != "" {
			spanAttrs = append(spanAttrs, attribute.String("search.snippet_sqlstate", sqlstate))
		}
		span.SetAttributes(spanAttrs...)
		// Raw driver errors can quote bound request parameters (such as
		// pattern), so both the span exception event and the degradation
		// warning record only the closed error_class (and validated
		// SQLSTATE), never runErr.Error().
		span.RecordError(errors.New("snippet re-read degraded: " + errClass))
		// Operator-visible signal: the span alone does not page anyone at
		// 3 AM, and omission here is silent by contract.
		logger := cr.unscoped.logger
		if logger == nil {
			logger = slog.Default()
		}
		attrs := []slog.Attr{
			slog.Int("snippet_rows", len(files)),
			slog.Int("snippet_enriched", enriched),
			slog.String("error_class", errClass),
		}
		if sqlstate != "" {
			attrs = append(attrs, slog.String("sqlstate", sqlstate))
		}
		logger.LogAttrs(ctx, slog.LevelWarn, "search snippet enrichment degraded to omission", attrs...)
	}
}

// runSnippetReRead executes one transaction-local keyed re-read and applies
// the hits to files. It reports how many rows it enriched, whether the
// re-read ended on a statement timeout, and any non-timeout error for the
// caller to classify and record (redacted) on the span and log. Every error
// path keeps the input rows untouched: degradation is omission, never a
// failed search.
func (cr *ContentReader) runSnippetReRead(ctx context.Context, pattern string, files []querycontract.FileContent, timeout time.Duration) (enriched int, timedOut bool, runErr error) {
	tx, err := cr.db.BeginReadOnlySnapshot(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Transaction-local, mirroring the unscoped walk's setTimeoutSQL: the
	// ROLLBACK above reverts it, so the session timeout never leaks.
	var applied string
	if err := tx.QueryRowContext(ctx, `SELECT set_config('statement_timeout', $1, true)`,
		fmt.Sprintf("%dms", max(timeout, time.Millisecond).Milliseconds())).Scan(&applied); err != nil {
		return 0, false, err
	}

	args := make([]any, 0, len(files)*3+1)
	for _, file := range files {
		args = append(args, file.RepoID, file.RelativePath, file.ContentHash)
	}
	args = append(args, pattern)
	query := snippetReReadQuery(len(files), len(args))
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, isStatementTimeout(err), err
	}
	defer func() { _ = rows.Close() }()

	byKey := make(map[string]int, len(files))
	for i := range files {
		byKey[files[i].RepoID+"\x1f"+files[i].RelativePath] = i
	}
	for rows.Next() {
		var repoID, relativePath string
		var snippet sql.NullString
		var line sql.NullInt64
		if err := rows.Scan(&repoID, &relativePath, &snippet, &line); err != nil {
			return enriched, false, err
		}
		index, ok := byKey[repoID+"\x1f"+relativePath]
		if !ok {
			continue
		}
		if snippet.Valid {
			files[index].MatchSnippet = snippet.String
			enriched++
		}
		if line.Valid {
			files[index].MatchLine = int(line.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		return enriched, isStatementTimeout(err), err
	}
	return enriched, false, nil
}

// isStatementTimeout reports whether err is a server-side statement
// cancellation (SQLSTATE 57014), the same classification the unscoped walk
// uses for its budget accounting.
func isStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

// classifySnippetReReadError maps a snippet re-read error onto a closed
// error_class vocabulary plus an optional validated 5-character SQLSTATE so
// degradation spans and warnings never echo raw driver error text or bound
// patterns.
func classifySnippetReReadError(err error) (errorClass, sqlstate string) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline", ""
	case errors.Is(err, context.Canceled):
		return "context_canceled", ""
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if isSQLState(pgErr.Code) {
			return "postgres_error", pgErr.Code
		}
		return "postgres_error", ""
	}
	switch {
	case errors.Is(err, sql.ErrConnDone):
		return "sql_conn_done", ""
	case errors.Is(err, sql.ErrTxDone):
		return "sql_tx_done", ""
	default:
		return "store_error", ""
	}
}

func isSQLState(code string) bool {
	if len(code) != 5 {
		return false
	}
	for i := range len(code) {
		c := code[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isUpper && !isLower {
			return false
		}
	}
	return true
}

var (
	_ querycontract.GroupedFileSearcher   = (*ContentReader)(nil)
	_ querycontract.UnorderedFileSearcher = (*ContentReader)(nil)
)

func (cr *ContentReader) resolveUnscopedSearcher(budgetMS int) (*unscoped.Searcher, error) {
	budget := cr.unscoped.budget
	if budgetMS != 0 {
		if budgetMS < int(unscoped.MinBudget.Milliseconds()) || budgetMS > int(unscoped.MaxBudget.Milliseconds()) {
			return nil, fmt.Errorf("budget_ms must be between 100 and 10000")
		}
		budget = time.Duration(budgetMS) * time.Millisecond
	}
	return &unscoped.Searcher{
		Store:       cr.db,
		Budget:      budget,
		Tracer:      cr.tracer,
		Instruments: cr.instruments,
		Logger:      cr.unscoped.logger,
	}, nil
}

// SearchFilesGrouped returns matching file counts aggregated by repo_id ordered
// by match_count DESC, repo_id ASC. An empty repoIDs slice searches across all
// repositories under the configured unscoped work budget. Returned buckets are
// best-effort enriched with repo_name from ingestion_scopes.
func (cr *ContentReader) SearchFilesGrouped(
	ctx context.Context,
	repoIDs []string,
	pattern string,
	limit, offset, budgetMS int,
	includeLockfiles bool,
	language, pathPrefix string,
) (querycontract.FileSearchGroupPage, error) {
	searcher, err := cr.resolveUnscopedSearcher(budgetMS)
	if err != nil {
		return querycontract.FileSearchGroupPage{}, err
	}
	var page querycontract.FileSearchGroupPage
	if len(repoIDs) > 0 {
		page, err = cr.searchFilesGroupedScoped(ctx, repoIDs, pattern, limit, offset, includeLockfiles, language, pathPrefix)
		if err != nil {
			return querycontract.FileSearchGroupPage{}, err
		}
	} else {
		page, err = searcher.SearchGroupedWithOptions(ctx, pattern, limit, offset, unscoped.SearchOptions{IncludeLockfiles: includeLockfiles, Language: language, PathPrefix: pathPrefix})
		if err != nil {
			return querycontract.FileSearchGroupPage{}, contentSubstringIndexReadError(err)
		}
	}
	cr.enrichGroupedRepoNames(ctx, page.Groups)
	return page, nil
}

// SearchFilesUnordered executes an unscoped file-content search without key
// ordering when pattern carries an extractable trigram, falling back safely to
// the ordered walk otherwise, then enriches snippets on the returned slice.
func (cr *ContentReader) SearchFilesUnordered(
	ctx context.Context,
	pattern string,
	limit, budgetMS int,
	includeLockfiles bool,
	language, pathPrefix string,
) (querycontract.FileSearchPage, error) {
	searcher, err := cr.resolveUnscopedSearcher(budgetMS)
	if err != nil {
		return querycontract.FileSearchPage{}, err
	}
	page, err := searcher.SearchUnorderedWithOptions(ctx, pattern, limit, unscoped.SearchOptions{IncludeLockfiles: includeLockfiles, Language: language, PathPrefix: pathPrefix})
	if err != nil {
		return querycontract.FileSearchPage{}, contentSubstringIndexReadError(err)
	}
	cr.enrichFileSnippets(ctx, pattern, page.Files)
	return page, nil
}

func (cr *ContentReader) searchFilesGroupedScoped(
	ctx context.Context,
	repoIDs []string,
	pattern string,
	limit, offset int,
	includeLockfiles bool,
	language, pathPrefix string,
) (page querycontract.FileSearchGroupPage, err error) {
	if limit < 1 {
		return querycontract.FileSearchGroupPage{}, fmt.Errorf("scoped grouped search: limit %d must be at least 1", limit)
	}
	if offset < 0 {
		return querycontract.FileSearchGroupPage{}, fmt.Errorf("scoped grouped search: offset %d must not be negative", offset)
	}
	start := time.Now()
	const operation = "search_file_content_grouped_in_repos"
	scopeClass := "multi"
	if len(repoIDs) == 1 {
		scopeClass = "single"
	}
	patternClass := scopedSearchPatternClass(pattern)
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", operation),
			attribute.String("db.sql.table", "content_files"),
		),
	)
	defer span.End()
	var groups []querycontract.RepoContentMatchGroup
	defer func() {
		recordScopedSearch(ctx, cr.instruments, cr.unscoped.logger, span, operation, scopeClass, patternClass, start, len(groups), err, limit, offset)
	}()

	sourcePred := ""
	if !includeLockfiles {
		sourcePred = "\n		  AND " + migrations.ContentFilesSourceOnlyPredicateSQL("")
	}
	pathPattern := ""
	if pathPrefix != "" {
		pathPattern = querycontract.EscapeLikeLiteral(pathPrefix) + "%"
	}
	groupedScopedSQL := `
		SELECT repo_id, count(*)::bigint AS match_count
		FROM content_files
		WHERE repo_id = ANY(string_to_array($1, E'\x1f'))
		  AND content_lower LIKE '%' || lower($2) || '%'` + sourcePred + `
		  AND ($5 = '' OR coalesce(language, '') = $5)
		  AND ($6 = '' OR relative_path LIKE $6)
		GROUP BY repo_id
		ORDER BY match_count DESC, repo_id ASC
		LIMIT $3::bigint OFFSET $4::bigint
	`
	rows, err := cr.db.QueryContext(ctx, groupedScopedSQL, pgx.QueryExecModeExec, strings.Join(repoIDs, "\x1f"), querycontract.EscapeLikeLiteral(pattern), int64(limit+1), int64(offset), language, pathPattern)
	if err != nil {
		err = contentSubstringIndexReadError(err)
		span.RecordError(err)
		return querycontract.FileSearchGroupPage{}, fmt.Errorf("search grouped file content: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var g querycontract.RepoContentMatchGroup
		if err := rows.Scan(&g.RepoID, &g.MatchCount); err != nil {
			span.RecordError(err)
			return querycontract.FileSearchGroupPage{}, fmt.Errorf("scan grouped file search result: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return querycontract.FileSearchGroupPage{}, err
	}
	more := len(groups) > limit
	if more {
		groups = groups[:limit]
	}
	if groups == nil {
		groups = []querycontract.RepoContentMatchGroup{}
	}
	return querycontract.FileSearchGroupPage{
		Groups:               groups,
		More:                 more,
		DocumentsNotSearched: 0,
	}, nil
}

func (cr *ContentReader) enrichGroupedRepoNames(ctx context.Context, groups []querycontract.RepoContentMatchGroup) {
	if len(groups) == 0 {
		return
	}
	ids := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if g.RepoID == "" {
			continue
		}
		if _, ok := seen[g.RepoID]; ok {
			continue
		}
		seen[g.RepoID] = struct{}{}
		ids = append(ids, g.RepoID)
	}
	if len(ids) == 0 {
		return
	}
	entries, err := cr.MatchRepositoriesByIDs(ctx, ids)
	if err != nil {
		recordGroupedRepoNameEnrichDegraded(ctx, cr.unscoped.logger, len(groups), len(ids), err)
		return
	}
	names := make(map[string]string, len(entries)*2)
	for _, entry := range entries {
		if entry.Name == "" {
			continue
		}
		if entry.ScopeID != "" {
			names[entry.ScopeID] = entry.Name
		}
		if entry.ID != "" {
			names[entry.ID] = entry.Name
		}
	}
	for i := range groups {
		groups[i].RepoName = names[groups[i].RepoID]
	}
}
