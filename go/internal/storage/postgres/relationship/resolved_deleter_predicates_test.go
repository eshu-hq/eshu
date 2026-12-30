// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"regexp"
	"strings"
	"testing"
)

// Rule A predicate checker for a registered resolved_relationships deleter
// (#10823 S3, proof-only). Rule A is the S2 eligibility contract
// (retention/relationships/sql.go): a generation's rows are removable only
// when all three statements hold in the deleting statement's own snapshot:
//
//  1. the generation has no scope_generations row,
//  2. it is no scope's ingestion_scopes.active_generation_id, and
//  3. it has no active relationship_generations row.
//
// Like S2's deletes, an application-passed id array ($1) may only narrow
// the candidates; it is never the authority. The checker therefore
// requires each predicate as a correlated NOT EXISTS in a WHERE of the
// deleter statement itself (the direct DELETE WHERE, or the picked-CTE
// WHERE of the S2 statement shape), correlated on the deleted row's
// generation_id — an uncorrelated test against an app-passed id does not
// count. The governing WHERE must be a top-level AND-conjunction whose
// correlations bind the subquery's own table alias to the deleted row:
// an OR, a double negation, a self-correlated or foreign-alias
// correlation, a negated or OR'd status test, and predicates parked in a
// CTE the DELETE never binds all fail closed.

// cleanResolvedDeleterSQL is the reference Rule A deleter: a direct DELETE
// whose WHERE re-asserts all three predicates, spelled exactly as S2
// spells them against the row alias.
const cleanResolvedDeleterSQL = `DELETE FROM resolved_relationships AS resolved
WHERE NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id)
  AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = resolved.generation_id)
  AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'active')`

// cleanResolvedDeleterCTESQL is the S2 picked-CTE shape: the predicates sit
// in the picking SELECT's WHERE, and the DELETE removes exactly the picked
// ids. The app-passed array only narrows; the predicates stay the authority.
const cleanResolvedDeleterCTESQL = `WITH picked AS MATERIALIZED (
    SELECT r.resolved_id
    FROM resolved_relationships r
    WHERE r.generation_id = ANY($1::text[])
      AND NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = r.generation_id AND rg.status = 'active')
    FOR UPDATE OF r SKIP LOCKED
)
DELETE FROM resolved_relationships r
USING picked p
WHERE r.resolved_id = p.resolved_id`

// cleanResolvedDeleterCTES2SQL matches S2's shipped batch-delete shape
// verbatim (deleteEvidenceQuery/deleteCandidatesQuery in
// retention/relationships/sql.go): LIMIT $2 then FOR UPDATE OF <alias>
// SKIP LOCKED inside the MATERIALIZED picking CTE.
const cleanResolvedDeleterCTES2SQL = `WITH picked AS MATERIALIZED (
    SELECT r.resolved_id
    FROM resolved_relationships AS r
    WHERE r.generation_id = ANY($1::text[])
      AND NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = r.generation_id)
      AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = r.generation_id AND rg.status = 'active')
    LIMIT $2
    FOR UPDATE OF r SKIP LOCKED
)
DELETE FROM resolved_relationships AS r
USING picked
WHERE r.resolved_id = picked.resolved_id`

var (
	resolvedDeleterDeletePattern = regexp.MustCompile(`(?is)\bDELETE\s+(?:FROM\s+)?(?:ONLY\s+)?` + resolvedTable)
	ruleAFromPattern             = regexp.MustCompile(`\bfrom\s+(?:[a-z_][a-z0-9_]*\s*\.\s*)?(scope_generations|ingestion_scopes|relationship_generations)\b`)
	resolvedFromPattern          = regexp.MustCompile(`\bfrom\s+(?:only\s+)?` + resolvedTable)
	tableAliasPattern            = regexp.MustCompile(`^(?:as\s+)?([a-z_][a-z0-9_]*)\s*(.*)$`)
)

// ruleATables maps each predicate, in report order, to its NOT EXISTS
// source table and the inner column that must correlate to the deleted
// row's generation_id.
var ruleATables = []struct{ table, column string }{
	{"scope_generations", "generation_id"},
	{"ingestion_scopes", "active_generation_id"},
	{"relationship_generations", "generation_id"},
}

// resolvedRuleAPredicates names the three predicates in report order.
var resolvedRuleAPredicates = []string{
	"no scope_generations row (NOT EXISTS FROM scope_generations)",
	"not any scope's active_generation_id (NOT EXISTS FROM ingestion_scopes)",
	"no active relationship_generations row (NOT EXISTS FROM relationship_generations WHERE status = 'active')",
}

// checkResolvedDeleterPredicates returns the Rule A predicates a DELETE
// statement fails to re-assert, in report order; empty means the statement
// carries all three. Comments are stripped first, so a predicate mentioned
// only in prose does not count. Only the one WHERE that governs the
// deleted rows is read: the direct DELETE WHERE, or — when the DELETE
// binds a picking CTE by resolved_id through USING — that CTE's SELECT
// WHERE. Predicates anywhere else never count.
func checkResolvedDeleterPredicates(statement string) []string {
	normalized := strings.ToLower(strings.Join(strings.Fields(stripSQLComments(statement)), " "))
	if !resolvedDeleterDeletePattern.MatchString(normalized) {
		return append([]string{"not a DELETE of resolved_relationships"}, resolvedRuleAPredicates...)
	}
	holds := []bool{false, false, false}
	if where, alias, ok := governingResolvedWhere(normalized); ok {
		var subs []string
		if collectNotExists(where, &subs) {
			for _, sub := range subs {
				if i := ruleAPredicateIndex(sub, alias); i >= 0 {
					holds[i] = true
				}
			}
		}
	}
	var missing []string
	for i, held := range holds {
		if !held {
			missing = append(missing, resolvedRuleAPredicates[i])
		}
	}
	return missing
}

// governingResolvedWhere extracts the WHERE clause that governs the rows
// the statement's one DELETE removes, plus the alias those rows answer to
// inside it. A DELETE ... USING <cte> is accepted only when its own WHERE
// is exactly the resolved_id binding to that CTE and the CTE is a picking
// SELECT over resolved_relationships; the CTE's WHERE then governs.
func governingResolvedWhere(normalized string) (where, alias string, ok bool) {
	if hasStatementSeparator(normalized) {
		return "", "", false
	}
	locs := resolvedDeleterDeletePattern.FindAllStringIndex(normalized, -1)
	if len(locs) != 1 {
		return "", "", false
	}
	tail := strings.TrimSuffix(strings.TrimSpace(normalized[locs[0][1]:]), ";")
	alias, rest := optionalTableAlias(tail)
	if alias == "" {
		alias = "resolved_relationships"
	}
	if strings.HasPrefix(rest, "using ") {
		return boundCTEWhere(normalized[:locs[0][0]], alias, rest)
	}
	if where, found := resolvedWhereText(rest); found {
		if hasTopLevelSetOp(where) {
			return "", "", false
		}
		return where, alias, true
	}
	return "", "", false
}

// boundCTEWhere resolves the S2 picked-CTE shape: USING must name a CTE
// defined before the DELETE as a SELECT over resolved_relationships, and
// the DELETE WHERE must be exactly the resolved_id equality binding the
// deleted alias to the picked alias. A decoy CTE the DELETE does not bind
// this way governs nothing.
func boundCTEWhere(prefix, delAlias, rest string) (string, string, bool) {
	fields := strings.Fields(rest)
	if len(fields) < 2 {
		return "", "", false
	}
	cte := fields[1]
	picked, after := optionalTableAlias(strings.Join(fields[2:], " "))
	if picked == "" {
		picked = cte
	}
	bind, found := resolvedWhereText(after)
	if !found {
		return "", "", false
	}
	bind = trimSQLParens(bind)
	if bind != delAlias+".resolved_id = "+picked+".resolved_id" &&
		bind != picked+".resolved_id = "+delAlias+".resolved_id" {
		return "", "", false
	}
	body, found := resolvedCTEBody(prefix, cte)
	if !found || !strings.HasPrefix(strings.TrimSpace(body), "select ") || hasTopLevelSetOp(body) {
		return "", "", false
	}
	loc := resolvedFromPattern.FindStringIndex(body)
	if loc == nil {
		return "", "", false
	}
	alias, afterFrom := optionalTableAlias(body[loc[1]:])
	if alias == "" {
		alias = "resolved_relationships"
	}
	where, found := resolvedWhereText(afterFrom)
	if !found {
		return "", "", false
	}
	where, found = stripCTEWhereTails(where)
	if !found {
		return "", "", false
	}
	return where, alias, true
}

// stripCTEWhereTails removes S2's optional picking tails — FOR UPDATE ...,
// LIMIT <expr>, ORDER BY ... — in reverse tail order, each only at paren
// depth 0 outside string literals, after rejecting any top-level set
// operation. The final NOT EXISTS conjunct is then clean for notExistsBody.
func stripCTEWhereTails(where string) (string, bool) {
	if hasTopLevelSetOp(where) {
		return "", false
	}
	for _, phrase := range []string{"for", "limit", "order by"} {
		if i := findTopLevelPhrase(where, phrase); i >= 0 {
			where = strings.TrimSpace(where[:i])
		}
	}
	return where, where != ""
}

// resolvedWhereText returns the text after a leading WHERE keyword, with
// any RETURNING tail cut off.
func resolvedWhereText(rest string) (string, bool) {
	if !strings.HasPrefix(rest, "where ") {
		return "", false
	}
	where := strings.TrimSpace(strings.TrimPrefix(rest, "where"))
	if i := strings.Index(where, " returning "); i >= 0 {
		where = strings.TrimSpace(where[:i])
	}
	return where, where != ""
}

// resolvedCTEBody returns the parenthesized body of the CTE
// `name AS [MATERIALIZED] (...)` in prefix. Only a definition at paren
// depth 0 in the WITH prefix counts, and it must appear exactly once, so
// a nested decoy CTE reusing the name governs nothing.
func resolvedCTEBody(prefix, name string) (string, bool) {
	pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s+as\s+(?:materialized\s+)?\(`)
	var top [][]int
	for _, loc := range pattern.FindAllStringIndex(prefix, -1) {
		if parenDepthAt(prefix, loc[0]) == 0 {
			top = append(top, loc)
		}
	}
	if len(top) != 1 {
		return "", false
	}
	body, _, ok := balancedParen(prefix[top[0][1]-1:])
	return body, ok
}

// optionalTableAlias splits a leading `[AS] alias` off s. A leading WHERE,
// USING, or RETURNING keyword is not an alias.
func optionalTableAlias(s string) (alias, rest string) {
	s = strings.TrimSpace(s)
	m := tableAliasPattern.FindStringSubmatch(s)
	if m == nil {
		return "", s
	}
	switch m[1] {
	case "where", "using", "returning":
		return "", s
	}
	return m[1], strings.TrimSpace(m[2])
}

// collectNotExists appends the body of every NOT EXISTS conjunct of a
// governing WHERE. The clause must be a top-level AND-conjunction: any
// top-level OR fails the whole clause. A conjunct that is not exactly
// `NOT EXISTS (...)` — the narrowing id-array test, a double negation —
// is never a Rule A predicate.
func collectNotExists(text string, subs *[]string) bool {
	text = trimSQLParens(text)
	if hasTopLevel(text, " or ") {
		return false
	}
	for _, part := range splitSQLTopLevel(text, " and ") {
		part = trimSQLParens(part)
		if body, isNotExists := notExistsBody(part); isNotExists {
			*subs = append(*subs, body)
			continue
		}
		if hasTopLevel(part, " and ") || hasTopLevel(part, " or ") {
			if !collectNotExists(part, subs) {
				return false
			}
		}
	}
	return true
}

// notExistsBody returns the subquery body when part is exactly
// `NOT EXISTS (<subquery>)`.
func notExistsBody(part string) (string, bool) {
	if !strings.HasPrefix(part, "not exists") {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(part, "not exists"))
	if !strings.HasPrefix(rest, "(") {
		return "", false
	}
	body, end, ok := balancedParen(rest)
	if !ok || strings.TrimSpace(rest[end:]) != "" {
		return "", false
	}
	return body, true
}

// ruleAPredicateIndex returns the predicate a NOT EXISTS subquery proves,
// or -1. The correlation must bind the subquery's own FROM alias (never
// the resolved alias itself, never a foreign alias) to the deleted row's
// generation_id, and the relationship_generations subquery must also
// assert `status = 'active'` as its own AND conjunct.
func ruleAPredicateIndex(sub, resolvedAlias string) int {
	sub = strings.TrimSpace(sub)
	if !strings.HasPrefix(sub, "select ") {
		return -1
	}
	m := ruleAFromPattern.FindStringSubmatchIndex(sub)
	if m == nil {
		return -1
	}
	table := sub[m[2]:m[3]]
	idx := -1
	for i, want := range ruleATables {
		if want.table == table {
			idx = i
		}
	}
	inner, rest := optionalTableAlias(sub[m[1]:])
	if inner == "" {
		inner = table
	}
	if idx < 0 || inner == resolvedAlias {
		return -1
	}
	innerWhere, found := resolvedWhereText(rest)
	if !found {
		return -1
	}
	innerWhere = trimSQLParens(innerWhere)
	if hasTopLevelKeyword(innerWhere, "or") {
		return -1
	}
	for _, kw := range []string{"limit", "offset", "having", "union", "except", "intersect"} {
		if hasTopLevelKeyword(innerWhere, kw) {
			return -1
		}
	}
	if findTopLevelPhrase(innerWhere, "group by") >= 0 {
		return -1
	}
	column := ruleATables[idx].column
	corr, status := false, idx != 2
	for _, part := range splitSQLTopLevel(innerWhere, " and ") {
		switch trimSQLParens(part) {
		case inner + "." + column + " = " + resolvedAlias + ".generation_id",
			resolvedAlias + ".generation_id = " + inner + "." + column:
			corr = true
		case inner + ".status = 'active'", "'active' = " + inner + ".status":
			if idx != 2 {
				return -1
			}
			status = true
		default:
			return -1
		}
	}
	if corr && status {
		return idx
	}
	return -1
}

// balancedParen returns the inside of the parenthesized group opening at
// s[0] and the offset just past its matching close. Single-quoted string
// literals are skipped, so a '(' inside one never corrupts the depth.
func balancedParen(s string) (inside string, end int, ok bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			i = skipSQLString(s, i) - 1
			continue
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[1:i], i + 1, true
			}
		}
	}
	return "", 0, false
}

func isResolvedSQLWordByte(b byte) bool {
	return b == '_' || ('a' <= b && b <= 'z') || ('0' <= b && b <= '9')
}

// skipSQLString returns the offset just past the single-quoted literal
// opening at s[i], honoring ” escapes.
func skipSQLString(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] != '\'' {
			continue
		}
		if j+1 < len(s) && s[j+1] == '\'' {
			j++
			continue
		}
		return j + 1
	}
	return len(s)
}

func matchSQLPhraseAt(s string, i int, phrase string) bool {
	if i+len(phrase) > len(s) || s[i:i+len(phrase)] != phrase {
		return false
	}
	if i > 0 && isResolvedSQLWordByte(s[i-1]) {
		return false
	}
	if end := i + len(phrase); end < len(s) && isResolvedSQLWordByte(s[end]) {
		return false
	}
	return true
}

// findTopLevelPhrase returns the offset of phrase at paren depth 0 outside
// string literals, matched at SQL token boundaries, or -1.
func findTopLevelPhrase(s, phrase string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			i = skipSQLString(s, i) - 1
			continue
		}
		if depth == 0 && matchSQLPhraseAt(s, i, phrase) {
			return i
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	return -1
}

func hasTopLevelKeyword(s, keyword string) bool { return findTopLevelPhrase(s, keyword) >= 0 }

func hasTopLevelSetOp(s string) bool {
	for _, kw := range []string{"union", "except", "intersect"} {
		if hasTopLevelKeyword(s, kw) {
			return true
		}
	}
	return false
}

func parenDepthAt(s string, pos int) int {
	depth := 0
	for i := 0; i < pos && i < len(s); i++ {
		if s[i] == '\'' {
			i = skipSQLString(s, i) - 1
			continue
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	return depth
}

// hasStatementSeparator reports a ';' outside string literals after at
// most one optional trailing ';' is trimmed.
func hasStatementSeparator(s string) bool {
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			i = skipSQLString(s, i) - 1
			continue
		}
		if s[i] == ';' {
			return true
		}
	}
	return false
}

// trimSQLParens strips parentheses that wrap the whole clause.
func trimSQLParens(s string) string {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "(") {
		inside, end, ok := balancedParen(s)
		if !ok || strings.TrimSpace(s[end:]) != "" {
			break
		}
		s = strings.TrimSpace(inside)
	}
	return s
}

// splitSQLTopLevel splits s at every depth-0 occurrence of sep. The
// trimmed sep is matched as a phrase at SQL token boundaries outside
// string literals, so ")or(" and "OR(true)" split like " or " does.
func splitSQLTopLevel(s, sep string) []string {
	phrase := strings.TrimSpace(sep)
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			i = skipSQLString(s, i) - 1
			continue
		}
		if depth == 0 && matchSQLPhraseAt(s, i, phrase) {
			parts = append(parts, s[start:i])
			i += len(phrase) - 1
			start = i + 1
			continue
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	return append(parts, s[start:])
}

func hasTopLevel(s, sep string) bool { return len(splitSQLTopLevel(s, sep)) > 1 }

// TestResolvedDeleterPredicatesCleanStatementsPass is the GREEN side: the
// direct shape and the S2 picked-CTE shape both carry Rule A.
func TestResolvedDeleterPredicatesCleanStatementsPass(t *testing.T) {
	t.Parallel()

	for name, statement := range map[string]string{
		"direct WHERE":    cleanResolvedDeleterSQL,
		"S2 picked CTE":   cleanResolvedDeleterCTESQL,
		"S2 batch CTE":    cleanResolvedDeleterCTES2SQL,
		"mixed case verb": strings.Replace(cleanResolvedDeleterSQL, "DELETE FROM", "Delete From", 1),
	} {
		if missing := checkResolvedDeleterPredicates(statement); len(missing) != 0 {
			t.Errorf("%s: missing %v, want all three predicates", name, missing)
		}
	}
}

// TestResolvedDeleterPredicatesMissingEachFails is the RED side: omitting
// any one of the three predicates, weakening one, or deleting by an
// app-passed id array alone fails, and the failure names the predicate.
func TestResolvedDeleterPredicatesMissingEachFails(t *testing.T) {
	t.Parallel()

	scopeGen := "NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id)"
	pointer := "NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = resolved.generation_id)"
	activeRG := "NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'active')"

	for name, tc := range map[string]struct {
		statement  string
		wantReport string
	}{
		"omits scope_generations predicate": {
			statement:  `DELETE FROM resolved_relationships AS resolved WHERE ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"omits active_generation_id predicate": {
			statement:  `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + activeRG,
			wantReport: "active_generation_id",
		},
		"omits active relationship_generations predicate": {
			statement:  `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer,
			wantReport: "relationship_generations",
		},
		"active predicate without the status test": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer +
				` AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id)`,
			wantReport: "relationship_generations",
		},
		"active predicate against the wrong status": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer +
				` AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'superseded')`,
			wantReport: "relationship_generations",
		},
		"app-passed id array without predicates": {
			statement:  `DELETE FROM resolved_relationships WHERE generation_id = ANY($1::text[])`,
			wantReport: "scope_generations",
		},
		"predicates against an app-passed id, uncorrelated": {
			statement: `DELETE FROM resolved_relationships AS resolved
WHERE NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = $1)
  AND NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = $1)
  AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = $1 AND rg.status = 'active')`,
			wantReport: "scope_generations",
		},
		"predicates only in a comment": {
			statement: `-- ` + scopeGen + ` ` + pointer + ` ` + activeRG + `
DELETE FROM resolved_relationships WHERE generation_id = ANY($1::text[])`,
			wantReport: "scope_generations",
		},
		"no WHERE at all": {
			statement:  `DELETE FROM resolved_relationships`,
			wantReport: "scope_generations",
		},
		"not a delete of the table": {
			statement:  `UPDATE resolved_relationships AS resolved SET confidence = 1 WHERE ` + scopeGen,
			wantReport: "not a DELETE",
		},
		"predicates joined by OR": {
			statement:  `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` OR ` + pointer + ` OR ` + activeRG,
			wantReport: "scope_generations",
		},
		"id array OR the predicates": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE generation_id = ANY($1::text[]) OR (` +
				scopeGen + ` AND ` + pointer + ` AND ` + activeRG + `)`,
			wantReport: "scope_generations",
		},
		"self-correlated scope_generations predicate": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` +
				`NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = sg.generation_id)` +
				` AND ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"scope_generations correlated through a foreign alias": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` +
				`NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE other.generation_id = resolved.generation_id)` +
				` AND ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"double-negated scope_generations predicate": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE NOT ` + scopeGen +
				` AND ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"negated active status test": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer +
				` AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND NOT (rg.status = 'active'))`,
			wantReport: "relationship_generations",
		},
		"active status OR'd with the correlation": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer +
				` AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id OR rg.status = 'active')`,
			wantReport: "relationship_generations",
		},
		"predicates only in an unbound CTE": {
			statement: strings.Replace(cleanResolvedDeleterCTESQL,
				"DELETE FROM resolved_relationships r\nUSING picked p\nWHERE r.resolved_id = p.resolved_id",
				"DELETE FROM resolved_relationships WHERE generation_id = ANY($1::text[])", 1),
			wantReport: "scope_generations",
		},
		"delete binds a different CTE than the picking one": {
			statement:  strings.Replace(cleanResolvedDeleterCTESQL, "USING picked p", "USING other p", 1),
			wantReport: "scope_generations",
		},
		"CTE predicate correlated to an unknown alias": {
			statement:  strings.Replace(cleanResolvedDeleterCTESQL, "sg.generation_id = r.generation_id", "sg.generation_id = x.generation_id", 1),
			wantReport: "scope_generations",
		},
		"scope_generations with an extra status conjunct": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` +
				`NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id AND sg.status = 'active')` +
				` AND ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"ingestion_scopes with an extra status conjunct": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` +
				`NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = resolved.generation_id AND s.status = 'active')` +
				` AND ` + activeRG,
			wantReport: "active_generation_id",
		},
		"relationship_generations with an extra false conjunct": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` + scopeGen + ` AND ` + pointer +
				` AND NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'active' AND 1 = 0)`,
			wantReport: "relationship_generations",
		},
		"LIMIT 0 inside NOT EXISTS": {
			statement: `DELETE FROM resolved_relationships AS resolved WHERE ` +
				`NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id LIMIT 0)` +
				` AND ` + pointer + ` AND ` + activeRG,
			wantReport: "scope_generations",
		},
		"multi-statement with a trailing UPDATE": {
			statement:  cleanResolvedDeleterSQL + `; UPDATE resolved_relationships SET confidence = 0`,
			wantReport: "scope_generations",
		},
		"picking CTE expanded by UNION ALL": {
			statement: strings.Replace(cleanResolvedDeleterCTESQL,
				"    FOR UPDATE OF r SKIP LOCKED",
				"    UNION ALL SELECT r2.resolved_id FROM resolved_relationships r2", 1),
			wantReport: "scope_generations",
		},
		"predicates OR(true) without spaces": {
			statement:  cleanResolvedDeleterSQL + ` OR(true)`,
			wantReport: "scope_generations",
		},
		"paren inside a string literal before OR true": {
			statement:  cleanResolvedDeleterSQL + ` AND resolved.rationale = '(' OR true`,
			wantReport: "scope_generations",
		},
		"nested decoy CTE reusing the picked name": {
			statement: `WITH decoy AS (WITH picked AS (SELECT r.resolved_id FROM resolved_relationships r WHERE ` +
				strings.ReplaceAll(scopeGen, "resolved.generation_id", "r.generation_id") + ` AND ` +
				strings.ReplaceAll(pointer, "resolved.generation_id", "r.generation_id") + ` AND ` +
				strings.ReplaceAll(activeRG, "resolved.generation_id", "r.generation_id") +
				`) SELECT 1), picked AS (SELECT resolved_id FROM resolved_relationships) ` +
				`DELETE FROM resolved_relationships r USING picked p WHERE r.resolved_id = p.resolved_id`,
			wantReport: "scope_generations",
		},
	} {
		missing := checkResolvedDeleterPredicates(tc.statement)
		if len(missing) == 0 {
			t.Errorf("%s: checker passed, want a missing-predicate failure", name)
			continue
		}
		if !strings.Contains(strings.Join(missing, "; "), tc.wantReport) {
			t.Errorf("%s: missing = %v, want it to name %q", name, missing, tc.wantReport)
		}
	}
}

// TestResolvedDeleterPredicatesMatchS2EligibilitySpelling pins the checker
// to S2's exact predicate spelling: every Rule A NOT EXISTS line of the
// retention classify statement, transplanted onto a resolved delete, must
// satisfy the corresponding predicate. This guards against the checker
// drifting from the shipped S2 SQL while both claim to be Rule A.
func TestResolvedDeleterPredicatesMatchS2EligibilitySpelling(t *testing.T) {
	t.Parallel()

	// The three lines verbatim from classifyQuery in
	// retention/relationships/sql.go, with the wanted alias renamed to the
	// deleted row.
	s2Lines := []string{
		"NOT EXISTS (SELECT 1 FROM scope_generations sg WHERE sg.generation_id = resolved.generation_id)",
		"NOT EXISTS (SELECT 1 FROM ingestion_scopes s WHERE s.active_generation_id = resolved.generation_id)",
		"NOT EXISTS (SELECT 1 FROM relationship_generations rg WHERE rg.generation_id = resolved.generation_id AND rg.status = 'active')",
	}
	statement := "DELETE FROM resolved_relationships AS resolved\nWHERE " + strings.Join(s2Lines, "\n  AND ")
	if missing := checkResolvedDeleterPredicates(statement); len(missing) != 0 {
		t.Fatalf("S2-spelled predicates missing %v; checker drifted from retention/relationships Rule A", missing)
	}
}
