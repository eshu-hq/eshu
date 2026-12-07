// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const activeGenerationJoinSQL = `
JOIN ingestion_scopes AS s
  ON s.scope_id = d.scope_id
 AND s.active_generation_id = d.generation_id
JOIN scope_generations AS sg
  ON sg.scope_id = d.scope_id
 AND sg.generation_id = d.generation_id
 AND sg.status = 'active'`

type sqlBuilder struct {
	conds []string
	args  []any
}

func (b *sqlBuilder) addArg(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", len(b.args))
}

func (b *sqlBuilder) addCond(cond string) {
	if cond != "" {
		b.conds = append(b.conds, cond)
	}
}

func (b *sqlBuilder) whereClause() string {
	if len(b.conds) == 0 {
		return ""
	}
	return "\nWHERE " + strings.Join(b.conds, "\n  AND ")
}

func emptyScopedGrant(scoped bool, allowedRepos, allowedScopes []string) bool {
	if !scoped {
		return false
	}
	return len(cleanNonEmpty(allowedRepos)) == 0 && len(cleanNonEmpty(allowedScopes)) == 0
}

func cleanNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func (b *sqlBuilder) appendGrantPredicate(scoped bool, allowedRepos, allowedScopes []string) {
	if !scoped {
		return
	}
	repos := cleanNonEmpty(allowedRepos)
	scopes := cleanNonEmpty(allowedScopes)
	switch {
	case len(repos) > 0 && len(scopes) > 0:
		rp := b.addArg(array.StringArray(repos))
		sp := b.addArg(array.StringArray(scopes))
		b.addCond(fmt.Sprintf("((d.repo_id <> '' AND d.repo_id = ANY(%s::text[])) OR d.scope_id = ANY(%s::text[]))", rp, sp))
	case len(repos) > 0:
		rp := b.addArg(array.StringArray(repos))
		b.addCond(fmt.Sprintf("(d.repo_id <> '' AND d.repo_id = ANY(%s::text[]))", rp))
	case len(scopes) > 0:
		sp := b.addArg(array.StringArray(scopes))
		b.addCond(fmt.Sprintf("d.scope_id = ANY(%s::text[])", sp))
	default:
		b.addCond("FALSE")
	}
}

// appendVersionBelowPredicate adds sargable version_major/minor/patch predicates
// matching rows strictly below bounds. Only exact/partial specs with sufficient
// numeric precision match; ranges, unresolved specs, and shorter partials are
// excluded and counted by appendUndecidedVersionPredicate.
func (b *sqlBuilder) appendVersionBelowPredicate(bounds []int) {
	if len(bounds) == 0 {
		return
	}
	b.addCond("d.spec_kind IN ('exact', 'partial')")
	b.addCond("d.version_major IS NOT NULL")
	p0 := b.addArg(bounds[0])
	switch len(bounds) {
	case 1:
		b.addCond(fmt.Sprintf("d.version_major < %s", p0))
	case 2:
		p1 := b.addArg(bounds[1])
		b.addCond(fmt.Sprintf("d.version_major <= %s", p0))
		b.addCond(fmt.Sprintf("(d.version_major < %s OR (d.version_major = %s AND d.version_minor IS NOT NULL AND d.version_minor < %s))", p0, p0, p1))
	default:
		p1 := b.addArg(bounds[1])
		p2 := b.addArg(bounds[2])
		b.addCond(fmt.Sprintf("d.version_major <= %s", p0))
		b.addCond(fmt.Sprintf("(d.version_major < %s OR (d.version_major = %s AND d.version_minor IS NOT NULL AND (d.version_minor < %s OR (d.version_minor = %s AND d.version_patch IS NOT NULL AND d.version_patch < %s))))", p0, p0, p1, p1, p2))
	}
}

// appendUndecidedVersionPredicate selects every row matching the base filters
// that cannot be placed relative to bounds.
func (b *sqlBuilder) appendUndecidedVersionPredicate(bounds []int) {
	if len(bounds) == 0 {
		b.addCond("FALSE")
		return
	}
	disjuncts := []string{
		"d.spec_kind NOT IN ('exact', 'partial')",
		"d.version_major IS NULL",
	}
	if len(bounds) >= 2 {
		p0 := b.addArg(bounds[0])
		disjuncts = append(disjuncts, fmt.Sprintf("(d.version_major = %s AND d.version_minor IS NULL)", p0))
		if len(bounds) >= 3 {
			p1 := b.addArg(bounds[1])
			disjuncts = append(disjuncts, fmt.Sprintf("(d.version_major = %s AND d.version_minor = %s AND d.version_patch IS NULL)", p0, p1))
		}
	}
	b.addCond("(" + strings.Join(disjuncts, " OR ") + ")")
}

func nullableIntArg(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func intPtrFromNullInt64(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func coalesceInt(v *int, fallback int) int {
	if v == nil {
		return fallback
	}
	return *v
}

func effectiveLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}
