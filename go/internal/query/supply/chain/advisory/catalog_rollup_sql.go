// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// RollupReadEnv controls whether GET /api/v0/supply-chain/advisories reads
	// from the precomputed advisory_catalog_rollup table once its backfill is
	// complete (#11492). Defaults to true when unset; set to false/0/no/off to
	// force live catalog queries without touching rollup state.
	RollupReadEnv = "ESHU_ADVISORY_CATALOG_ROLLUP_READ_ENABLED"

	// CatalogReadRouteRollup means the request was served from
	// advisory_catalog_rollup.
	CatalogReadRouteRollup = "rollup"
	// CatalogReadRouteLiveFallback means rollup reading is enabled but
	// advisory_catalog_rollup_state is missing or not ready for this binary's
	// contract version, so the request fell back to the live catalog query.
	CatalogReadRouteLiveFallback = "live_fallback"
	// CatalogReadRouteLiveForced means rollup reading is disabled by
	// configuration or constructor wiring, so the request ran the live query
	// directly.
	CatalogReadRouteLiveForced = "live_forced"

	// CatalogReadRouteSpanAttr is the span attribute recording which catalog
	// read route served SpanQueryAdvisoryCatalog.
	CatalogReadRouteSpanAttr = "read_route"
)

// RollupReadEnabled parses ESHU_ADVISORY_CATALOG_ROLLUP_READ_ENABLED, defaulting
// to true when unset or blank.
func RollupReadEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	default:
		return true
	}
}

const rollupSelectColumnsSQL = `SELECT
    r.advisory_key,
    r.cvss_score,
    r.severity_label,
    r.cve_id,
    r.ghsa_id,
    r.published_at,
    r.sources,
    r.ecosystems,
    r.package_ids,
    r.kev`

// BuildCatalogRollupQuery builds the parameterized SQL and bind arguments for a
// CatalogFilter against advisory_catalog_rollup.
//
// Only active filters emit WHERE predicates, eliminating "$X = ” OR" and
// "$X = FALSE OR" barriers so PostgreSQL generic plans (pgx's default
// QueryExecModeCacheStatement after five executions) keep every intended
// B-tree, partial, and GIN index engaged.
//
// For plain ASCII prefix queries (no SQL LIKE wildcards %, _, or \), the four
// prefix arms use text_pattern_ops range bounds (~>=~ and ~<~) so even
// plan_cache_mode = force_generic_plan executes Index / Index Only Scans across
// advisory_catalog_rollup_key_prefix_idx, _cve_prefix_idx, _ghsa_prefix_idx,
// and advisory_catalog_rollup_packages_token_idx. Wildcard or non-ASCII queries
// use LIKE UPPER($n) || '%' / LIKE LOWER($n) || '%' to preserve byte-identical
// parity with ListCatalogQuery.
func BuildCatalogRollupQuery(filter CatalogFilter) (string, []any) {
	filter = NormalizeCatalogFilter(filter)

	args := make([]any, 0, 8)
	nextParam := func(val any) string {
		args = append(args, val)
		return fmt.Sprintf("$%d", len(args))
	}

	var b strings.Builder
	useMaterializedEco := filter.Query == "" && filter.Ecosystem != ""
	if filter.Query != "" {
		if upperLo, upperHi, lowerLo, lowerHi, ok := asciiPrefixBounds(filter.Query); ok {
			pUpperLo := nextParam(upperLo)
			pUpperHi := nextParam(upperHi)
			pLowerLo := nextParam(lowerLo)
			pLowerHi := nextParam(lowerHi)
			fmt.Fprintf(&b, `WITH prefix_keys AS (
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.advisory_key ~>=~ %s AND k.advisory_key ~<~ %s
    UNION
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.cve_id IS NOT NULL
      AND UPPER(k.cve_id) ~>=~ %s AND UPPER(k.cve_id) ~<~ %s
    UNION
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.ghsa_id IS NOT NULL
      AND UPPER(k.ghsa_id) ~>=~ %s AND UPPER(k.ghsa_id) ~<~ %s
    UNION
    SELECT p.advisory_key
    FROM advisory_catalog_rollup_packages AS p
    WHERE p.token_lower ~>=~ %s AND p.token_lower ~<~ %s
)
`, pUpperLo, pUpperHi, pUpperLo, pUpperHi, pUpperLo, pUpperHi, pLowerLo, pLowerHi)
		} else {
			pQuery := nextParam(filter.Query)
			fmt.Fprintf(&b, `WITH prefix_keys AS (
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.advisory_key LIKE UPPER(%s) || '%%'
    UNION
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.cve_id IS NOT NULL
      AND UPPER(k.cve_id) LIKE UPPER(%s) || '%%'
    UNION
    SELECT k.advisory_key
    FROM advisory_catalog_rollup AS k
    WHERE k.ghsa_id IS NOT NULL
      AND UPPER(k.ghsa_id) LIKE UPPER(%s) || '%%'
    UNION
    SELECT p.advisory_key
    FROM advisory_catalog_rollup_packages AS p
    WHERE p.token_lower LIKE LOWER(%s) || '%%'
)
`, pQuery, pQuery, pQuery, pQuery)
		}
		b.WriteString(rollupSelectColumnsSQL)
		b.WriteString("\nFROM prefix_keys AS pk\nJOIN advisory_catalog_rollup AS r\n  ON r.advisory_key = pk.advisory_key")
	} else if useMaterializedEco {
		// Materialize the GIN-indexed ecosystem filter before ORDER BY/LIMIT so
		// generic plans (where LIMIT $n estimates 10% of rows) never abandon
		// advisory_catalog_rollup_ecosystems_gin_idx for a full scan of
		// advisory_catalog_rollup_order_idx on rare ecosystems.
		b.WriteString("WITH eco_matches AS MATERIALIZED (\n")
		b.WriteString(rollupSelectColumnsSQL)
		b.WriteString("\nFROM advisory_catalog_rollup AS r")
	} else {
		b.WriteString(rollupSelectColumnsSQL)
		b.WriteString("\nFROM advisory_catalog_rollup AS r")
	}

	where := make([]string, 0, 4)
	if filter.Severity != "" {
		pSev := nextParam(filter.Severity)
		where = append(where, fmt.Sprintf("r.severity_label IS NOT NULL AND LOWER(r.severity_label) = LOWER(%s)", pSev))
	}
	if filter.Ecosystem != "" {
		pEco := nextParam(filter.Ecosystem)
		where = append(where, fmt.Sprintf(`r.ecosystems @> ARRAY[LOWER((%s) COLLATE "C") COLLATE "default"]::text[]`, pEco))
	}
	if filter.KEVOnly {
		where = append(where, "r.kev = TRUE")
	}
	if filter.AfterKey != "" {
		pCVSS := nextParam(filter.AfterCVSS)
		pKey := nextParam(filter.AfterKey)
		where = append(where, fmt.Sprintf("r.cvss_score <= %s::numeric AND (r.cvss_score < %s::numeric OR r.advisory_key > %s)", pCVSS, pCVSS, pKey))
	}
	if len(where) > 0 {
		b.WriteString("\nWHERE ")
		b.WriteString(strings.Join(where, "\n  AND "))
	}

	if useMaterializedEco {
		b.WriteString("\n)\n")
		b.WriteString(rollupSelectColumnsSQL)
		b.WriteString("\nFROM eco_matches AS r")
	}

	pLimit := nextParam(filter.Limit)
	fmt.Fprintf(&b, "\nORDER BY r.cvss_score DESC, r.advisory_key ASC\nLIMIT %s", pLimit)
	return b.String(), args
}

func asciiPrefixBounds(raw string) (upperLo, upperHi, lowerLo, lowerHi string, ok bool) {
	if raw == "" || strings.ContainsAny(raw, "%_\\") || !isASCII(raw) {
		return "", "", "", "", false
	}
	upperLo = strings.ToUpper(raw)
	upperHi, ok = prefixUpperBound(upperLo)
	if !ok {
		return "", "", "", "", false
	}
	lowerLo = strings.ToLower(raw)
	lowerHi, ok = prefixUpperBound(lowerLo)
	if !ok {
		return "", "", "", "", false
	}
	return upperLo, upperHi, lowerLo, lowerHi, true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// prefixUpperBound returns the tightest valid UTF-8 string strictly greater
// than every string starting with prefix under PostgreSQL text_pattern_ops
// (unsigned byte / Unicode codepoint) order.
func prefixUpperBound(prefix string) (string, bool) {
	runes := []rune(prefix)
	for i := len(runes) - 1; i >= 0; i-- {
		next := runes[i] + 1
		if next == 0xD800 {
			next = 0xE000
		}
		if next <= utf8.MaxRune {
			runes[i] = next
			return string(runes[:i+1]), true
		}
	}
	return "", false
}
