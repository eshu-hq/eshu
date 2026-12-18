// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

import (
	"math"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// entityOperation keeps the db.operation label the unscoped entity search
// uses, distinct from the file search so dashboards can split them.
const entityOperation = "search_entity_content_any_repo_page"

// These are the statements of the content_entities shape: the same budgeted
// walk over content_entities instead of content_files (#7730). The key order is
// (repo_id, relative_path, start_line, entity_id) — the walk-order index
// content_entities_repo_path_start_idx serves it — and the keyset predicate
// carries all four parts because several entities share one file: resuming on
// the file key alone would return the cursor's filemates twice. The hit
// projection carries the payload the old single statement returned
// (source_cache and metadata), so an exact page equals the old page row for
// row; the file walk omits bodies, the entity walk cannot.
//
// Arguments mirror the file statements with the longer key: a step takes $1
// pattern, $2 window rows, $3 matches wanted, then for the "after" form $4
// cursor repo_id, $5 cursor relative_path, $6 cursor start_line, $7 cursor
// entity_id. A tail takes $1 pattern, $2 matches wanted, then for the "after"
// form $3/$4/$5/$6.
const (
	entityColumnsFromContent = `entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, coalesce(language, ''), coalesce(source_cache, ''), metadata`
	entityColumnsIn          = `entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, language, source_cache, metadata`
	entityKeyOrder           = `repo_id, relative_path, start_line, entity_id`
	entityKeysetAfter        = `(repo_id, relative_path, start_line, entity_id) > ($4::text, $5::text, $6::integer, $7::text)`
	entityTailKeysetAfter    = `(repo_id, relative_path, start_line, entity_id) > ($3::text, $4::text, $5::integer, $6::text)`
	entityEdgeDefaults       = `'edge', entity_id, repo_id, relative_path, '', '', start_line, 0, '', '', NULL`
)

// entityNonLockfilePred is the partial-index predicate of migration 526,
// emitted verbatim so the planner can choose
// content_entities_source_non_lockfile_trgm_idx (#12975).
var entityNonLockfilePred = migrations.ContentEntitiesNonLockfilePredicateSQL("")

// buildEntityStepSQL builds one key-ordered window statement, mirroring
// files.go: the inner head window (LIMIT $2) and the edge branch stay
// unfiltered over the key order so the edge keeps its Index-Only Scan and
// the probe stays bounded to $2 rows. A non-empty pred rides only on the
// outer WHERE beside the pattern test, so a lockfile-only probe returns
// zero hits cheaply and skipContinuationOnEmptyProbe jumps straight to
// the partial-index tail instead of re-scanning lockfile prefixes.
func buildEntityStepSQL(pred string, after bool) string {
	where := ""
	if after {
		where = "WHERE " + entityKeysetAfter
	}
	outer := "WHERE source_cache ILIKE '%' || $1 || '%'"
	if pred != "" {
		outer += "\n   AND " + pred
	}
	return "\n(SELECT 'hit' AS kind, " + entityColumnsFromContent + "\n" +
		" FROM (SELECT " + entityColumnsIn + "\n" +
		"       FROM content_entities\n" +
		"       " + where + "\n" +
		"       ORDER BY " + entityKeyOrder + "\n" +
		"       LIMIT $2::bigint) head\n" +
		" " + outer + "\n" +
		" ORDER BY " + entityKeyOrder + "\n" +
		" LIMIT $3::bigint)\n" +
		"UNION ALL\n" +
		"(SELECT " + entityEdgeDefaults + "\n" +
		" FROM content_entities\n" +
		" " + where + "\n" +
		" ORDER BY " + entityKeyOrder + "\n" +
		" OFFSET ($2::bigint - 1) LIMIT 1)"
}

// buildEntityTailSQL builds one trigram tail statement with an optional
// partial-index predicate.
func buildEntityTailSQL(pred string, after bool) string {
	where := "WHERE source_cache ILIKE '%' || $1 || '%'"
	if after {
		where = "WHERE " + entityTailKeysetAfter + "\n  AND source_cache ILIKE '%' || $1 || '%'"
	}
	if pred != "" {
		where += "\n  AND " + pred
	}
	return "\nSELECT 'hit' AS kind, " + entityColumnsFromContent + "\n" +
		"FROM content_entities\n" +
		where + "\n" +
		"ORDER BY " + entityKeyOrder + "\n" +
		"LIMIT $2::bigint"
}

// buildEntityUnorderedSQL builds the trigram-first unordered statement: no
// ORDER BY and no kind column, $1 pattern and $2 limit.
func buildEntityUnorderedSQL(pred string) string {
	where := "WHERE source_cache ILIKE '%' || $1 || '%'"
	if pred != "" {
		where += "\n  AND " + pred
	}
	return "\nSELECT " + entityColumnsFromContent + "\n" +
		"FROM content_entities\n" +
		where + "\n" +
		"LIMIT $2::bigint"
}

var (
	entityStepFirstSQL     = buildEntityStepSQL(entityNonLockfilePred, false)
	entityStepAfterSQL     = buildEntityStepSQL(entityNonLockfilePred, true)
	entityTailFirstSQL     = buildEntityTailSQL(entityNonLockfilePred, false)
	entityTailAfterSQL     = buildEntityTailSQL(entityNonLockfilePred, true)
	entityUnorderedSQL     = buildEntityUnorderedSQL(entityNonLockfilePred)
	entityStepFirstFullSQL = buildEntityStepSQL("", false)
	entityStepAfterFullSQL = buildEntityStepSQL("", true)
	entityTailFirstFullSQL = buildEntityTailSQL("", false)
	entityTailAfterFullSQL = buildEntityTailSQL("", true)
	entityUnorderedFullSQL = buildEntityUnorderedSQL("")
)

// entityShape is the content_entities table shape: four-column key
// (repo_id, relative_path, start_line, entity_id), querycontract.EntitySearchHit
// rows that keep their raw metadata, and the figures below.
var entityShape = shape[querycontract.EntitySearchHit, querycontract.SearchCursor]{
	table:          "content_entities",
	operation:      entityOperation,
	subject:        "entity content",
	name:           "unscoped entity search",
	contentKind:    "entity",
	partialMessage: "unscoped entity search returned a partial result",
	partialEvent:   "content_search.unscoped_entity_partial",
	// These are triple A of the #7009 S1 shim, measured on content_entities
	// in the QA environment ((#7009)
	// repeats the figures it names; the full S1 run is not committed; arbiter
	// ruling round 2, R2.1). Ordered window cost: an ordered
	// window costs 0.3 ms plus 0.34 us per row plus 10.2 ns per byte, so a
	// 1,000-row probe is about 5 ms and a 5,000-row step 18-43 ms, and
	// 400 ms (0.20 x budget) walks about 35,000 rows; smaller windows lose
	// decode at limit 200 to per-window round trips. Tail cost: the rare
	// bitmap tails cost 400-462 ms warm (517-578 ms cold), so the tail cap is
	// 0.80 x budget (1600 ms); the 13.1 MB value's recheck blocks a tail
	// cancel that fires 30-170 ms into the tail, and with these figures the
	// default tail timeout never lands there. Model: these figures keep
	// every class that is exact today exact at limit 10, warm and cold, with
	// a 1.25 cost margin; the file figures turn process_entries and
	// FeaturesTab partial. The former disclosed trade (R2.2) is gone since
	// #8002: the density-gated extension fills a decode-like limit-200 page
	// in one call. TestEntityPolicyClasses pins every class.
	// Stated at the 2000 ms default (#9306 ruling 2026-10-29: mechanical
	// x2.5 re-base from the 800 ms statement; explicit-budget behavior is
	// unchanged since newPlan divides by DefaultBudget. The entity default
	// inherits by construction; the measured proof is the file-route QA
	// baseline on 164,886 rows.)
	figures: figures{
		probeRows:   1000,
		stepRows:    5000,
		phaseOneCap: 400 * time.Millisecond,
		tailCap:     1600 * time.Millisecond,
		tailFloor:   375 * time.Millisecond,
		// Extension row allowance (#8002 cost-2 shim of 2026-10-14, QA
		// replica read of 2,721,216 rows): `decode` holds 135 matches in
		// rows 0-35,000 and 111 in rows 35,000-70,000, so 35,000 further
		// ordered rows fill a 201-match page without the tail.
		extensionRows: 35_000,
	},
	// Skip the ordered continuation on an empty trigram probe like the file
	// shape (#12975): the partial trigram tail answers directly instead of
	// detoasting key-ordered windows, lockfile rows included.
	skipContinuationOnEmptyProbe: true,
	stepFirst:                    entityStepFirstSQL,
	stepAfter:                    entityStepAfterSQL,
	tailFirst:                    entityTailFirstSQL,
	tailAfter:                    entityTailAfterSQL,
	keyArgs: func(c querycontract.SearchCursor) []any {
		return []any{c.RepoID, c.RelativePath, saturateCursorStartLine(c.StartLine), c.EntityID}
	},
	// A match keeps its raw metadata beside the row; the query layer decodes
	// it through its one metadata decode.
	scan: func(rows db.Rows) (string, querycontract.EntitySearchHit, error) {
		var (
			kind string
			hit  querycontract.EntitySearchHit
		)
		err := rows.Scan(&kind, &hit.Entity.EntityID, &hit.Entity.RepoID, &hit.Entity.RelativePath,
			&hit.Entity.EntityType, &hit.Entity.EntityName, &hit.Entity.StartLine, &hit.Entity.EndLine,
			&hit.Entity.Language, &hit.Entity.SourceCache, &hit.MetadataRaw)
		return kind, hit, err
	},
	edgeKey: func(hit querycontract.EntitySearchHit) querycontract.SearchCursor {
		return querycontract.SearchCursor{
			RepoID:       hit.Entity.RepoID,
			RelativePath: hit.Entity.RelativePath,
			StartLine:    hit.Entity.StartLine,
			EntityID:     hit.Entity.EntityID,
		}
	},
}

// entityShapeFull is entityShape over the full statement set, for
// include_lockfiles=true (#12975). It is derived by copy so the figures,
// scanner, and key binding cannot drift from the default shape.
var entityShapeFull = func() shape[querycontract.EntitySearchHit, querycontract.SearchCursor] {
	s := entityShape
	s.stepFirst = entityStepFirstFullSQL
	s.stepAfter = entityStepAfterFullSQL
	s.tailFirst = entityTailFirstFullSQL
	s.tailAfter = entityTailAfterFullSQL
	return s
}()

// entityShapeFor selects the entity shape for the caller's lockfile choice.
func entityShapeFor(opts SearchOptions) *shape[querycontract.EntitySearchHit, querycontract.SearchCursor] {
	if opts.IncludeLockfiles {
		return &entityShapeFull
	}
	return &entityShape
}

// saturateCursorStartLine clamps a cursor start line to the int32 range of
// the start_line column. A bare int32 conversion wraps out-of-range values:
// math.MaxInt64 becomes -1, which sorts before every row and resumes the
// walk from the wrong position, returning rows the caller already has.
// Saturation keeps the key-order comparison on the correct side of the key
// space: above MaxInt32 sorts past every storable row, below MinInt32 sorts
// before the first one.
func saturateCursorStartLine(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	// #nosec G115 -- v is clamped to the int32 range above before narrowing.
	return int32(v)
}

// entityPage turns a finished walk over content_entities into an EntityPage.
func entityPage(
	hits []querycontract.EntitySearchHit,
	more bool,
	p *partial[querycontract.SearchCursor],
) EntityPage {
	if p == nil {
		return EntityPage{Hits: hits, More: more}
	}
	return EntityPage{Hits: hits, Partial: &querycontract.SearchPartial{
		Reason:             p.reason,
		RowsScannedInOrder: p.rowsScannedInOrder,
		RowsMatched:        p.rowsMatched,
		Cursor:             p.cursor,
		BudgetMS:           p.budgetMS,
		ElapsedMS:          p.elapsedMS,
		OverrunMS:          p.overrunMS,
		Progressed:         p.progressed,
		Hint:               p.hint,
	}}
}
