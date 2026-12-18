// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/codetopicparallel"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// SearchFiles chooses the narrowest paged SQL shape for a file-content search.
// Exported (#6060) so the optional-interface type assertion keeps matching
// this method: Go qualifies an unexported method name by its declaring
// package for interface satisfaction, so an unexported searchFiles here
// would silently stop satisfying querycontract.PagedContentSearcher -- no
// compile error, just a silent fallback to the slower per-request search
// path. The parameters are decomposed primitives (rather than the handler's
// unexported request type) for the same reason: an unexported parameter type
// cannot be named from the contentread package that asserts the interface
// since the lane-B1 move, so sharing the request type would break
// satisfaction the same silent way.
func (cr *ContentReader) SearchFiles(ctx context.Context, repoID string, repoIDs []string, pattern string, limit, offset int) ([]FileContent, error) {
	if len(repoIDs) > 1 {
		return cr.searchFileContentInRepos(ctx, repoIDs, pattern, limit, offset)
	}
	if repoID == "" && len(repoIDs) == 1 {
		repoID = repoIDs[0]
	}
	if repoID != "" {
		return cr.searchFileContentPage(ctx, repoID, pattern, limit, offset)
	}
	page, err := cr.SearchFilesUnscoped(ctx, pattern, limit, offset, "", "", 0, "", "")
	if err != nil {
		return nil, err
	}
	if page.Partial != nil {
		return nil, fmt.Errorf("%w: reason %s after %d ms", ErrUnscopedSearchPartial, page.Partial.Reason, page.Partial.ElapsedMS)
	}
	return page.Files, nil
}

// ErrUnscopedSearchPartial reports that an unscoped file search ended at its
// work budget. The paged seam SearchFiles cannot carry the partial envelope,
// so it fails loudly instead of returning rows that look complete; callers
// that can present a partial page use SearchFilesUnscoped.
var ErrUnscopedSearchPartial = errors.New("unscoped file search ended at its work budget")

// unscopedSettings configures the budgeted unscoped file search (#7730). The
// zero value means unscoped.DefaultBudget and slog.Default().
type unscopedSettings struct {
	budget time.Duration
	logger *slog.Logger
}

// The handler looks querycontract.UnscopedFileSearcher up by type assertion; a
// reader that stopped satisfying it would route every unscoped search to the
// paged seam, which cannot carry the partial envelope. This line fails the
// build instead.
var _ querycontract.UnscopedFileSearcher = (*ContentReader)(nil)

// WithUnscopedSearch sets the work budget of unscoped searches and the logger
// used for unscoped partial, snippet degradation, and scoped deadline
// warnings. A zero budget keeps unscoped.DefaultBudget and a nil logger keeps
// slog.Default().
func (cr *ContentReader) WithUnscopedSearch(budget time.Duration, logger *slog.Logger) *ContentReader {
	cr.unscoped = unscopedSettings{budget: budget, logger: logger}
	return cr
}

// SearchFilesUnscoped answers a file-content search with no repository filter
// inside a work budget (#7730): a key-ordered probe and continuation, then a
// bounded trigram tail, then an explicit partial page with a resume cursor
// when the budget runs out. Exported, with decomposed primitive parameters,
// for the same #6060 interface-export reason as SearchFiles. A zero budgetMS
// uses the configured default; nonzero values must be between 100 and 10000
// milliseconds.
func (cr *ContentReader) SearchFilesUnscoped(
	ctx context.Context,
	pattern string,
	limit, offset int,
	cursorRepoID, cursorPath string,
	budgetMS int,
	language, pathPrefix string,
) (querycontract.FileSearchPage, error) {
	searcher, err := cr.resolveUnscopedSearcher(budgetMS)
	if err != nil {
		return querycontract.FileSearchPage{}, err
	}
	page, err := searcher.SearchWithOptions(ctx, pattern, limit, offset, querycontract.SearchCursor{
		RepoID:       cursorRepoID,
		RelativePath: cursorPath,
	}, unscoped.SearchOptions{Language: language, PathPrefix: pathPrefix})
	if err != nil {
		return querycontract.FileSearchPage{}, contentSubstringIndexReadError(err)
	}
	// Shape-B enrichment (05a amendment): the walk is unchanged (its proofs
	// still hold byte-for-byte), then one bounded keyed re-read derives
	// snippets for at most limit+1 hits. Best-effort: rows the re-read
	// misses keep their zero fields and the complete/partial outcome stands.
	cr.enrichFileSnippets(ctx, pattern, page.Files)
	return page, nil
}

// SearchEntities chooses the narrowest paged SQL shape for an entity-content
// search. Exported for the same #6060 interface-export reason as SearchFiles
// above.
func (cr *ContentReader) SearchEntities(ctx context.Context, repoID string, repoIDs []string, pattern string, limit, offset int) ([]EntityContent, error) {
	if len(repoIDs) > 1 {
		return cr.searchEntityContentInRepos(ctx, repoIDs, pattern, limit, offset)
	}
	if repoID == "" && len(repoIDs) == 1 {
		repoID = repoIDs[0]
	}
	if repoID != "" {
		return cr.searchEntityContentPage(ctx, repoID, pattern, limit, offset)
	}
	page, err := cr.SearchEntitiesUnscoped(ctx, pattern, limit, offset, querycontract.SearchCursor{}, 0, false, false)
	if err != nil {
		return nil, err
	}
	if page.Partial != nil {
		return nil, fmt.Errorf("%w: reason %s after %d ms", ErrUnscopedEntitySearchPartial, page.Partial.Reason, page.Partial.ElapsedMS)
	}
	return page.Entities, nil
}

// ErrUnscopedEntitySearchPartial reports that an unscoped entity search ended
// at its work budget. The paged seam SearchEntities cannot carry the partial
// envelope, so it fails loudly instead of returning rows that look complete;
// callers that can present a partial page use SearchEntitiesUnscoped.
var ErrUnscopedEntitySearchPartial = errors.New("unscoped entity search ended at its work budget")

// The handler looks querycontract.UnscopedEntitySearcher up by type assertion;
// a reader that stopped satisfying it would route every unscoped search to the
// paged seam, which cannot carry the partial envelope. This line fails the
// build instead.
var _ querycontract.UnscopedEntitySearcher = (*ContentReader)(nil)

// SearchEntitiesUnscoped answers an entity-content search with no repository
// filter inside a work budget (#7730): a key-ordered probe and continuation,
// then a bounded trigram tail, then an explicit partial page with a resume
// cursor when the budget runs out. Exported, with decomposed primitive
// parameters, for the same #6060 interface-export reason as SearchFiles.
// limit is the page size; the walk reads its own look-ahead row. cursor, when
// non-zero, starts the walk strictly after that entity key.
func (cr *ContentReader) SearchEntitiesUnscoped(
	ctx context.Context,
	pattern string,
	limit, offset int,
	cursor querycontract.SearchCursor,
	budgetMS int,
	includeLockfiles bool,
	unordered bool,
) (querycontract.EntitySearchPage, error) {
	searcher, err := cr.resolveUnscopedSearcher(budgetMS)
	if err != nil {
		return querycontract.EntitySearchPage{}, err
	}
	opts := unscoped.SearchOptions{IncludeLockfiles: includeLockfiles}
	var raw unscoped.EntityPage
	if unordered {
		raw, err = searcher.SearchEntitiesUnordered(ctx, pattern, limit, opts)
	} else {
		raw, err = searcher.SearchEntitiesWithOptions(ctx, pattern, limit, offset, cursor, opts)
	}
	if err != nil {
		return querycontract.EntitySearchPage{}, contentSubstringIndexReadError(err)
	}
	entities := make([]EntityContent, 0, len(raw.Hits))
	for _, hit := range raw.Hits {
		entity := hit.Entity
		metadata, err := decodeEntityMetadata(hit.MetadataRaw)
		if err != nil {
			return querycontract.EntitySearchPage{}, fmt.Errorf("decode unscoped entity metadata: %w", err)
		}
		entity.Metadata = metadata
		entities = append(entities, entity)
	}
	return querycontract.EntitySearchPage{
		Entities: entities,
		More:     raw.More,
		Partial:  raw.Partial,
	}, nil
}

// fileContentSingleScopeWhere returns the shipped single-repository WHERE
// fragment for the scoped file-content search (#7930). argRepo and argPattern
// are the 1-based bind positions of the repository id and the substring
// pattern. The content predicate is intentionally identical to the multi-scope
// fragment so single legs and the multi statement share one selectivity shape.
func fileContentSingleScopeWhere(argRepo, argPattern int) string {
	return fmt.Sprintf("repo_id = $%d AND content ILIKE '%%' || $%d || '%%'", argRepo, argPattern)
}

// fileContentMultiScopeWhere returns the shipped repository-set WHERE fragment
// for the scoped file-content search (#7930). Repository ids travel as one
// unit-separator-joined bind value; ANY over an empty array matches no row, so
// an empty grant reads nothing without a separate short-circuit.
func fileContentMultiScopeWhere(argIDs, argPattern int) string {
	return fmt.Sprintf("repo_id = ANY(string_to_array($%d, E'\\x1f')) AND content ILIKE '%%' || $%d || '%%'", argIDs, argPattern)
}

// snippetMaxMatchLinePrefix bounds the line derivation: a match starting
// past 1M characters ships its snippet but omits the line (05a amendment),
// so one pathological file cannot eat the search budget scanning newlines.
const snippetMaxMatchLinePrefix = 1000000

// fileContentScopedQuery assembles the shipped scoped file-content statement
// (#7930, #10607): the fixed 8-column handle SELECT plus the first-match
// snippet and line, the caller-chosen WHERE fragment, key-order pagination,
// and bound LIMIT/OFFSET positions. The snippet anchors on the RAW pattern
// (rawPatternArg): position() is literal, while the WHERE predicate binds
// the escaped LIKE literal (#10604) — the two binds must not be shared.
// pos=0 rows (predicate hit, no literal anchor) omit both fields instead of
// erroring; matches past snippetMaxMatchLinePrefix omit the line. Probes and
// oracles derive their SQL from this builder, never from a copied literal, so
// a drift in the shipped text fails their prefix guards instead of testing a
// stale statement. The lateral flattens into the targetlist (no plan-shape
// change, per the 05a shim).
func fileContentScopedQuery(where string, rawPatternArg, limitArg, offsetArg int) string {
	// #nosec G201 -- `where` is a compile-time fragment from fileContentSingleScopeWhere/fileContentMultiScopeWhere; rawPatternArg/limitArg/offsetArg are integers; no user data concatenated into SQL
	return fmt.Sprintf(`
		SELECT repo_id, relative_path, coalesce(commit_sha, ''),
		       '', content_hash, line_count, coalesce(language, ''),
		       coalesce(artifact_type, ''),
		       CASE WHEN spos.pos = 0 THEN NULL
		            ELSE substring(content FROM greatest(spos.pos - 40, 1) FOR 120) END AS match_snippet,
		       CASE WHEN spos.pos = 0 OR spos.pos - 1 > %d THEN NULL
		            ELSE (1 + (length(shead.head) - length(replace(shead.head, chr(10), '')))) END AS match_line
		FROM content_files,
		     LATERAL (SELECT position(lower($%d) IN content_lower) AS pos) AS spos,
		     LATERAL (SELECT substring(content_lower FROM 1 FOR greatest(spos.pos - 1, 0)) AS head) AS shead
		WHERE %s
		ORDER BY repo_id, relative_path
		LIMIT $%d OFFSET $%d
	`, snippetMaxMatchLinePrefix, rawPatternArg, where, limitArg, offsetArg)
}

// searchFileContentPage searches one repository with deterministic pagination.
//
// The predicate bind is pre-escaped to a LIKE literal (#10604): the shipped
// predicate has no ESCAPE clause and Postgres reads backslash as its default
// escape, so that bind is what keeps %, _, and \ literal. The snippet
// position bind stays RAW: the executor appends the unescaped pattern itself,
// because position() is already literal and escaping it would anchor the
// excerpt on the escape characters instead of the match.
func (cr *ContentReader) searchFileContentPage(
	ctx context.Context,
	repoID string,
	pattern string,
	limit int,
	offset int,
) ([]FileContent, error) {
	return cr.searchFileContentScoped(ctx, "search_file_content_page", pattern, fileContentSingleScopeWhere(1, 2), []any{repoID, querycontract.EscapeLikeLiteral(pattern)}, limit, offset)
}

// searchFileContentInRepos searches an explicit repository set with one SQL query.
//
// The predicate bind is pre-escaped to a LIKE literal (#10604) while the
// snippet position bind stays raw; see searchFileContentPage for why the two
// binds differ. The executor appends the raw bind from its pattern argument.
func (cr *ContentReader) searchFileContentInRepos(
	ctx context.Context,
	repoIDs []string,
	pattern string,
	limit int,
	offset int,
) ([]FileContent, error) {
	return cr.searchFileContentScoped(ctx, "search_file_content_in_repos", pattern, fileContentMultiScopeWhere(1, 2), []any{strings.Join(repoIDs, "\x1f"), querycontract.EscapeLikeLiteral(pattern)}, limit, offset)
}

// Scoped-search outcome labels. The context error decides deadline/cancel
// first so client aborts never inflate the deadline rate the #10606
// threshold reads; any other error is error; nil is ok.
const (
	scopedSearchOutcomeOK              = "ok"
	scopedSearchOutcomeError           = "error"
	scopedSearchOutcomeContextDeadline = "context_deadline"
	scopedSearchOutcomeContextCanceled = "context_canceled"
)

// scopedSearchOutcome classifies one finished scoped search from the context
// error and the returned error. ctx.Err() wins over err on purpose: a query
// the deadline (or the caller) ended must read as a deadline (or cancel),
// not as a generic error.
func scopedSearchOutcome(ctx context.Context, err error) string {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return scopedSearchOutcomeContextDeadline
	case context.Canceled:
		return scopedSearchOutcomeContextCanceled
	}
	if err != nil {
		return scopedSearchOutcomeError
	}
	return scopedSearchOutcomeOK
}

// scopedSearchScopeClass maps the scoped operation to its closed scope class.
// Both _page operations read one repository, and _in_repos operations default
// to multi (searchFilesGroupedScoped supplies "single" directly when given a
// single repository).
func scopedSearchScopeClass(operation string) string {
	switch operation {
	case "search_file_content_in_repos", "search_entity_content_in_repos", "search_file_content_grouped_in_repos":
		return "multi"
	default:
		return "single"
	}
}

// scopedSearchPatternClass maps the raw pattern to its closed class for the
// scoped-search labels. Order matters: short (<3 runes) first, then wildcard
// (%, _, \ — retained as a tracer class now that binds are escaped: a hit
// here matches literally), then the walk's trigram classification shared with
// the
// unscoped path, else trigram. The label carries the class only, never the
// pattern text.
func scopedSearchPatternClass(pattern string) string {
	if utf8.RuneCountInString(pattern) < 3 {
		return "short"
	}
	if strings.ContainsAny(pattern, "%_\\") {
		return "wildcard"
	}
	if !unscoped.PatternHasTrigram(pattern) {
		return "no_trigram"
	}
	return "trigram"
}

// recordScopedSearch emits the operator signals for one finished scoped
// search at its chokepoint exit (#10606): the scoped counter and duration
// histogram (labels operation, scope_class, pattern_class, outcome — never
// the pattern text or a repo id), the scoped span attributes, and one WARN
// log on context_deadline only. Nil instruments skip the metrics; telemetry
// failure never fails a search.
func recordScopedSearch(
	ctx context.Context,
	inst *telemetry.Instruments,
	logger *slog.Logger,
	span trace.Span,
	operation, scopeClass, patternClass string,
	start time.Time,
	rows int,
	err error,
	limit, offset int,
) {
	outcome := scopedSearchOutcome(ctx, err)
	elapsed := time.Since(start)
	if span != nil {
		span.SetAttributes(
			attribute.String("search.scope", "scoped"),
			attribute.String("search.pattern_class", patternClass),
			attribute.Int("search.rows_returned", rows),
		)
	}
	if inst != nil {
		// One attribute set shared by both instruments, the same shape as
		// the unscoped recorder beside it.
		attrs := metric.WithAttributes(
			telemetry.AttrOperation(operation),
			telemetry.AttrScopeClass(scopeClass),
			telemetry.AttrPatternClass(patternClass),
			telemetry.AttrOutcome(outcome),
		)
		inst.ContentSearchScoped.Add(ctx, 1, attrs)
		inst.ContentSearchScopedDuration.Record(ctx, elapsed.Seconds(), attrs)
	}
	if outcome == scopedSearchOutcomeContextDeadline {
		if logger == nil {
			logger = slog.Default()
		}
		logger.LogAttrs(ctx, slog.LevelWarn, "scoped_search_context_deadline",
			slog.String("operation", operation),
			slog.String("pattern_class", patternClass),
			slog.Int64("elapsed_ms", elapsed.Milliseconds()),
			slog.Int("limit", limit),
			slog.Int("offset", offset),
		)
	}
}

func codeTopicFilters(req codequery.CodeTopicInvestigationRequest) ([]string, []any, int) {
	filters := make([]string, 0, 3)
	args := make([]any, 0, 3)
	nextArg := 1
	if strings.TrimSpace(req.RepoID) != "" {
		filters = append(filters, fmt.Sprintf("repo_id = $%d", nextArg))
		args = append(args, strings.TrimSpace(req.RepoID))
		nextArg++
	} else {
		filters = append(filters, "eshu_require_content_substring_indexes_ready()")
		// #5167 W3 P1: bind a corpus-wide search to the caller's grant so the
		// LIMIT/OFFSET page is taken from the granted set, not cross-tenant.
		filters, args, nextArg = appendRepositoryGrantFilter(filters, args, nextArg, req.AllowedRepositoryIDs)
	}
	if strings.TrimSpace(req.Language) != "" {
		filters = append(filters, fmt.Sprintf("coalesce(language, '') = $%d", nextArg))
		args = append(args, strings.TrimSpace(req.Language))
		nextArg++
	}
	return filters, args, nextArg
}

func splitCodeTopicTerms(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, "\x1f")
	terms := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			terms = append(terms, part)
		}
	}
	return terms
}

// appendRepositoryGrantFilter binds a corpus-wide content read to the caller's
// granted repository ids at the SQL WHERE (#5167 W3 P1 filter-before-limit).
// Shared by codeTopicFilters, symbolSearchFilters, hardcodedSecretFilters and
// structuralInventoryWhere. Empty is a no-op (unscoped shared/admin callers);
// a grantless SCOPED caller never reaches here (codeContentGrantScope closes
// it first). nextArg must equal len(args)+1; returns the next free index.
func appendRepositoryGrantFilter(filters []string, args []any, nextArg int, allowedRepositoryIDs []string) ([]string, []any, int) {
	if len(allowedRepositoryIDs) == 0 {
		return filters, args, nextArg
	}
	filters = append(filters, fmt.Sprintf("repo_id = ANY($%d)", nextArg))
	args = append(args, array.Of(allowedRepositoryIDs))
	return filters, args, nextArg + 1
}

// recordCodeTopicFallbackReason records on span why a 16-term code-topic read
// took the single-statement path instead of the four-partition shared-snapshot
// path. Only the 16-term shape can run in parallel, so any other term count
// records nothing. The reservation-timeout reason is recorded by the caller,
// which is the only place that sees the reservation error.
func recordCodeTopicFallbackReason(span trace.Span, termCount int, supportsSnapshotSet bool, maxOpenConns int) {
	if termCount != 16 {
		return
	}
	if !supportsSnapshotSet {
		span.SetAttributes(attribute.String("code_topic.parallel_fallback_reason", "snapshot_set_unavailable"))
	} else if maxOpenConns < codetopicparallel.Partitions {
		span.SetAttributes(attribute.String("code_topic.parallel_fallback_reason", "pool_capacity"))
	}
}

func classifyRepoNameEnrichError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "catalog_read_error"
	}
}

// recordGroupedRepoNameEnrichDegraded emits redacted operator signals when
// best-effort repo_name enrichment for grouped file search fails, keeping raw
// driver/SQL error text out of spans and logs.
func recordGroupedRepoNameEnrichDegraded(
	ctx context.Context,
	logger *slog.Logger,
	groupCount, repoIDCount int,
	err error,
) {
	errClass := classifyRepoNameEnrichError(err)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.Bool("eshu.content_search.repo_name_enrich_degraded", true),
		attribute.String("eshu.content_search.repo_name_enrich_error_class", errClass),
	)
	span.AddEvent("query.content_search.repo_name_enrich_degraded", trace.WithAttributes(
		attribute.String("error_class", errClass),
		attribute.Int("group_count", groupCount),
		attribute.Int("repo_id_count", repoIDCount),
	))
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "grouped content search repo_name enrichment degraded",
		slog.String("error_class", errClass),
		slog.Int("group_count", groupCount),
		slog.Int("repo_id_count", repoIDCount),
	)
}
