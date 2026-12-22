// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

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
// count.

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

var (
	resolvedDeleterDeletePattern = regexp.MustCompile(`(?is)\bDELETE\s+(?:FROM\s+)?(?:ONLY\s+)?` + resolvedTable)
	correlatedGenerationPattern  = regexp.MustCompile(`\.generation_id\s*=\s*[a-z_][a-z0-9_]*\.generation_id\b`)
	activeGenerationIDPattern    = regexp.MustCompile(`active_generation_id\s*=\s*[a-z_][a-z0-9_]*\.generation_id\b`)
	activeStatusPattern          = regexp.MustCompile(`status\s*=\s*'active'`)
)

// resolvedRuleAPredicates names the three predicates in report order.
var resolvedRuleAPredicates = []string{
	"no scope_generations row (NOT EXISTS FROM scope_generations)",
	"not any scope's active_generation_id (NOT EXISTS FROM ingestion_scopes)",
	"no active relationship_generations row (NOT EXISTS FROM relationship_generations WHERE status = 'active')",
}

// checkResolvedDeleterPredicates returns the Rule A predicates a DELETE
// statement fails to re-assert, in report order; empty means the statement
// carries all three. Comments are stripped first, so a predicate mentioned
// only in prose does not count.
func checkResolvedDeleterPredicates(statement string) []string {
	normalized := strings.ToLower(strings.Join(strings.Fields(stripSQLComments(statement)), " "))
	if !resolvedDeleterDeletePattern.MatchString(normalized) {
		return append([]string{"not a DELETE of resolved_relationships"}, resolvedRuleAPredicates...)
	}
	subqueries := notExistsSubqueriesAfterWhere(normalized)
	holds := []bool{false, false, false}
	for _, sub := range subqueries {
		switch {
		case strings.Contains(sub, "from scope_generations") && correlatedGenerationPattern.MatchString(sub):
			holds[0] = true
		case strings.Contains(sub, "from ingestion_scopes") && activeGenerationIDPattern.MatchString(sub):
			holds[1] = true
		case strings.Contains(sub, "from relationship_generations") &&
			correlatedGenerationPattern.MatchString(sub) && activeStatusPattern.MatchString(sub):
			holds[2] = true
		}
	}
	var missing []string
	for i, ok := range holds {
		if !ok {
			missing = append(missing, resolvedRuleAPredicates[i])
		}
	}
	return missing
}

// notExistsSubqueriesAfterWhere returns the parenthesized body of every
// NOT EXISTS that follows a WHERE keyword, with balanced parentheses so a
// subquery cannot absorb its neighbour's table name.
func notExistsSubqueriesAfterWhere(normalized string) []string {
	where := strings.Index(normalized, "where ")
	if where < 0 {
		return nil
	}
	rest := normalized[where:]
	var subs []string
	for from := 0; ; {
		i := strings.Index(rest[from:], "not exists")
		if i < 0 {
			return subs
		}
		open := from + i + len("not exists")
		for open < len(rest) && rest[open] != '(' {
			open++
		}
		if open >= len(rest) {
			return subs
		}
		depth, end := 0, open
		for ; end < len(rest); end++ {
			switch rest[end] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					subs = append(subs, rest[open+1:end])
				}
			}
			if depth == 0 {
				break
			}
		}
		from = end + 1
	}
}

// TestResolvedDeleterPredicatesCleanStatementsPass is the GREEN side: the
// direct shape and the S2 picked-CTE shape both carry Rule A.
func TestResolvedDeleterPredicatesCleanStatementsPass(t *testing.T) {
	t.Parallel()

	for name, statement := range map[string]string{
		"direct WHERE":    cleanResolvedDeleterSQL,
		"S2 picked CTE":   cleanResolvedDeleterCTESQL,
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
