// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// partitionShadowGlobalParentIndexes names the only indexes that may be
// rebuilt parent-attached: they carry no fact_kind predicate, so no leaf
// owns them. Any other kind-less index fails closed.
var partitionShadowGlobalParentIndexes = map[string]bool{
	"fact_records_scope_generation_idx":        true,
	"fact_records_collector_status_active_idx": true,
	"fact_records_scope_generation_keyset_idx": true,
}

// partitionShadowFamiliesOrdered lists the 8 fixed LIST partition values in
// canonical order.
var partitionShadowFamiliesOrdered = []string{
	"code",
	"documentation",
	"cloud_infra",
	"identity_secrets",
	"kubernetes_runtime",
	"supply_chain",
	"operations",
	"reducer_derived",
}

var (
	partitionFactKindEqualsPattern = regexp.MustCompile(`(?i)\bfact_kind\s*=\s*'((?:[^']|'')+)'`)
	partitionFactKindAnyPattern    = regexp.MustCompile(`(?is)\bfact_kind\s*=\s*ANY\s*\(\s*ARRAY\s*\[(.*?)\]\)`)
	partitionFactKindInPattern     = regexp.MustCompile(`(?is)\bfact_kind\s+IN\s*\((.*?)\)`)
	partitionFactKindCasePattern   = regexp.MustCompile(`(?is)\bCASE\s+fact_kind\b(.*?)\bEND\b`)
	partitionCaseWhenLiteral       = regexp.MustCompile(`(?i)\bWHEN\s+'((?:[^']|'')+)'`)
	partitionQuotedLiteral         = regexp.MustCompile(`'((?:[^']|'')+)'`)
	partitionFactKindNegation      = regexp.MustCompile(`(?i)\bfact_kind\s*(?:<>|!=)`)
	partitionFactKindNotIn         = regexp.MustCompile(`(?i)\bfact_kind\s+NOT\s+IN\b`)
	partitionReducerNotLike        = regexp.MustCompile(`(?is)\bfact_kind\s*(?:NOT\s+LIKE|!~~)\s*'reducer\\_%'`)
)

// partitionIndexRoute is the Phase 2 build plan for one live secondary
// index: parent-attached, or leaf-local on exactly Families.
type partitionIndexRoute struct {
	parentAttached bool
	families       []string
}

// routePartitionShadowIndex classifies one live secondary index definition
// (pg_get_indexdef text) into its shadow build targets by parsing the
// WHERE predicate's fact_kind literals against
// facts.DomainFamilyForFactKind:
//
//   - one family -> leaf-local on that leaf (canonical index name);
//   - two to seven families -> leaf-local on each owning leaf
//     (<idx>_<family> names);
//   - fact_kind NOT LIKE 'reducer\_%' with no positive literals -> the 7
//     non-reducer_derived leaves;
//   - no fact_kind predicate and a known global name -> parent-attached;
//   - all 8 families -> parent-attached (equivalent and cheaper).
//
// Anything else fails closed: an unmapped literal, an unsupported
// negation, a unique index, or an unexpected kind-less index.
func routePartitionShadowIndex(indexName, indexDef string) (partitionIndexRoute, error) {
	def := indexDef
	if partitionUniqueIndexHead.MatchString(def) {
		return partitionIndexRoute{}, fmt.Errorf("shadow index %q is unique: leaf-local unique indexes cannot enforce global uniqueness", indexName)
	}
	_, where := splitPartitionIndexWhere(def)
	literals := collectPartitionKindLiterals(where)
	families := map[string]bool{}
	for _, literal := range literals {
		family, err := facts.DomainFamilyForFactKind(unescapePartitionLiteral(literal))
		if err != nil {
			return partitionIndexRoute{}, fmt.Errorf("shadow index %q names unmapped fact_kind %q: %w", indexName, literal, err)
		}
		families[family] = true
	}
	if partitionFactKindNegation.MatchString(where) || partitionFactKindNotIn.MatchString(where) {
		return partitionIndexRoute{}, fmt.Errorf("shadow index %q uses an unsupported fact_kind negation; only NOT LIKE 'reducer\\_%%' routes, explicitly", indexName)
	}
	if partitionReducerNotLike.MatchString(where) {
		if len(literals) > 0 {
			return partitionIndexRoute{}, fmt.Errorf("shadow index %q mixes NOT LIKE 'reducer\\_%%' with positive fact_kind literals", indexName)
		}
		leaves := make([]string, 0, 7)
		for _, family := range partitionShadowFamiliesOrdered {
			if family != string(facts.DomainFamilyReducerDerived) {
				leaves = append(leaves, family)
			}
		}
		return partitionIndexRoute{families: leaves}, nil
	}
	if len(literals) == 0 {
		if !partitionShadowGlobalParentIndexes[indexName] {
			return partitionIndexRoute{}, fmt.Errorf("shadow index %q carries no fact_kind predicate and is not a known global parent-attached index", indexName)
		}
		return partitionIndexRoute{parentAttached: true}, nil
	}
	ordered := make([]string, 0, len(families))
	for _, family := range partitionShadowFamiliesOrdered {
		if families[family] {
			ordered = append(ordered, family)
		}
	}
	if len(ordered) == len(partitionShadowFamiliesOrdered) {
		return partitionIndexRoute{parentAttached: true}, nil
	}
	return partitionIndexRoute{families: ordered}, nil
}

var partitionUniqueIndexHead = regexp.MustCompile(`(?is)^\s*CREATE\s+UNIQUE\s+INDEX\b`)

// collectPartitionKindLiterals extracts every fact_kind literal the WHERE
// predicate constrains positively: equality, = ANY (ARRAY[...]), IN (...),
// and simple CASE fact_kind WHEN '...' arms (WHEN literals only: THEN
// arrays name payload keys, not kinds).
func collectPartitionKindLiterals(where string) []string {
	var literals []string
	for _, match := range partitionFactKindEqualsPattern.FindAllStringSubmatch(where, -1) {
		literals = append(literals, match[1])
	}
	for _, match := range partitionFactKindAnyPattern.FindAllStringSubmatch(where, -1) {
		for _, literal := range partitionQuotedLiteral.FindAllStringSubmatch(match[1], -1) {
			literals = append(literals, literal[1])
		}
	}
	for _, match := range partitionFactKindInPattern.FindAllStringSubmatch(where, -1) {
		for _, literal := range partitionQuotedLiteral.FindAllStringSubmatch(match[1], -1) {
			literals = append(literals, literal[1])
		}
	}
	for _, match := range partitionFactKindCasePattern.FindAllStringSubmatch(where, -1) {
		for _, literal := range partitionCaseWhenLiteral.FindAllStringSubmatch(match[1], -1) {
			literals = append(literals, literal[1])
		}
	}
	sort.Strings(literals)
	return literals
}

func unescapePartitionLiteral(literal string) string {
	return strings.ReplaceAll(literal, "''", "'")
}

// splitPartitionIndexWhere splits a pg_get_indexdef definition into its
// head (through the key list) and its WHERE predicate (without the WHERE
// keyword), tracking quotes and parens so a quoted 'where' inside an
// expression never splits the cut. The predicate is "" when the index has
// no WHERE clause.
func splitPartitionIndexWhere(indexDef string) (head, where string) {
	const keyword = "WHERE"
	upper := strings.ToUpper(indexDef)
	depth := 0
	inQuote := false
	for i := 0; i+len(keyword) <= len(indexDef); i++ {
		c := indexDef[i]
		if inQuote {
			if c == '\'' {
				if i+1 < len(indexDef) && indexDef[i+1] == '\'' {
					i++
					continue
				}
				inQuote = false
			}
			continue
		}
		switch c {
		case '\'':
			inQuote = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
		if depth == 0 && upper[i:i+len(keyword)] == keyword {
			before := i == 0 || !isPartitionIdentChar(indexDef[i-1])
			after := i+len(keyword) >= len(indexDef) || !isPartitionIdentChar(indexDef[i+len(keyword)])
			if before && after {
				return strings.TrimSpace(indexDef[:i]), strings.TrimSpace(indexDef[i+len(keyword):])
			}
		}
	}
	return strings.TrimSpace(indexDef), ""
}

func isPartitionIdentChar(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= '0' && c <= '9') ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z')
}

// shadowPartitionIndexName derives the deterministic shadow build name for
// one live index on the given route. Stage mode (isolated=false) keeps
// canonical names on single-family leaves and parent-attached builds, and
// <idx>_<family> on multi-family leaves, so 524's SET SCHEMA needs zero
// renames. Isolated mode prefixes sh_ because live indexes already own the
// canonical names in the shared schema. Overlong names truncate
// deterministically to 63 bytes, mirroring PostgreSQL.
func shadowPartitionIndexName(indexName string, route partitionIndexRoute, family string, isolated bool) string {
	base := indexName
	if !route.parentAttached && len(route.families) > 1 {
		base = indexName + "_" + family
	}
	if isolated {
		base = "sh_" + base
	}
	return truncatePostgresIdentifier(base)
}

// truncatePostgresIdentifier cuts name to PostgreSQL's 63-byte identifier
// limit on a UTF-8 boundary, mirroring the backend's silent truncation.
func truncatePostgresIdentifier(name string) string {
	if len(name) <= 63 {
		return name
	}
	cut := 63
	for cut > 0 && !isUTF8Boundary(name, cut) {
		cut--
	}
	return name[:cut]
}

func isUTF8Boundary(s string, cut int) bool {
	if cut <= 0 || cut >= len(s) {
		return true
	}
	c := s[cut]
	return c < 0x80 || c >= 0xC0
}
