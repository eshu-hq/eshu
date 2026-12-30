// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"cmp"
	"regexp"
	"strings"
	"testing"
)

// The reducer exemption of the #11185 lowering guard. Reducer writers reset
// attempt_count on purpose, so the guard lets a fact_work_items lowering pass
// only when its rows are provably reducer rows: stage = 'reducer' is a
// conjunct of the UPDATE's WHERE on the UPDATE target, or of the WHERE of the
// CTE whose work_item_id the UPDATE joins to the target's. The target is named
// by its alias, or by its table name when it has none. Every other shape,
// including an upsert's DO UPDATE, counts as able to reach projector rows.

var (
	// workItemWritePattern matches a statement that writes the work table.
	workItemWritePattern = regexp.MustCompile(`(?i)\b(?:UPDATE|INSERT\s+INTO)\s+(?:ONLY\s+)?(?:[\w"]+\.)?"?fact_work_items\b`)
	// reducerStagePinPattern matches a conjunct that pins stage to the reducer
	// literal and captures its qualifier. It is read on the unblanked text,
	// which keeps the literal.
	reducerStagePinPattern = regexp.MustCompile(`(?i)\b(?:WHERE|AND)\s+((?:\w+\.)?)stage\s*=\s*'reducer'`)
	// updateTargetPattern matches the end of the text before a SET keyword:
	// UPDATE, the target table and its alias. DO UPDATE names no table.
	updateTargetPattern = regexp.MustCompile(`(?i)\bUPDATE\s+(?:ONLY\s+)?(?:\w+\.)?(\w+)(?:\s+(?:AS\s+)?(\w+))?\s*$`)
	// rowIDJoinPattern matches a conjunct equating two qualified row ids.
	rowIDJoinPattern = regexp.MustCompile(`(?i)\b(?:WHERE|AND)\s+(\w+)\.work_item_id\s*=\s*(\w+)\.work_item_id\b`)
	// updateSourcePattern matches an UPDATE's first FROM item and its alias.
	updateSourcePattern = regexp.MustCompile(`(?i)^FROM\s+(\w+)(?:\s+(?:AS\s+)?(\w+))?`)
	// cteRelationPattern matches a CTE's FROM that leads with the work table,
	// and captures the word after it: its alias when it has one.
	cteRelationPattern = regexp.MustCompile(`(?i)^FROM\s+(?:ONLY\s+)?(?:\w+\.)?fact_work_items\b(?:\s+(?:AS\s+)?(\w+))?`)
	// cteRowIDPattern matches a CTE whose first selected column is a row id,
	// and captures its qualifier.
	cteRowIDPattern     = regexp.MustCompile(`(?i)^\s*SELECT\s+(?:(\w+)\.)?work_item_id\s*(?:,|$)`)
	fromKeywordPattern  = regexp.MustCompile(`(?i)\bFROM\b`)
	orKeywordPattern    = regexp.MustCompile(`(?i)\bOR\b`)
	unionKeywordPattern = regexp.MustCompile(`(?i)\bUNION\b`)
)

// whereClause is one WHERE clause: its bounds and parenthesis depth.
type whereClause struct{ start, end, depth int }

// firstWhere returns the first WHERE at depth at or after from, within the
// same statement part: a semicolon or a closing parenthesis of an outer group
// before it ends the search.
func firstWhere(clean string, depths []int, depth, from int) (whereClause, bool) {
	wheres := whereKeywordPattern.FindAllStringIndex(clean, -1)
	for i := from; i < len(clean); i++ {
		if depths[i] < depth || (depths[i] == depth && clean[i] == ';') {
			break
		}
		if depths[i] != depth {
			continue
		}
		for _, where := range wheres {
			if where[0] != i {
				continue
			}
			start, end, ok := enclosingWhere(clean, depths, wheres, where[1])
			return whereClause{start: start, end: end, depth: depth}, ok
		}
	}
	return whereClause{}, false
}

// conjuncts returns the matches of pattern in text that are conjuncts of the
// clause: at its depth, outside comments and strings. A clause with an OR at
// its own depth has none.
func (w whereClause) conjuncts(pattern *regexp.Regexp, text, clean string, depths []int) [][]string {
	for _, or := range orKeywordPattern.FindAllStringIndex(clean[w.start:w.end], -1) {
		if depths[w.start+or[0]] == w.depth {
			return nil
		}
	}
	var found [][]string
	for _, m := range pattern.FindAllStringSubmatchIndex(text, -1) {
		if m[0] < w.start || m[0] >= w.end || depths[m[0]] != w.depth || clean[m[0]] == ' ' {
			continue
		}
		groups := make([]string, 0, len(m)/2)
		for i := 0; i < len(m); i += 2 {
			groups = append(groups, text[m[i]:m[i+1]])
		}
		found = append(found, groups)
	}
	return found
}

// pinsStage reports whether a conjunct of w pins stage to the reducer literal,
// unqualified or qualified by ref, the relation whose rows must be reducer
// rows.
func (w whereClause) pinsStage(ref, text, clean string, depths []int) bool {
	for _, pin := range w.conjuncts(reducerStagePinPattern, text, clean, depths) {
		if qualifier := strings.TrimSuffix(pin[1], "."); qualifier == "" || qualifier == ref {
			return true
		}
	}
	return false
}

// pinsReducerRows reports whether the rows written by the SET list that runs
// from set to from are pinned to the reducer stage.
func pinsReducerRows(text, clean string, depths []int, set, from int) bool {
	target := updateTargetPattern.FindStringSubmatch(clean[:set])
	if target == nil {
		return false
	}
	ref := cmp.Or(target[2], target[1])
	where, ok := firstWhere(clean, depths, depths[set], from)
	if !ok {
		return false
	}
	if where.pinsStage(ref, text, clean, depths) {
		return true
	}
	source := updateSourcePattern.FindStringSubmatch(clean[from:where.start])
	if source == nil {
		return false
	}
	name := source[1]
	alias := cmp.Or(source[2], name)
	for _, join := range where.conjuncts(rowIDJoinPattern, text, clean, depths) {
		left, right := join[1], join[2]
		if alias != ref && ((left == alias && right == ref) || (left == ref && right == alias)) {
			return cteSelectsReducerRows(text, clean, depths, name)
		}
	}
	return false
}

// cteSelectsReducerRows reports whether the CTE name leads its FROM with
// fact_work_items, selects that relation's work_item_id first, has stage =
// 'reducer' on it as a conjunct of its own WHERE, and has no UNION arm.
func cteSelectsReducerRows(text, clean string, depths []int, name string) bool {
	head := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\s+AS\s+(?:(?:NOT\s+)?MATERIALIZED\s+)?\(`)
	open := head.FindStringIndex(clean)
	if open == nil {
		return false
	}
	depth := depths[open[1]]
	end := open[1]
	for end < len(clean) && depths[end+1] >= depth {
		end++
	}
	for _, union := range unionKeywordPattern.FindAllStringIndex(clean[open[1]:end], -1) {
		if depths[open[1]+union[0]] == depth {
			return false
		}
	}
	where, ok := firstWhere(clean, depths, depth, open[1])
	if !ok {
		return false
	}
	for _, from := range fromKeywordPattern.FindAllStringIndex(clean[open[1]:where.start], -1) {
		start := open[1] + from[0]
		if depths[start] != depth {
			continue
		}
		relation := cteRelationPattern.FindStringSubmatch(clean[start:where.start])
		rowID := cteRowIDPattern.FindStringSubmatch(clean[open[1]:start])
		if relation == nil || rowID == nil {
			return false
		}
		ref := cmp.Or(relation[1], "fact_work_items")
		return (rowID[1] == "" || rowID[1] == ref) && where.pinsStage(ref, text, clean, depths)
	}
	return false
}

// TestProjectorLoweringGuardReducerExemption is the seeded RED/GREEN pair for
// the statements that lower attempt_count without naming 'projector'.
func TestProjectorLoweringGuardReducerExemption(t *testing.T) {
	t.Parallel()

	const update = "UPDATE fact_work_items AS work SET attempt_count = 0 "
	const join = update + "FROM target WHERE work.work_item_id = target.work_item_id"
	const pinned = "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer') "
	for name, text := range map[string]string{
		"bound stage":   "UPDATE fact_work_items SET attempt_count = 0 WHERE stage = $1",
		"listed stage":  update + "WHERE stage IN ('reducer', $1)",
		"no stage":      "UPDATE public.fact_work_items AS work SET attempt_count = 0 WHERE work.work_item_id = $1",
		"no where":      "UPDATE fact_work_items SET attempt_count = 0",
		"upsert":        "INSERT INTO fact_work_items (work_item_id) VALUES ($1) ON CONFLICT (work_item_id) DO UPDATE SET attempt_count = 0",
		"ored pin":      update + "WHERE work_item_id = $1 AND stage = 'reducer' OR stage = $2",
		"commented pin": update + "WHERE work_item_id = $1 -- AND stage = 'reducer'\n",
		"pin in subquery": update + "WHERE work_item_id = $1 " +
			"AND EXISTS (SELECT 1 FROM fact_work_items AS other WHERE other.stage = 'reducer')",
		"second update unpinned": "WITH a AS (" + update + "WHERE stage = 'reducer' RETURNING 1) " +
			update + "WHERE work_item_id = $1",
		"unpinned cte": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE work_item_id = $1) " + join,
		"pinned cte joined by scope": "WITH target AS (SELECT scope_id FROM fact_work_items WHERE stage = 'reducer') " +
			update + "FROM target WHERE work.scope_id = target.scope_id",
		"pinned cte ored join": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer') " +
			join + " OR work.scope_id = $1",
		"row id joined to another source": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer') " +
			update + "FROM target, other WHERE work.work_item_id = other.work_item_id",
		"source joined to itself": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer') " +
			update + "FROM target WHERE target.work_item_id = target.work_item_id",
		"unpinned union arm": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer' " +
			"UNION SELECT work_item_id FROM fact_work_items WHERE work_item_id = $1) " + join,
		"stage pinned on a from relation": update + "FROM fact_work_items AS r " +
			"WHERE r.stage = 'reducer' AND work.stage = 'projector' AND work.scope_id = r.scope_id",
		"table name beside a target alias": update + "FROM fact_work_items " +
			"WHERE fact_work_items.stage = 'reducer' AND work.scope_id = fact_work_items.scope_id",
		"upsert pinned on excluded": "INSERT INTO fact_work_items (work_item_id) VALUES ($1) " +
			"ON CONFLICT (work_item_id) DO UPDATE SET attempt_count = 0 WHERE excluded.stage = 'reducer'",
		"upsert pinned unqualified": "INSERT INTO fact_work_items (work_item_id) VALUES ($1) " +
			"ON CONFLICT (work_item_id) DO UPDATE SET attempt_count = 0 WHERE stage = 'reducer'",
		"source named like the target": pinned + "UPDATE fact_work_items AS target SET attempt_count = 0 FROM target " +
			"WHERE target.work_item_id = target.work_item_id",
		"join that skips the target": pinned + update + "FROM target, other WHERE target.work_item_id = other.work_item_id",
		"cte pinned on a joined relation": "WITH target AS (SELECT w.work_item_id FROM fact_work_items AS w " +
			"JOIN fact_work_items AS r ON r.scope_id = w.scope_id WHERE r.stage = 'reducer') " + join,
		"cte selecting a joined row id": "WITH target AS (SELECT r.work_item_id FROM fact_work_items AS w " +
			"JOIN fact_work_items AS r ON r.scope_id = w.scope_id WHERE w.stage = 'reducer') " + join,
		"cte renaming another column": "WITH target AS (SELECT scope_id AS work_item_id FROM fact_work_items " +
			"WHERE stage = 'reducer') " + join,
		"cte led by another relation": "WITH target AS (SELECT work_item_id FROM other AS w, fact_work_items AS r " +
			"WHERE stage = 'reducer') " + join,
		"cte over another table": "WITH target AS (SELECT work_item_id FROM other_queue WHERE stage = 'reducer') " + join,
	} {
		if !lowersProjectorAttemptCount(text) {
			t.Errorf("lowering matcher missed the seeded %s violation:\n%s", name, text)
		}
	}
	for name, text := range map[string]string{
		"pinned": update + "WHERE work.work_item_id = $1 AND work.stage = 'reducer'",
		"pinned after from": update + "FROM locked " +
			"WHERE stage = 'reducer' AND work.work_item_id = locked.work_item_id RETURNING 1",
		"pinned cte": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE work_item_id = $1 " +
			"AND stage = 'reducer' FOR UPDATE) " + join,
		"pinned aliased cte": "WITH other AS (SELECT 1), picked AS MATERIALIZED (SELECT work_item_id FROM fact_work_items " +
			"WHERE stage = 'reducer' AND work_item_id IN (SELECT $1 UNION SELECT $2)) " +
			update + "FROM picked AS target WHERE target.work_item_id = work.work_item_id AND (status = 'a' OR status = 'b')",
		"pinned beside a projector literal": "WITH busy AS (SELECT 1 FROM fact_work_items WHERE stage = 'projector') " +
			update + "WHERE work.stage = 'reducer'",
		"pinned by table name":     "UPDATE fact_work_items SET attempt_count = 0 WHERE fact_work_items.stage = 'reducer'",
		"pinned by implicit alias": "UPDATE ONLY public.fact_work_items w SET attempt_count = 0 WHERE w.stage = 'reducer'",
		"pinned cte by relation alias": "WITH target AS (SELECT w.work_item_id FROM public.fact_work_items AS w " +
			"WHERE w.stage = 'reducer' FOR UPDATE) " + join,
		"pinned cte by relation name": "WITH target AS (SELECT work_item_id FROM fact_work_items " +
			"WHERE fact_work_items.stage = 'reducer') " + join,
		"pinned cte with joins": "WITH target AS (SELECT w.work_item_id, w.status FROM fact_work_items AS w " +
			"JOIN ingestion_scopes AS s ON s.scope_id = w.scope_id WHERE w.stage = 'reducer') " + join,
		"pinned cte joined to the table name": "WITH target AS (SELECT work_item_id FROM fact_work_items WHERE stage = 'reducer') " +
			"UPDATE fact_work_items SET attempt_count = 0 FROM target WHERE target.work_item_id = fact_work_items.work_item_id",
		"other table": "UPDATE changed_since_link_queue SET attempt_count = 0 WHERE scope_id = $1",
		"raise":       "UPDATE fact_work_items SET attempt_count = attempt_count + 1 WHERE stage = $1",
	} {
		if lowersProjectorAttemptCount(text) {
			t.Errorf("lowering matcher flagged the clean %s statement:\n%s", name, text)
		}
	}
}
