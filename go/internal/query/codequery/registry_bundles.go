// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	searchBundlesDefaultLimit = 50
	searchBundlesMaxLimit     = 200
	searchBundlesMaxOffset    = 10000
)

// searchBundlesCapability names the registry bundle search surface on both the
// success truth envelope and the error envelope, so envelope-accepting callers
// (the MCP dispatch path sends Accept: application/eshu.envelope+json) get a
// capability-tagged structured result for failures, not a bare error.
const searchBundlesCapability = "platform_impact.context_overview"

// writeSearchBundlesError emits a canonical ResponseEnvelope error when the
// caller accepts the envelope MIME type and a plain error otherwise. #3506:
// the MCP dispatch path recognizes only canonical envelopes; a non-envelope
// 400 there becomes a transport error instead of a structured IsError tool
// result, so bundle validation failures must ride the envelope.
func writeSearchBundlesError(w http.ResponseWriter, r *http.Request, status int, code ErrorCode, message string) {
	if querycontract.AcceptsEnvelope(r) {
		WriteJSON(w, status, ResponseEnvelope{
			Data: nil,
			Error: &ErrorEnvelope{
				Code:       code,
				Message:    message,
				Capability: searchBundlesCapability,
			},
		})
		return
	}
	WriteError(w, status, message)
}

// writeSearchBundlesFailure answers a bundle-search read that
// WriteGraphReadError declined, with the fixed message and the route's
// envelope/plain split: 500 internal_error with err recorded on the request
// span, or 499 when the caller canceled the request.
func writeSearchBundlesFailure(w http.ResponseWriter, r *http.Request, err error, message string) {
	status, errEnv := tracing.ServerFailureEnvelope(r.Context(), err, message, searchBundlesCapability)
	writeSearchBundlesError(w, r, status, errEnv.Code, errEnv.Message)
}

// handleSearchBundles searches the pre-indexed package registry catalog as
// shareable bundle candidates.
//
// #3493: this handler previously ran `MATCH (r:Repository) WHERE r.name
// CONTAINS $query`, which is a repository-name search wearing a
// registry/SBOM-bundle name. A "registry bundle" is pre-indexed dependency or
// library graph content, and the only such pre-indexed, queryable registry
// catalog in the graph is the package registry (`:Package` /
// `:PackageRegistryPackage` identities materialized by the reducer). The
// handler now searches that catalog by package identity (normalized name,
// namespace, or PURL) and optionally scopes to one ecosystem, aligning with the
// list_package_registry_* read surface instead of inventing repo-name truth.
//
// #3506: a search scope is required. The request must supply a non-empty
// `query` or `ecosystem`; an unscoped request is rejected with 400 before any
// graph read. Without this guard a catalog-head request anchored on
// `MATCH (p:Package)` would scan every package and run the version
// `OPTIONAL MATCH`/`count(v)` aggregation across the whole registry before
// applying `LIMIT`, which violates the bounded read contract on large
// registries. Requiring a scope keeps the read bounded by construction.
//
// #5167: a scoped token is admitted and sees only `visibility = 'public'`
// packages (a package with no visibility stays hidden); an empty grant is an
// empty page with no graph call. The read is two statements, an anchor-only
// ordered page and a page-bound version count, because the pinned NornicDB
// ignores the ORDER BY/LIMIT that follow `WITH p, count(v)` (see
// searchRegistryBundlesCypher).
func (h *CodeHandler) handleSearchBundles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query      string `json:"query"`
		Ecosystem  string `json:"ecosystem"`
		UniqueOnly bool   `json:"unique_only"`
		Limit      int    `json:"limit"`
		Offset     int    `json:"offset"`
	}
	if err := ReadJSON(r, &req); err != nil {
		writeSearchBundlesError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
		return
	}
	if req.Offset < 0 {
		writeSearchBundlesError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, "offset must be >= 0")
		return
	}
	if req.Offset > searchBundlesMaxOffset {
		writeSearchBundlesError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, fmt.Sprintf("offset must be <= %d", searchBundlesMaxOffset))
		return
	}

	query := strings.TrimSpace(req.Query)
	ecosystem := strings.TrimSpace(req.Ecosystem)
	if query == "" && ecosystem == "" {
		writeSearchBundlesError(w, r, http.StatusBadRequest, ErrorCodeInvalidArgument, "a non-empty query or ecosystem scope is required")
		return
	}

	limit := req.Limit
	if limit <= 0 {
		limit = searchBundlesDefaultLimit
	}
	if limit > searchBundlesMaxLimit {
		limit = searchBundlesMaxLimit
	}

	// #5167: a scoped caller sees only visibility = 'public' packages, the
	// same gate the package-registry ecosystem browse applies. Package nodes
	// carry no repository key a grant could bind to, so an empty grant is a
	// zero-row page with no graph call and every other grant reads the public
	// subset. An unscoped or all-scope caller reads the whole catalog.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeSearchBundlesPage(w, r, h, nil, limit, req.Offset, false)
		return
	}
	publicOnly := access.Scoped()

	cypher, params := searchRegistryBundlesCypher(query, ecosystem, req.UniqueOnly, publicOnly, limit+1, req.Offset)

	ctx, cancel := context.WithTimeout(r.Context(), cypherQueryTimeout)
	defer cancel()

	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		if WriteGraphReadError(w, r, err, searchBundlesCapability) {
			return
		}
		writeSearchBundlesFailure(w, r, err, bundleSearchFailedMessage)
		return
	}

	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}

	// The anchor statement carries no version count: the pinned NornicDB
	// ignores ORDER BY/LIMIT after `WITH p, count(v)`, so the count is read
	// for the bounded page only, by the registry family's MATCH-only
	// statement, and zero-filled here.
	packageIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		packageIDs = append(packageIDs, StringVal(row, "package_id"))
	}
	counts, err := registry.VersionCountsByPackageID(ctx, h.Neo4j, packageIDs)
	if err != nil {
		if WriteGraphReadError(w, r, err, searchBundlesCapability) {
			return
		}
		writeSearchBundlesFailure(w, r, err, bundleVersionCountFailedMessage)
		return
	}
	for _, row := range rows {
		row["version_count"] = counts[StringVal(row, "package_id")]
	}

	writeSearchBundlesPage(w, r, h, rows, limit, req.Offset, truncated)
}

// writeSearchBundlesPage writes the bundle-search success envelope. rows may
// be nil (an empty page).
func writeSearchBundlesPage(
	w http.ResponseWriter,
	r *http.Request,
	h *CodeHandler,
	rows []map[string]any,
	limit int,
	offset int,
	truncated bool,
) {
	if rows == nil {
		rows = []map[string]any{}
	}
	pageMeta := pagination.OffsetLowerBound(len(rows), limit, offset, truncated, "")
	var nextOffset any
	if truncated && len(rows) > 0 && offset+len(rows) <= searchBundlesMaxOffset {
		nextOffset = offset + len(rows)
	} else if offset+len(rows) > searchBundlesMaxOffset {
		pageMeta.NextArgs = nil
	}
	WriteSuccess(w, r, http.StatusOK, map[string]any{
		"bundles":     rows,
		"count":       len(rows),
		"limit":       limit,
		"offset":      offset,
		"next_offset": nextOffset,
		"pagination":  pageMeta,
		"truncated":   truncated,
	}, BuildTruthEnvelope(h.profile(), searchBundlesCapability, TruthBasisAuthoritativeGraph, "resolved from bounded package registry bundle catalog"))
}

// searchRegistryBundlesCypher builds the bounded, deterministically ordered
// anchor read over the package registry catalog. The match anchors on
// `:Package` identities (which carry the dual `:PackageRegistryPackage` label
// written by the reducer) and filters by case-insensitive substring over the
// package's normalized name, namespace, or PURL. A non-empty ecosystem scopes
// the read to one ecosystem. The caller (handleSearchBundles) requires a
// non-empty query or ecosystem before calling this, so the produced query
// always carries a selective predicate and never scans the whole catalog. The
// query parameter is always bound, never interpolated, so the substring match
// stays injection-safe.
//
// publicOnly adds `p.visibility = 'public'` for a scoped caller, the literal
// the package-registry ecosystem browse
// (packageRegistryPackagesScopedEcosystemCypher) uses: a package whose fact
// carries no visibility is not public, so it stays hidden.
//
// The statement is deliberately anchor-only, with no version count and no
// OPTIONAL MATCH: on the pinned NornicDB, `WITH p, count(v)` makes the
// planner silently drop the trailing ORDER BY and LIMIT (measured: LIMIT 51
// returned all 3000 rows unordered), so version_count is resolved for the
// returned page by registry.VersionCountsByPackageID. ORDER BY and LIMIT sit
// directly on the anchor RETURN, where the pinned build honours them.
func searchRegistryBundlesCypher(query, ecosystem string, uniqueOnly, publicOnly bool, limit int, offset int) (string, map[string]any) {
	params := map[string]any{"limit": limit}

	cypher := `MATCH (p:Package) WHERE p.uid IS NOT NULL`
	if ecosystem != "" {
		cypher += ` AND p.ecosystem = $ecosystem`
		params["ecosystem"] = ecosystem
	}
	if publicOnly {
		cypher += ` AND p.visibility = 'public'`
	}
	if query != "" {
		cypher += ` AND (toLower(coalesce(p.normalized_name, '')) CONTAINS toLower($query)` +
			` OR toLower(coalesce(p.namespace, '')) CONTAINS toLower($query)` +
			` OR toLower(coalesce(p.purl, '')) CONTAINS toLower($query))`
		params["query"] = query
	}

	projection := `RETURN`
	if uniqueOnly {
		projection += ` DISTINCT`
	}
	// An ecosystem-pinned read has one ecosystem, so ordering by it changes no
	// row's position; dropping the key leaves the (ecosystem, name, uid)
	// contract intact and halves the sort cost on the pinned NornicDB
	// (measured 115 -> 69 ms at limit 51, 343 -> 178 ms at limit 201 over 3,000
	// packages, uncached).
	orderBy := `p.ecosystem, p.normalized_name, p.uid`
	if ecosystem != "" {
		orderBy = `p.normalized_name, p.uid`
	}
	skipClause := ""
	if offset > 0 {
		skipClause = "\nSKIP $offset"
		params["offset"] = offset
	}
	cypher += `
` + projection + ` p.uid AS package_id,
       p.normalized_name AS name,
       p.ecosystem AS ecosystem,
       p.registry AS registry,
       p.namespace AS namespace,
       p.purl AS purl
ORDER BY ` + orderBy + skipClause + `
LIMIT $limit`

	return cypher, params
}

func validateCypherOffset(offset int) error {
	if offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	if offset > cypherMaxOffset {
		return fmt.Errorf("offset must be <= %d", cypherMaxOffset)
	}
	return nil
}

// cypherPageShape is what offset paging needs to know about a caller-authored
// statement, read outside string literals, comments, and property names.
type cypherPageShape struct {
	// finalOrderBy is true when ORDER BY follows the statement's last RETURN,
	// so the final rows have a caller-fixed order.
	finalOrderBy bool
	// finalSkip is true when SKIP or OFFSET follows the last RETURN; a second
	// spliced SKIP would be invalid Cypher.
	finalSkip bool
	// union is true for a UNION statement, whose trailing ORDER BY orders
	// only its last branch.
	union bool
}

// scanCypherPageShape walks query keywords with the same trivia and quote
// rules as explicitCypherLimit, so a keyword inside a string, a comment, or a
// backtick identifier, or used as a property name (n.order), never counts.
func scanCypherPageShape(query string) cypherPageShape {
	var (
		shape      cypherPageShape
		afterFinal bool
		prevWord   string
	)
	for i := 0; i < len(query); {
		switch {
		case isCypherSpace(query[i]):
			i++
		case startsCypherLineComment(query, i):
			i = skipCypherLineComment(query, i)
		case startsCypherBlockComment(query, i):
			i = skipCypherBlockComment(query, i)
		case query[i] == '\'' || query[i] == '"' || query[i] == '`':
			i = skipCypherQuoted(query, i)
			prevWord = ""
		case isCypherIdentifierChar(query[i]):
			start := i
			for i < len(query) && isCypherIdentifierChar(query[i]) {
				i++
			}
			if start > 0 && query[start-1] == '.' {
				prevWord = ""
				continue
			}
			word := strings.ToUpper(query[start:i])
			switch word {
			case "RETURN":
				afterFinal = true
				shape.finalOrderBy, shape.finalSkip = false, false
			case "WITH", "UNWIND", "MATCH", "CALL":
				afterFinal = false
				shape.finalOrderBy, shape.finalSkip = false, false
			case "UNION":
				shape.union = true
			case "BY":
				if afterFinal && prevWord == "ORDER" {
					shape.finalOrderBy = true
				}
			case "SKIP", "OFFSET":
				if afterFinal {
					shape.finalSkip = true
				}
			}
			prevWord = word
		default:
			i++
			prevWord = ""
		}
	}
	return shape
}

// pagedCypher bounds a read-only statement with bound and, when offset > 0,
// splices SKIP immediately before the terminal LIMIT the bounder appended.
// pageable reports whether an offset continuation of this statement would be
// served: the bounder appended the terminal LIMIT, the final RETURN carries
// ORDER BY, and the caller wrote no final SKIP and no UNION. A statement that
// is not pageable is refused for offset > 0 instead of silently ignoring the
// offset, paging an unordered result, or emitting a duplicate SKIP; on page 1
// the handler withholds next_offset for it.
func pagedCypher(
	query string,
	requestedLimit int,
	offset int,
	bound func(string, int) (string, int, error),
) (cypher string, limit int, pageable bool, err error) {
	bounded, limit, err := bound(query, requestedLimit)
	if err != nil {
		return "", 0, false, err
	}
	suffix := fmt.Sprintf("\nLIMIT %d", limit+1)
	appended := strings.HasSuffix(bounded, suffix)
	shape := scanCypherPageShape(strings.TrimSuffix(bounded, suffix))
	pageable = appended && shape.finalOrderBy && !shape.finalSkip && !shape.union
	if offset <= 0 {
		return bounded, limit, pageable, nil
	}
	switch {
	case !appended:
		return "", 0, false, fmt.Errorf("offset requires a cypher_query without its own terminal LIMIT; page with limit and offset")
	case shape.finalSkip:
		return "", 0, false, fmt.Errorf("offset cannot be combined with a cypher_query SKIP; page with offset alone")
	case shape.union:
		return "", 0, false, fmt.Errorf("offset requires a cypher_query without UNION; its ORDER BY orders only the last branch")
	case !shape.finalOrderBy:
		return "", 0, false, fmt.Errorf("offset requires a cypher_query with an ORDER BY that has a unique tie-breaker")
	}
	return fmt.Sprintf("%s\nSKIP %d%s", strings.TrimSuffix(bounded, suffix), offset, suffix), limit, true, nil
}

// cypherPagination builds next_offset and the pagination block. A
// continuation is advertised only for a pageable statement inside the offset
// bound, so following next_offset never answers 400.
func cypherPagination(returned, limit, offset int, truncated, pageable bool) (any, pagination.Metadata) {
	pageMeta := pagination.OffsetLowerBound(returned, limit, offset, truncated, "")
	var nextOffset any
	if pageable && truncated && returned > 0 && offset+returned <= cypherMaxOffset {
		nextOffset = offset + returned
	} else {
		pageMeta.NextArgs = nil
	}
	return nextOffset, pageMeta
}
