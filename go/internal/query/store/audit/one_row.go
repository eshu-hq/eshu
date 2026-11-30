// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// OneRowClass is what an empty PostgreSQL database returns for one statement,
// read from the outermost query block of its scrubbed text. The Recorder
// answers each statement by its class, so a probe walks a production store the
// way an empty database would: a single-row read of a statement that always
// returns one row (an EXISTS, a set_config, an ungrouped count) gets that row,
// and only a statement that can return zero rows gets an empty answer.
type OneRowClass int

const (
	// ClassUndecided is a statement the classifier cannot place: a set
	// operator, a grouped or windowed aggregate, a FROM item that is not a
	// plain relation, a non-SELECT block, or text it cannot scrub. It answers
	// empty and is flagged, so a single-row read of it fails unless a test
	// pins it.
	ClassUndecided OneRowClass = iota
	// ClassRows reads plain relations with no aggregate, so an empty database
	// returns no row: it answers empty (sql.ErrNoRows for a single-row read).
	ClassRows
	// ClassSetConfig is a whole statement SELECT set_config('<name>',
	// <literal|$n>, <true|false>): it answers one row holding the value.
	ClassSetConfig
	// ClassNoFrom has no depth-zero FROM, WHERE, GROUP BY, HAVING, LIMIT,
	// OFFSET or set operator and no set-returning call in its select list
	// (SELECT EXISTS (...)): it answers one row of zero values.
	ClassNoFrom
	// ClassUngroupedAggregate has a depth-zero FROM and an aggregate call in
	// its select list, with no window, set-returning call, GROUP BY, HAVING,
	// LIMIT, OFFSET or set operator: it answers one row of zero values, as
	// count(*) does. A zero value can differ from what an empty database
	// returns (COALESCE(bool_and(...), TRUE) is true there), and an EXISTS
	// inside an aggregate stays false in the Found state.
	ClassUngroupedAggregate
)

var oneRowClassNames = [...]string{"undecided", "rows", "setConfig", "noFrom", "ungroupedAggregate"}

// String returns the class name the guards print.
func (c OneRowClass) String() string {
	if c < 0 || int(c) >= len(oneRowClassNames) {
		return "OneRowClass(" + strconv.Itoa(int(c)) + ")"
	}
	return oneRowClassNames[c]
}

// OneRow reports whether an empty database still returns exactly one row for
// the class: setConfig, noFrom and ungroupedAggregate.
func (c OneRowClass) OneRow() bool {
	return c == ClassSetConfig || c == ClassNoFrom || c == ClassUngroupedAggregate
}

// ClassifyOneRow returns the class of sql's outermost query block.
func ClassifyOneRow(sql string) OneRowClass { return oneRowPlanOf(sql).class }

// oneRowPlan is the class of one SQL text and, for setConfig, where its one
// row's value comes from: the literal, or the bind ordinal (1-based).
type oneRowPlan struct {
	class   OneRowClass
	literal string
	ordinal int
}

// value returns the set_config value for args.
func (p oneRowPlan) value(args []any) any {
	if p.ordinal == 0 {
		return p.literal
	}
	if p.ordinal > len(args) {
		return nil
	}
	return args[p.ordinal-1]
}

// oneRowPlans caches oneRowPlanOf per SQL text: the class depends on the text
// alone, and a replay records the same statements many times.
var oneRowPlans sync.Map

// oneRowPlanOf returns the plan of sql, from the cache when it holds one.
func oneRowPlanOf(sql string) oneRowPlan {
	if cached, ok := oneRowPlans.Load(sql); ok {
		return cached.(oneRowPlan)
	}
	plan := classifyOneRow(sql)
	oneRowPlans.Store(sql, plan)
	return plan
}

// setConfigStatement matches a whole SELECT set_config('<name>', <literal|$n>,
// <true|false>) on the clean view; group 1 is the literal value, group 2 the
// bind ordinal.
var setConfigStatement = regexp.MustCompile(`(?is)^\s*select\s+set_config\s*\(\s*'[^']*'\s*,\s*` +
	`(?:'((?:[^']|'')*)'|\$([1-9][0-9]*))\s*,\s*(?:true|false)\s*\)\s*;?\s*$`)

// oneRowAggregates is the closed list of aggregate functions an ungrouped
// select list may call: each returns one row over an empty input. It is every
// built-in aggregate in section 9.21 "Aggregate Functions" of the PostgreSQL 18
// documentation (Tables 9.62 to 9.65: general-purpose, statistics,
// ordered-set and hypothetical-set); TestOneRowAggregatesAreThePostgresBuiltins
// pins it to that list. The schema defines no aggregate of its own.
var oneRowAggregates = setOf(
	// Table 9.62, general-purpose.
	"any_value", "array_agg", "avg", "bit_and", "bit_or", "bit_xor", "bool_and", "bool_or", "count",
	"every", "json_agg", "json_agg_strict", "json_arrayagg", "json_object_agg", "json_object_agg_strict",
	"json_object_agg_unique", "json_object_agg_unique_strict", "json_objectagg", "jsonb_agg",
	"jsonb_agg_strict", "jsonb_object_agg", "jsonb_object_agg_strict", "jsonb_object_agg_unique",
	"jsonb_object_agg_unique_strict", "max", "min", "range_agg", "range_intersect_agg", "string_agg",
	"sum", "xmlagg",
	// Table 9.63, statistics.
	"corr", "covar_pop", "covar_samp", "regr_avgx", "regr_avgy", "regr_count", "regr_intercept",
	"regr_r2", "regr_slope", "regr_sxx", "regr_sxy", "regr_syy", "stddev", "stddev_pop",
	"stddev_samp", "var_pop", "var_samp", "variance",
	// Tables 9.64 and 9.65, ordered-set and hypothetical-set (WITHIN GROUP).
	"mode", "percentile_cont", "percentile_disc", "cume_dist", "dense_rank", "percent_rank", "rank")

// setReturningFunctions is the closed list of set-returning functions a
// select list with no FROM may not call: each can return zero or many rows.
var setReturningFunctions = setOf("generate_series", "generate_subscripts", "unnest",
	"json_array_elements", "json_array_elements_text", "jsonb_array_elements", "jsonb_array_elements_text",
	"json_each", "json_each_text", "jsonb_each", "jsonb_each_text", "json_object_keys", "jsonb_object_keys",
	"json_to_recordset", "jsonb_to_recordset", "json_populate_recordset", "jsonb_populate_recordset",
	"jsonb_path_query", "regexp_matches", "regexp_split_to_table", "string_to_table")

// selectListEnd is every depth-zero word that ends a select list.
var selectListEnd = setOf("from", "where", "group", "having", "window", "order", "limit", "offset",
	"fetch", "for", "union", "intersect", "except", "into")

// classifyOneRow returns the plan of sql's outermost block.
func classifyOneRow(sql string) oneRowPlan {
	clean, masked, err := scrub(sql)
	if err != nil {
		return oneRowPlan{class: ClassUndecided}
	}
	if m := setConfigStatement.FindStringSubmatchIndex(clean); m != nil {
		if m[2] >= 0 {
			return oneRowPlan{class: ClassSetConfig, literal: strings.ReplaceAll(clean[m[2]:m[3]], "''", "'")}
		}
		n, _ := strconv.Atoi(clean[m[4]:m[5]])
		return oneRowPlan{class: ClassSetConfig, ordinal: n}
	}
	text := strings.ToLower(blankNonClauseFrom(masked))
	return oneRowPlan{class: classifyBlock(text, 0, len(text), nil, 0)}
}

// classifyBlock classifies the query block text[lo:hi]: an optional WITH list
// and the SELECT it binds. ctes carries the bodies of enclosing WITH lists, so
// a FROM item naming a CTE whose own block reads rows is a plain relation.
func classifyBlock(text string, lo, hi int, ctes map[string]span, depth int) OneRowClass {
	if depth > 8 {
		return ClassUndecided
	}
	i := skipSpaces(text, lo)
	if hasWordAt(text, i, "with") {
		var ok bool
		if ctes, i, ok = withList(text, i+len("with"), hi, ctes); !ok {
			return ClassUndecided
		}
	}
	if !hasWordAt(text, i, "select") {
		return ClassUndecided
	}
	body := i + len("select")
	words := depthZeroWords(text, body, hi)
	has := func(names ...string) bool {
		for _, w := range words {
			for _, name := range names {
				if w.word == name {
					return true
				}
			}
		}
		return false
	}
	if has("union", "intersect", "except") {
		return ClassUndecided
	}
	listEnd, from, fromEnd := hi, -1, hi
	for _, w := range words {
		if listEnd == hi && selectListEnd[w.word] {
			listEnd = w.at
		}
		if w.word == "from" && from < 0 {
			from = w.at + len("from")
		} else if _, ends := fromListEnd[w.word]; ends && from >= 0 && fromEnd == hi {
			fromEnd = w.at
		}
	}
	calls := selectListCalls(text, body, listEnd)
	if from < 0 {
		if has("where", "group", "having", "limit", "offset", "fetch") || calls.setReturning {
			return ClassUndecided
		}
		return ClassNoFrom
	}
	if calls.aggregate {
		if calls.over || calls.setReturning || has("group", "having", "limit", "offset", "fetch") {
			return ClassUndecided
		}
		return ClassUngroupedAggregate
	}
	if !plainFromList(text, from, fromEnd, ctes, depth) {
		return ClassUndecided
	}
	return ClassRows
}

// withList reads the CTE list that starts at i (just after WITH) up to the
// block it binds, and returns outer widened with each CTE body and the index
// of that block. It reports false on a list it cannot read.
func withList(text string, i, hi int, outer map[string]span) (map[string]span, int, bool) {
	ctes := make(map[string]span, len(outer))
	for name, body := range outer {
		ctes[name] = body
	}
	i = skipSpaces(text, i)
	if hasWordAt(text, i, "recursive") {
		i = skipSpaces(text, i+len("recursive"))
	}
	for {
		if i >= hi || !isWordStart(text, i) {
			return nil, 0, false
		}
		name := wordAt(text, i, hi)
		i = skipSpaces(text, i+len(name))
		if i < hi && text[i] == '(' {
			if i = closeOf(text, i); i < 0 {
				return nil, 0, false
			}
			i = skipSpaces(text, i+1)
		}
		for _, w := range []string{"as", "not", "materialized"} {
			if hasWordAt(text, i, w) {
				i = skipSpaces(text, i+len(w))
			}
		}
		if i >= hi || text[i] != '(' {
			return nil, 0, false
		}
		closeAt := closeOf(text, i)
		if closeAt < 0 || closeAt >= hi {
			return nil, 0, false
		}
		ctes[name] = span{i + 1, closeAt}
		i = skipSpaces(text, closeAt+1)
		if i < hi && text[i] == ',' {
			i = skipSpaces(text, i+1)
			continue
		}
		return ctes, i, true
	}
}

// blockWord is one depth-zero word of a block and its index.
type blockWord struct {
	word string
	at   int
}

// depthZeroWords returns the words of text[lo:hi] outside every parenthesis,
// with the FROM of IS [NOT] DISTINCT FROM and the GROUP of an ordered-set
// aggregate's WITHIN GROUP (WITHIN right after a ")" and GROUP right before a
// "(") dropped: neither is a clause.
func depthZeroWords(text string, lo, hi int) []blockWord {
	var out []blockWord
	depth := 0
	for i := lo; i < hi; i++ {
		switch c := text[i]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && isWordStart(text, i):
			w := wordAt(text, i, hi)
			prev, prevAt := "", 0
			if len(out) > 0 {
				prev, prevAt = out[len(out)-1].word, out[len(out)-1].at
			}
			// A real WITHIN GROUP follows an aggregate's argument list and
			// opens its own "(ORDER BY ...)"; within is an unreserved keyword,
			// so an alias or column named within, even after a ")", is not
			// one: a GROUP BY follows it. Scrubbing blanked any comment.
			next := skipSpaces(text, i+len(w))
			withinGroup := w == "group" && prev == "within" && precededByClose(text, prevAt) &&
				next < hi && text[next] == '('
			notClause := (w == "from" && prev == "distinct") || withinGroup
			if !notClause {
				out = append(out, blockWord{w, i})
			}
			i += len(w) - 1
		}
	}
	return out
}

// precededByClose reports whether the last non-space byte before at is ")".
func precededByClose(text string, at int) bool {
	i := lastNonSpace(text, at)
	return i >= 0 && text[i] == ')'
}

// listCalls is what a select list calls outside its subqueries.
type listCalls struct{ aggregate, setReturning, over bool }

// selectListCalls scans the select list text[lo:hi] outside every subquery
// (a parenthesis holding its own SELECT, FROM, WITH or VALUES) for an
// aggregate call, a set-returning call, and an OVER window.
func selectListCalls(text string, lo, hi int) listCalls {
	var out listCalls
	for i := lo; i < hi; i++ {
		if text[i] == '(' && opensSubquery(text, i) {
			closeAt := closeOf(text, i)
			if closeAt < i {
				return out
			}
			i = closeAt
			continue
		}
		if !isWordStart(text, i) {
			continue
		}
		w := wordAt(text, i, hi)
		next := skipSpaces(text, i+len(w))
		call := next < hi && text[next] == '('
		switch {
		case call && oneRowAggregates[w]:
			out.aggregate = true
		case call && setReturningFunctions[w]:
			out.setReturning = true
		case w == "over":
			out.over = true
		}
		i += len(w) - 1
	}
	return out
}

// plainFromList reports whether every item of the FROM list text[lo:hi] (split
// at depth-zero commas and JOIN keywords) is a plain relation: a name that is
// not a function call, or a CTE whose own block reads rows. An empty database
// then returns no row for any join of them.
func plainFromList(text string, lo, hi int, ctes map[string]span, depth int) bool {
	starts := []int{lo}
	level := 0
	for i := lo; i < hi; i++ {
		switch c := text[i]; {
		case c == '(':
			level++
		case c == ')':
			level--
		case level == 0 && c == ',':
			starts = append(starts, i+1)
		case level == 0 && isWordStart(text, i):
			w := wordAt(text, i, hi)
			if w == "join" {
				starts = append(starts, i+len(w))
			}
			i += len(w) - 1
		}
	}
	for _, start := range starts {
		i := skipSpaces(text, start)
		for _, prefix := range []string{"lateral", "only"} {
			if hasWordAt(text, i, prefix) {
				i = skipSpaces(text, i+len(prefix))
			}
		}
		if i >= hi || !isWordStart(text, i) {
			return false // a derived table or a VALUES list can return rows of its own
		}
		name := wordAt(text, i, hi)
		end := i + len(name)
		for end+1 < hi && text[end] == '.' && isWordByte(text[end+1]) {
			end += 1 + len(wordAt(text, end+1, hi))
		}
		if next := skipSpaces(text, end); next < hi && text[next] == '(' {
			return false // a function in FROM can return rows of its own
		}
		if body, ok := ctes[name]; ok && end == i+len(name) &&
			classifyBlock(text, body.start, body.end, ctes, depth+1) != ClassRows {
			return false
		}
	}
	return true
}

func setOf(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}
