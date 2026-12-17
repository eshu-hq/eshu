// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	selectPartitionLiveIndexesSQL = `
SELECT c.relname, pg_get_indexdef(i.indexrelid), COALESCE(array_to_string(c.reloptions, ','), ''),
       i.indisprimary, i.indisunique, i.indisvalid, i.indisready
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class t ON t.oid = i.indrelid
WHERE t.relname = 'fact_records'
  AND t.relnamespace = $1::regnamespace
ORDER BY c.relname ASC
`
	partitionShadowIndexNamesSQL = `
SELECT c.relname
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('i', 'I')
`
	partitionFKExistsSQL = `
SELECT convalidated
FROM pg_constraint
WHERE conrelid = $1::regclass
  AND conname = $2
`
	updatePartitionProgressIndexesSQL = `
UPDATE fact_records_partition_backfill_progress
SET indexes_built = indexes_built + $2,
    updated_at = NOW()
WHERE marker_name = $1
`
)

var partitionIndexDefHeadPattern = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+(\S+)\s+ON\s+\S+\s+(.*)$`)

// partitionShadowLiveIndex is one discovered live secondary index plus its
// parsed build plan.
type partitionShadowLiveIndex struct {
	name       string
	definition string
	reloptions string
	route      partitionIndexRoute
}

// partitionIndexBuild is one executable CREATE INDEX on one shadow target.
type partitionIndexBuild struct {
	name       string
	target     string
	definition string
}

// runIndexUnit builds one shadow secondary index (or one FK/ANALYZE step)
// per call. Index discovery runs once per pass from pg_index; every build
// is idempotent (IF NOT EXISTS plus an existence skip), so retries and
// concurrent passes converge. When every live secondary index, both
// outbound FKs (added NOT VALID, never validated here), and the parent
// ANALYZE are done, the phase flips to delta_drain; the dedicated
// validate_fks phase runs VALIDATE CONSTRAINT only after the drain reports
// zero pending deltas.
func (r *partitionBackfillRunner) runIndexUnit(ctx context.Context, report *Report) (bool, string, error) {
	if !r.loaded {
		indexes, err := loadPartitionLiveIndexes(ctx, r.database, r.target)
		if err != nil {
			return false, "", err
		}
		r.indexes = indexes
		r.loaded = true
	}
	builds, err := planPartitionIndexBuilds(r.target, r.indexes)
	if err != nil {
		return false, "", err
	}

	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return false, "", fmt.Errorf("begin fact_records partition index unit: %w", err)
	}
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if progress.phase != factRecordsPartitionPhaseIndexes {
		_ = tx.Rollback()
		return false, progress.phase, nil
	}

	next, err := nextPartitionBuild(ctx, tx, r.target, builds)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if next == nil {
		return r.finishPartitionIndexPhase(ctx, tx, report)
	}
	if err := executePartitionIndexBuild(ctx, tx, *next); err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if _, err := tx.ExecContext(ctx, updatePartitionProgressIndexesSQL, ReadyMarker, 1); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("update fact_records_partition_backfill_progress indexes: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit fact_records partition index build: %w", err)
	}
	report.IndexesBuilt++
	return false, factRecordsPartitionPhaseIndexes, nil
}

// loadPartitionLiveIndexes discovers every secondary index on live
// fact_records from the catalog. The primary key is skipped (the shadow
// carries its own composite PK); invalid or not-ready indexes are skipped
// (a failed CONCURRENTLY build is broken on live too); any other unique
// index fails closed.
func loadPartitionLiveIndexes(ctx context.Context, queryer db.Queryer, target partitionShadowTarget) ([]partitionShadowLiveIndex, error) {
	rows, err := queryer.QueryContext(ctx, selectPartitionLiveIndexesSQL, target.liveSchema)
	if err != nil {
		return nil, fmt.Errorf("select live fact_records indexes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var indexes []partitionShadowLiveIndex
	for rows.Next() {
		var (
			name       string
			definition string
			reloptions string
			primary    bool
			unique     bool
			valid      bool
			ready      bool
		)
		if err := rows.Scan(&name, &definition, &reloptions, &primary, &unique, &valid, &ready); err != nil {
			return nil, fmt.Errorf("scan live fact_records indexes: %w", err)
		}
		if primary {
			continue
		}
		if unique {
			return nil, fmt.Errorf("live fact_records index %q is unique: shadow leaf-local rebuild cannot preserve it", name)
		}
		if !valid || !ready {
			continue
		}
		route, err := routePartitionShadowIndex(name, definition)
		if err != nil {
			return nil, err
		}
		indexes = append(indexes, partitionShadowLiveIndex{name: name, definition: definition, reloptions: reloptions, route: route})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate live fact_records indexes: %w", err)
	}
	return indexes, nil
}

// planPartitionIndexBuilds expands every live index into its deterministic
// shadow builds: one parent-attached build for globals, one leaf-local
// build per owning family otherwise. An unrenderable definition fails
// closed: silently dropping an index would leave the shadow under-indexed.
// Two planned builds colliding on one truncated 63-byte name fail closed
// too: the second CREATE INDEX IF NOT EXISTS would no-op against the
// first and leave one target unindexed.
func planPartitionIndexBuilds(target partitionShadowTarget, indexes []partitionShadowLiveIndex) ([]partitionIndexBuild, error) {
	var builds []partitionIndexBuild
	seen := map[string]string{}
	emit := func(live, name, BuildTarget, definition string) error {
		if prev, dup := seen[name]; dup {
			return fmt.Errorf("planned shadow index name %q collides: live indexes %q and %q truncate to the same 63-byte name", name, prev, live)
		}
		seen[name] = live
		builds = append(builds, partitionIndexBuild{name: name, target: BuildTarget, definition: definition})
		return nil
	}
	for _, index := range indexes {
		if index.route.parentAttached {
			name := shadowPartitionIndexName(index.name, index.route, "", target.isolated)
			definition, err := renderPartitionIndexBuild(index.definition, name, target.qualifiedParent(), index.reloptions)
			if err != nil {
				return nil, fmt.Errorf("plan shadow index for %q: %w", index.name, err)
			}
			if err := emit(index.name, name, target.qualifiedParent(), definition); err != nil {
				return nil, err
			}
			continue
		}
		for _, family := range index.route.families {
			name := shadowPartitionIndexName(index.name, index.route, family, target.isolated)
			leaf := target.qualifiedLeaf(family)
			definition, err := renderPartitionIndexBuild(index.definition, name, leaf, index.reloptions)
			if err != nil {
				return nil, fmt.Errorf("plan shadow index for %q on %s: %w", index.name, family, err)
			}
			if err := emit(index.name, name, leaf, definition); err != nil {
				return nil, err
			}
		}
	}
	return builds, nil
}

// nextPartitionBuild returns the first planned build whose index name does
// not yet exist in the shadow schema, or nil when all builds are done. One
// catalog query loads the whole existing set, so a pass of ~190 builds
// costs ~190 probes, not ~190 squared. The probe matches relkind 'i' and
// 'I': parent-attached builds are partitioned indexes ('I'), and missing
// them would replay the same CREATE INDEX IF NOT EXISTS forever while the
// progress counter grows.
func nextPartitionBuild(ctx context.Context, tx db.Transaction, target partitionShadowTarget, builds []partitionIndexBuild) (*partitionIndexBuild, error) {
	rows, err := tx.QueryContext(ctx, partitionShadowIndexNamesSQL, target.shadowSchema)
	if err != nil {
		return nil, fmt.Errorf("list shadow indexes in %q: %w", target.shadowSchema, err)
	}
	defer func() { _ = rows.Close() }()
	existing := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan shadow indexes in %q: %w", target.shadowSchema, err)
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list shadow indexes in %q: %w", target.shadowSchema, err)
	}
	for i := range builds {
		if !existing[builds[i].name] {
			return &builds[i], nil
		}
	}
	return nil, nil
}

func executePartitionIndexBuild(ctx context.Context, tx db.Transaction, build partitionIndexBuild) error {
	// Whole-leaf and parent CREATE INDEX builds over tens of millions of rows
	// legitimately exceed the 60s lock-session page statement_timeout (#12922);
	// clear statement_timeout for this DDL transaction so large builds do not
	// livelock on 57014. Pass context cancellation still stops the build.
	if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = 0"); err != nil {
		return fmt.Errorf("clear statement_timeout for shadow index %q on %s: %w", build.name, build.target, err)
	}
	if _, err := tx.ExecContext(ctx, build.definition); err != nil {
		return fmt.Errorf("build shadow index %q on %s: %w", build.name, build.target, err)
	}
	return nil
}

// renderPartitionIndexBuild rewrites one pg_get_indexdef definition onto a
// shadow target: the index name becomes the deterministic shadow name, the
// table becomes the shadow parent or leaf, and IF NOT EXISTS keeps retries
// idempotent. The catalog reloptions are the single source of truth for
// WITH (...): any WITH clause already in the definition is stripped first
// (pg_get_indexdef carries fastupdate=off inline), then the catalog value
// is re-attached ahead of the WHERE clause.
func renderPartitionIndexBuild(indexDef, name, target, reloptions string) (string, error) {
	match := partitionIndexDefHeadPattern.FindStringSubmatch(indexDef)
	if match == nil {
		return "", fmt.Errorf("unparseable index definition %q", indexDef)
	}
	head, where := splitPartitionIndexWhere(match[2])
	head = stripPartitionIndexWith(head)
	with := ""
	if strings.TrimSpace(reloptions) != "" {
		with = " WITH (" + strings.TrimSpace(reloptions) + ")"
	}
	stmt := "CREATE INDEX IF NOT EXISTS " + array.QuoteIdentifier(name) + " ON " + target + " " + head + with
	if where != "" {
		stmt += " WHERE " + where
	}
	return stmt, nil
}

// stripPartitionIndexWith removes a top-level WITH (...) storage-parameter
// clause from an index key head, tracking quotes and parens so a quoted
// 'with' inside an expression is never cut.
func stripPartitionIndexWith(head string) string {
	const keyword = "WITH"
	upper := strings.ToUpper(head)
	depth := 0
	inQuote := false
	for i := 0; i+len(keyword) <= len(head); i++ {
		c := head[i]
		if inQuote {
			if c == '\'' {
				if i+1 < len(head) && head[i+1] == '\'' {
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
			before := i == 0 || !isPartitionIdentChar(head[i-1])
			after := i+len(keyword) >= len(head) || !isPartitionIdentChar(head[i+len(keyword)])
			if !before || !after {
				continue
			}
			open := strings.Index(head[i+len(keyword):], "(")
			if open < 0 {
				continue
			}
			open += i + len(keyword)
			nested := 0
			quoted := false
			for j := open; j < len(head); j++ {
				d := head[j]
				if quoted {
					if d == '\'' {
						if j+1 < len(head) && head[j+1] == '\'' {
							j++
							continue
						}
						quoted = false
					}
					continue
				}
				switch d {
				case '\'':
					quoted = true
				case '(':
					nested++
				case ')':
					nested--
					if nested == 0 {
						return strings.TrimSpace(head[:i] + " " + head[j+1:])
					}
				}
			}
			return strings.TrimSpace(head[:i])
		}
	}
	return head
}

// partitionFKLockTimeoutSQL bounds the FK ADD CONSTRAINT NOT VALID
// transaction's catalog-lock wait, so live ingestion_scopes and
// scope_generations writes are never queued unboundedly behind the shadow
// build.
const partitionFKLockTimeoutSQL = `SET LOCAL lock_timeout = '5s'`

// finishPartitionIndexPhase runs after the last secondary-index build: both
// outbound FKs are added NOT VALID (each in its own transaction under a
// bounded lock_timeout) and the parent is ANALYZEd, each step idempotent,
// then the phase flips to delta_drain WITHOUT validating. Validating here
// would wedge permanently on 23503 when a parent scope or generation is
// deleted mid-backfill: its cascaded shadow orphans are still present and
// their delete deltas have not drained yet. The dedicated validate_fks
// phase runs VALIDATE CONSTRAINT only after the drain reports zero pending
// deltas.
func (r *partitionBackfillRunner) finishPartitionIndexPhase(ctx context.Context, tx db.Transaction, report *Report) (bool, string, error) {
	parent := r.target.qualifiedParent()
	for _, fk := range partitionShadowFKs(r.target) {
		_, exists, err := partitionFKState(ctx, tx, r.target, fk.name)
		if err != nil {
			_ = tx.Rollback()
			return false, "", err
		}
		if exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, partitionFKLockTimeoutSQL); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("bound shadow foreign key %q lock wait: %w", fk.name, err)
		}
		add := "ALTER TABLE " + parent + " ADD CONSTRAINT " + array.QuoteIdentifier(fk.name) +
			" FOREIGN KEY (" + array.QuoteIdentifier(fk.column) + ") REFERENCES " + fk.reference + " ON DELETE CASCADE NOT VALID"
		if _, err := tx.ExecContext(ctx, add); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("add shadow foreign key %q: %w", fk.name, err)
		}
		if _, err := tx.ExecContext(ctx, updatePartitionProgressIndexesSQL, ReadyMarker, 1); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("update fact_records_partition_backfill_progress indexes: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit shadow foreign key %q: %w", fk.name, err)
		}
		report.IndexesBuilt++
		return false, factRecordsPartitionPhaseIndexes, nil
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = 0"); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("clear statement_timeout for analyze shadow parent %s: %w", parent, err)
	}
	if _, err := tx.ExecContext(ctx, "ANALYZE "+parent); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("analyze shadow parent %s: %w", parent, err)
	}
	if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseDeltaDrain); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("advance partition backfill to delta_drain: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit partition backfill phase advance to delta_drain: %w", err)
	}
	r.config.Logger.Info("fact_records partition backfill: indexes complete, entering delta_drain")
	return false, factRecordsPartitionPhaseDeltaDrain, nil
}
