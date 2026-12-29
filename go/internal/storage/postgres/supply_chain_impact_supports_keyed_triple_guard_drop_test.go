// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

)

var (
	plainSQLIdentPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	trailingNullsPattern = regexp.MustCompile(`(?i)\s+NULLS\s+(?:FIRST|LAST)$`)
	trailingDescPattern  = regexp.MustCompile(`(?i)\s+DESC$`)
	trailingAscPattern   = regexp.MustCompile(`(?i)\s+ASC$`)
)

func rawIndexKeyParts(ddl string) ([]string, error) {
	open := strings.Index(ddl, " ON ")
	if open < 0 {
		return nil, fmt.Errorf("no ON clause in %q", ddl)
	}
	rest := ddl[open:]
	lp := strings.Index(rest, "(")
	if lp < 0 {
		return nil, fmt.Errorf("no key list in %q", ddl)
	}
	depth, end := 0, -1
	for i := lp; i < len(rest); i++ {
		switch rest[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, fmt.Errorf("unterminated key list in %q", ddl)
	}
	return splitTopLevel(rest[lp+1 : end]), nil
}

func indexLeadingAscKeyExpressions(ddl string, n int) ([]string, error) {
	parts, err := rawIndexKeyParts(ddl)
	if err != nil {
		return nil, err
	}
	if len(parts) < n {
		return nil, fmt.Errorf("index has %d key expressions, want at least %d", len(parts), n)
	}
	out := make([]string, n)
	for i := range n {
		expr, err := stripAscOrderExpr(parts[i])
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i+1, err)
		}
		out[i] = normalizeKeyExpr(expr)
	}
	return out, nil
}

func stripAscOrderExpr(part string) (string, error) {
	trimmed := strings.TrimSpace(part)
	if trailingNullsPattern.MatchString(trimmed) {
		return "", fmt.Errorf("unexpected NULLS ordering modifier in %q", trimmed)
	}
	if trailingDescPattern.MatchString(trimmed) {
		return "", fmt.Errorf("expected ASC order, got DESC in %q", trimmed)
	}
	trimmed = trailingAscPattern.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(trimmed), nil
}

func normalizeSupportsExpr(expr string) string {
	return normalizeKeyExpr(keyedProbeSupportsAlias.ReplaceAllString(expr, "$1"))
}

func rangeRawOrderByAscExprs(stmt string) ([]string, error) {
	const head = "range_raw AS MATERIALIZED ("
	start := strings.Index(stmt, head)
	if start < 0 {
		return nil, fmt.Errorf("missing %q", head)
	}
	body := stmt[start+len(head):]
	end := strings.Index(body, "\n),\n")
	if end < 0 {
		return nil, fmt.Errorf("unterminated range_raw CTE")
	}
	body = body[:end]
	orderIdx := strings.Index(body, "ORDER BY ")
	if orderIdx < 0 {
		return nil, fmt.Errorf("range_raw has no ORDER BY")
	}
	tail := body[orderIdx+len("ORDER BY "):]
	limitIdx := strings.Index(tail, "LIMIT ")
	if limitIdx < 0 {
		return nil, fmt.Errorf("range_raw has no LIMIT after ORDER BY")
	}
	parts := splitTopLevel(strings.TrimSpace(tail[:limitIdx]))
	out := make([]string, len(parts))
	for i, part := range parts {
		expr, err := stripAscOrderExpr(part)
		if err != nil {
			return nil, fmt.Errorf("ORDER BY term %d: %w", i+1, err)
		}
		out[i] = normalizeSupportsExpr(expr)
	}
	return out, nil
}

// indexCoveredPlainColumns returns plain column names directly supplied by an
// index for Index Only Scans: plain key columns (excluding expression keys such
// as COALESCE(...), whose base columns Postgres does not supply from the
// expression entry) plus INCLUDE columns.
func indexCoveredPlainColumns(ddl string) (map[string]bool, error) {
	keyParts, err := rawIndexKeyParts(ddl)
	if err != nil {
		return nil, err
	}
	covered := make(map[string]bool)
	for _, part := range keyParts {
		trimmed := strings.TrimSpace(part)
		trimmed = trailingNullsPattern.ReplaceAllString(trimmed, "")
		trimmed = trailingDescPattern.ReplaceAllString(trimmed, "")
		trimmed = trailingAscPattern.ReplaceAllString(trimmed, "")
		norm := normalizeKeyExpr(trimmed)
		if plainSQLIdentPattern.MatchString(norm) {
			covered[norm] = true
		}
	}
	includes, err := indexIncludeExpressions(ddl)
	if err != nil {
		return nil, err
	}
	for _, col := range includes {
		if plainSQLIdentPattern.MatchString(col) {
			covered[col] = true
		}
	}
	return covered, nil
}

func referencedSupportsColumns(sqlText string) []string {
	matches := keyedProbeSupportsAlias.FindAllStringSubmatch(sqlText, -1)
	seen := make(map[string]bool, len(matches))
	var cols []string
	for _, m := range matches {
		if !seen[m[1]] {
			seen[m[1]] = true
			cols = append(cols, m[1])
		}
	}
	slices.Sort(cols)
	return cols
}

var supportsWildcardPattern = regexp.MustCompile(`\bs\.\*`)

func missingSupportsColumns(sqlText string, covered map[string]bool) []string {
	var missing []string
	if supportsWildcardPattern.MatchString(sqlText) {
		missing = append(missing, "*")
	}
	for _, col := range referencedSupportsColumns(sqlText) {
		if !covered[col] {
			missing = append(missing, col)
		}
	}
	return missing
}
