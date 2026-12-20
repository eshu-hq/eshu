// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The #11185 source guards. Every projector worker in a process shares one
// lease owner, so a projector claim is identified by its work row and the
// attempt it took: every fence must name work_item_id, and no writer may lower
// a projector row's attempt_count. Both guards read the package's declared SQL
// constants and variables, so a new declared statement is checked without being
// listed here. SQL that a function builds is not read.

var (
	// attemptFencePattern matches an attempt_count equality against a bind
	// parameter used as a predicate: it follows WHERE, AND, OR, ON or an
	// opening parenthesis, in either operand order. A SET-list assignment
	// follows SET or a comma, so it is not a fence. Only projector statements
	// fence on attempt_count in this package.
	attemptFencePattern = regexp.MustCompile(`(?i)(?:\b(?:WHERE|AND|OR|ON)\s+|\(\s*)(?:(?:\w+\.)?attempt_count\s*=\s*\$\d+|\$\d+\s*=\s*(?:\w+\.)?attempt_count\b)`)
	// rowIDPredicatePattern matches a conjunct that pins the work row id to a
	// bind parameter. An OR-ed row id does not narrow the fence, so only
	// WHERE and AND count.
	rowIDPredicatePattern = regexp.MustCompile(`(?i)\b(?:WHERE|AND)\s+(?:(?:\w+\.)?work_item_id\s*=\s*\$\d+|\$\d+\s*=\s*(?:\w+\.)?work_item_id\b)`)
	// whereKeywordPattern and clauseEndPattern bound a WHERE clause.
	whereKeywordPattern = regexp.MustCompile(`(?i)\bWHERE\b`)
	clauseEndPattern    = regexp.MustCompile(`(?i)^(?:RETURNING|ORDER\s+BY|GROUP\s+BY|HAVING|LIMIT|OFFSET|FOR\s+(?:NO\s+KEY\s+)?UPDATE|FOR\s+(?:KEY\s+)?SHARE|UNION|EXCEPT|INTERSECT|ON\s+CONFLICT|WINDOW)\b`)
	// setKeywordPattern starts a SET list and setListEndPattern ends one at its
	// own parenthesis depth. An assignment is a SET-list item, so a predicate
	// (WHERE ... AND attempt_count = 0) or a select-list comparison is never
	// read as one.
	setKeywordPattern    = regexp.MustCompile(`(?i)\bSET\b`)
	setListEndPattern    = regexp.MustCompile(`(?i)^(?:WHERE|FROM|RETURNING)\b`)
	attemptColumnPattern = regexp.MustCompile(`(?i)^(?:\w+\.)?attempt_count$`)
	// loweringValuePattern matches a right-hand side that is a literal 0 or
	// yields one from a CASE arm.
	loweringValuePattern = regexp.MustCompile(`(?i)(?:^|\bTHEN|\bELSE)\s*0\b`)
)

// blankSQLNoise returns text with comments and string-literal contents
// replaced by spaces, keeping every offset, so a parenthesis or keyword inside
// either cannot move a clause boundary or fake a predicate.
func blankSQLNoise(text string) string {
	out := []byte(text)
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == '-' && i+1 < len(out) && out[i+1] == '-':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case out[i] == '\'':
			for i++; i < len(out) && out[i] != '\''; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
		}
	}
	return string(out)
}

// parenDepths returns, for each byte of text, the number of parentheses
// opened before it and not yet closed.
func parenDepths(text string) []int {
	depths := make([]int, len(text)+1)
	depth := 0
	for i := 0; i < len(text); i++ {
		depths[i] = depth
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	depths[len(text)] = depth
	return depths
}

// enclosingWhere returns the bounds of the WHERE clause that holds the byte at
// pos: the nearest WHERE before it that is not inside a sibling parenthesis
// group, up to the end of that clause at the WHERE's own depth. ok is false
// when no WHERE encloses pos.
func enclosingWhere(text string, depths []int, wheres [][]int, pos int) (start, end int, ok bool) {
	floor := depths[pos]
	next := len(wheres) - 1
	for i := pos; i >= 0; i-- {
		floor = min(floor, depths[i])
		for next >= 0 && wheres[next][0] > i {
			next--
		}
		if next >= 0 && wheres[next][0] == i && depths[i] == floor {
			start, ok = i, true
			break
		}
	}
	if !ok {
		return 0, 0, false
	}
	depth := depths[start]
	for end = start + len("WHERE"); end < len(text); end++ {
		if depths[end] < depth || (depths[end] == depth && (text[end] == ';' || text[end] == ')')) {
			break
		}
		if depths[end] == depth && (end == 0 || !isSQLWordByte(text[end-1])) && clauseEndPattern.MatchString(text[end:]) {
			break
		}
	}
	return start, end, true
}

// isSQLWordByte reports whether b can be part of an SQL identifier.
func isSQLWordByte(b byte) bool {
	return b == '_' || b == '.' || b == '$' || ('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

// projectorAttemptFences counts the projector attempt_count fences in text and
// how many of them lack a work_item_id conjunct at the top level of the same
// WHERE clause. Clause order and intervening predicates do not matter; a row
// id inside a nested subquery, another statement part, an OR, a comment or a
// string literal does not scope the fence. An attempt_count predicate outside
// any WHERE clause (a JOIN ... ON) counts as unscoped.
func projectorAttemptFences(text string) (total, unscoped int) {
	clean := blankSQLNoise(text)
	depths := parenDepths(clean)
	wheres := whereKeywordPattern.FindAllStringIndex(clean, -1)
	rowIDs := rowIDPredicatePattern.FindAllStringIndex(clean, -1)
	for _, fence := range attemptFencePattern.FindAllStringIndex(clean, -1) {
		total++
		start, end, ok := enclosingWhere(clean, depths, wheres, fence[0])
		scoped := false
		for _, rowID := range rowIDs {
			if ok && rowID[0] >= start && rowID[0] < end && depths[rowID[0]] == depths[start] {
				scoped = true
				break
			}
		}
		if !scoped {
			unscoped++
		}
	}
	return total, unscoped
}

// fenceSitesWithoutRowID counts the projector attempt fences in text that do
// not also name work_item_id in the same WHERE clause.
func fenceSitesWithoutRowID(text string) int {
	_, unscoped := projectorAttemptFences(text)
	return unscoped
}

// lowersProjectorAttemptCount reports whether a statement that can write
// projector rows assigns attempt_count a literal 0, directly, in a CASE arm,
// or in a (column, ...) = (value, ...) row assignment, in any SET list. It
// reads statements that name the 'projector' literal or write
// fact_work_items, and flags a lowering SET unless its rows are proven to be
// reducer rows: a bound, listed or missing stage predicate reaches projector
// rows too. Comments and string-literal contents are blanked first.
func lowersProjectorAttemptCount(text string) bool {
	clean := blankSQLNoise(text)
	if !strings.Contains(text, "'projector'") && !workItemWritePattern.MatchString(clean) {
		return false
	}
	depths := parenDepths(clean)
	for _, set := range setKeywordPattern.FindAllStringIndex(clean, -1) {
		end := setListEnd(clean, depths, set[1])
		for _, item := range splitTopLevelCommas(clean[set[1]:end]) {
			if assignmentLowersAttemptCount(item) && !pinsReducerRows(text, clean, depths, set[0], end) {
				return true
			}
		}
	}
	return false
}

// setListEnd returns the offset where the SET list starting at start ends:
// WHERE, FROM, RETURNING, a semicolon, or the parenthesis closing it, at the
// list's own depth, or the end of text.
func setListEnd(text string, depths []int, start int) int {
	depth := depths[start]
	for i := start; i < len(text); i++ {
		if depths[i] < depth || (depths[i] == depth && (text[i] == ';' || text[i] == ')')) {
			return i
		}
		if depths[i] == depth && !isSQLWordByte(text[i-1]) && setListEndPattern.MatchString(text[i:]) {
			return i
		}
	}
	return len(text)
}

// assignmentLowersAttemptCount reports whether one SET-list item assigns
// attempt_count a lowering value, as a single column or as one column of a
// row assignment.
func assignmentLowersAttemptCount(item string) bool {
	target, value, ok := strings.Cut(item, "=")
	if !ok {
		return false
	}
	target, value = strings.TrimSpace(target), strings.TrimSpace(value)
	if attemptColumnPattern.MatchString(target) {
		return loweringValuePattern.MatchString(value)
	}
	columns, isRow := strings.CutPrefix(target, "(")
	if len(value) >= 3 && strings.EqualFold(value[:3], "ROW") {
		value = strings.TrimSpace(value[3:])
	}
	values, isRowValue := strings.CutPrefix(value, "(")
	if !isRow || !isRowValue {
		return false
	}
	valueItems := splitTopLevelCommas(strings.TrimSuffix(values, ")"))
	for i, column := range splitTopLevelCommas(strings.TrimSuffix(columns, ")")) {
		if attemptColumnPattern.MatchString(strings.TrimSpace(column)) && i < len(valueItems) {
			return loweringValuePattern.MatchString(strings.TrimSpace(valueItems[i]))
		}
	}
	return false
}

// TestProjectorFenceGuardsCatchSeededViolations is the seeded RED/GREEN pair
// for both guards' matchers.
func TestProjectorFenceGuardsCatchSeededViolations(t *testing.T) {
	t.Parallel()

	// Each unscoped fence must be caught whatever its clause order, whatever
	// sits between its predicates, and wherever else a row id appears.
	for name, text := range map[string]string{
		"adjacent":          "WHERE stage = 'projector'\n  AND lease_owner = $4\n  AND attempt_count = $5\n  AND status IN ('claimed')",
		"reordered":         "WHERE stage = 'projector'\n  AND attempt_count = $5\n  AND lease_owner = $4",
		"separated":         "WHERE lease_owner = $4\n  AND status = 'running'\n  AND work.attempt_count = $5",
		"attempt first":     "WHERE work.attempt_count = $5 AND work.lease_owner = $4",
		"reversed operands": "WHERE $5 = attempt_count AND lease_owner = $4",
		"row id in subquery": "WHERE lease_owner = $4 AND attempt_count = $5\n" +
			"  AND EXISTS (SELECT 1 FROM fact_work_items AS other WHERE other.work_item_id = $6)",
		"row id in other cte": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE work_item_id = $6)\n" +
			"UPDATE fact_work_items SET status = 'failed' WHERE lease_owner = $4 AND attempt_count = $5",
		"row id ored":      "WHERE lease_owner = $4 AND attempt_count = $5 OR work_item_id = $6",
		"row id returned":  "WHERE lease_owner = $4 AND attempt_count = $5\nRETURNING status = 'failed' AND work_item_id = $6",
		"row id commented": "WHERE lease_owner = $4 AND attempt_count = $5 -- AND work_item_id = $6\n",
	} {
		if got := fenceSitesWithoutRowID(text); got != 1 {
			t.Errorf("fence matcher counted %d unscoped fence(s) in the seeded %s violation, want 1:\n%s", got, name, text)
		}
	}
	for name, text := range map[string]string{
		"adjacent":    "WHERE stage = 'projector'\n  AND work.lease_owner = $4\n  AND work.attempt_count = $5\n  AND work.work_item_id = $6",
		"reordered":   "WHERE work_item_id = $6\n  AND status = 'running'\n  AND attempt_count = $5\n  AND lease_owner = $4",
		"grouped":     "WHERE work.work_item_id = $6 AND (work.attempt_count = $5) AND work.lease_owner = $4",
		"commented":   "WHERE lease_owner = $4 -- fence (see #11185\n  AND attempt_count = $5 AND work_item_id = $6",
		"cte fence":   "WITH owned AS (\n  SELECT 1 FROM fact_work_items AS work\n  WHERE work.attempt_count = $5\n    AND work.lease_owner = $4\n    AND work.work_item_id = $9\n  FOR UPDATE\n)\nSELECT 1 FROM owned",
		"reversed id": "WHERE lease_owner = $4 AND attempt_count = $5 AND $6 = work_item_id",
	} {
		if total, got := projectorAttemptFences(text); total != 1 || got != 0 {
			t.Errorf("fence matcher on the clean %s fence: %d fence(s), %d unscoped, want 1 and 0:\n%s", name, total, got, text)
		}
	}
	// An attempt_count assignment is not a fence.
	for name, text := range map[string]string{
		"set list": "UPDATE fact_work_items\nSET status = $2,\n    attempt_count = $3\nWHERE work_item_id = $1",
		"set":      "UPDATE fact_work_items SET attempt_count = $2 WHERE work_item_id = $1",
	} {
		if total, _ := projectorAttemptFences(text); total != 0 {
			t.Errorf("fence matcher counted the %s assignment as %d fence(s), want 0:\n%s", name, total, text)
		}
	}
	for name, text := range map[string]string{
		"plain":    "INSERT INTO fact_work_items VALUES ('projector') ON CONFLICT DO UPDATE\nSET status = 'pending',\n    attempt_count = 0,\n",
		"case arm": "SELECT 'projector'\nSET attempt_count = CASE\n        WHEN status = 'succeeded' THEN 0\n        ELSE attempt_count\n    END,\n",
		"one line": "UPDATE fact_work_items SET status = 'pending', attempt_count = 0, updated_at = $2 WHERE stage = 'projector'",
		"last":     "INSERT INTO fact_work_items VALUES ('projector') ON CONFLICT (work_item_id) DO UPDATE SET status = 'pending', attempt_count = 0 WHERE fact_work_items.stage = 'projector'",
		"inline case": "UPDATE fact_work_items SET status = 'pending', attempt_count = CASE WHEN status = 'succeeded' THEN 0 ELSE attempt_count END " +
			"WHERE stage = 'projector'",
		"row assignment": "UPDATE fact_work_items SET (status, attempt_count) = ('pending', 0) WHERE stage = 'projector'",
		"in cte":         "WITH reopened AS (UPDATE fact_work_items SET status = 'pending', attempt_count = 0 WHERE stage = 'projector' RETURNING 1) SELECT 1",
	} {
		if !lowersProjectorAttemptCount(text) {
			t.Errorf("lowering matcher missed the seeded %s violation:\n%s", name, text)
		}
	}
	for name, text := range map[string]string{
		"raise":            "SELECT 'projector'\nSET attempt_count = GREATEST(attempt_count, 1),\n",
		"keep case":        "SELECT 'projector'\nSET attempt_count = CASE\n        WHEN stage = 'projector' THEN GREATEST(attempt_count, 1)\n        ELSE attempt_count\n    END,\n",
		"predicate":        "SELECT 'projector' WHERE stage = 'projector'\n      AND work.attempt_count = 0\n",
		"reducer":          "SET attempt_count = 0,\n",
		"inline predicate": "UPDATE fact_work_items SET status = 'pending' WHERE stage = 'projector' AND attempt_count = 0",
		"in list predicate": "UPDATE fact_work_items SET status = 'pending', updated_at = $3 WHERE stage IN ($1, $2) " +
			"AND attempt_count = 0 AND stage = 'projector'",
		"case predicate":  "UPDATE fact_work_items SET status = CASE WHEN attempt_count = 0 THEN 'pending' ELSE status END WHERE stage = 'projector'",
		"inline raise":    "UPDATE fact_work_items SET status = 'pending', attempt_count = GREATEST(attempt_count, 0) WHERE stage = 'projector'",
		"select list":     "SELECT 'projector', attempt_count = 0 AS fresh FROM fact_work_items",
		"commented":       "UPDATE fact_work_items SET status = 'pending' -- , attempt_count = 0\nWHERE stage = 'projector'",
		"string":          "UPDATE fact_work_items SET status = ', attempt_count = 0' WHERE stage = 'projector'",
		"row keeps count": "UPDATE fact_work_items SET (status, attempt_count) = ('pending', attempt_count + 1) WHERE stage = 'projector'",
		// A SET list ends at WHERE, FROM and RETURNING: a CASE yielding 0 after
		// any of them belongs to that clause, not to the assignment.
		"case in where": "UPDATE fact_work_items SET attempt_count = attempt_count + 1 " +
			"WHERE stage = 'projector' AND CASE WHEN status = 'failed' THEN 0 ELSE 1 END = 0",
		"case in from": "UPDATE fact_work_items SET attempt_count = attempt_count + 1 " +
			"FROM (SELECT CASE WHEN true THEN 0 END AS n) AS zero WHERE stage = 'projector'",
		"case in returning": "INSERT INTO fact_work_items VALUES ('projector') ON CONFLICT (work_item_id) DO UPDATE " +
			"SET attempt_count = fact_work_items.attempt_count + 1 RETURNING CASE WHEN status = 'failed' THEN 0 ELSE 1 END",
	} {
		if lowersProjectorAttemptCount(text) {
			t.Errorf("lowering matcher flagged the clean %s statement:\n%s", name, text)
		}
	}
}

// TestEveryProjectorFenceNamesWorkItemID fails when a projector statement
// fences on lease_owner and attempt_count without the work row id: a stale
// holder of one row would then match a sibling row of the same scope
// generation claimed at the same attempt (#11185 trace F1c).
func TestEveryProjectorFenceNamesWorkItemID(t *testing.T) {
	t.Parallel()

	var fenced []string
	sites := 0
	for name, text := range sqlDeclarations(t, ".", false) {
		total, unscoped := projectorAttemptFences(text)
		if total == 0 {
			continue
		}
		sites += total
		fenced = append(fenced, name[strings.LastIndex(name, ":")+1:])
		if unscoped != 0 {
			t.Errorf("%s has %d projector fence site(s) without work_item_id", name, unscoped)
		}
	}
	// Thirteen fence sites ship today (supersedeRunningProjectorWorkQuery holds
	// two; #11357 added goScopeActiveForFailQuery and goScopeActiveForFailLockScopeQuery).
	// A matcher that stops finding them must fail, not pass; a new fence
	// statement updates this count.
	if sites != 13 {
		t.Errorf("fence scan found %d projector fence sites in %v, want 13", sites, fenced)
	}
	// The scan must find the shipped fences, or it proves nothing.
	for _, want := range []string{
		"ackProjectorWorkItemQuery", "heartbeatProjectorWorkQuery", "retryProjectorWorkQuery",
		"retryProjectorWorkWithAdmissionWaitQuery", "retryProjectorWorkWithSourcePacedWaitQuery",
		"failProjectorWorkQuery", "goScopeActiveForFailQuery", "goScopeActiveForFailLockScopeQuery",
		"markProjectorAckSupersededQuery", "supersedeRunningProjectorWorkQuery",
		"markProjectorDeltaBaselineRefusedQuery", "markProjectionWriteStartedQuery",
	} {
		if !slices.Contains(fenced, want) {
			t.Errorf("fence scan did not find %s (found %v)", want, fenced)
		}
	}
}

// TestNoWriterLowersProjectorAttemptCount fails when a statement that can
// write projector rows assigns attempt_count 0: attempt_count is the claim
// fence, and a lowered count lets a stale holder of an earlier claim match a
// later claim of the same row (#11185 traces F1a and F1b). It reads the
// package-level constant and variable initializers of this package, its
// subpackages and the admin store, so it does not see SQL a function builds.
func TestNoWriterLowersProjectorAttemptCount(t *testing.T) {
	t.Parallel()

	decls := sqlDeclarations(t, ".", true)
	for name, text := range sqlDeclarations(t, filepath.Join("..", "..", "query", "admin", "store"), false) {
		decls[name] = text
	}
	scanned := 0
	for name, text := range decls {
		if strings.Contains(text, "'projector'") && strings.Contains(text, "attempt_count") {
			scanned++
		}
		if lowersProjectorAttemptCount(text) {
			t.Errorf("%s lowers a projector row's attempt_count, the claim fence", name)
		}
	}
	if scanned == 0 {
		t.Fatal("the lowering scan read no projector statement")
	}
}
