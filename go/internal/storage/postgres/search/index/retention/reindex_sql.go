// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultReindexTimeout bounds one leaf's REINDEX INDEX CONCURRENTLY
	// statement and Go context (#11944 Stage 2).
	DefaultReindexTimeout = 30 * time.Minute

	// DefaultReindexCooldown spaces repeat reindex attempts per leaf after any
	// attempt (reindexed, failed, skipped_lock_held, skipped_advisory_busy, or
	// skipped_max_index_bytes).
	DefaultReindexCooldown = 24 * time.Hour

	// DefaultReindexMinIndexBytes is the minimum leaf PK/index size (4 GiB)
	// before automated reindex triggers.
	DefaultReindexMinIndexBytes = PartitionSizeWarnTotalBytes

	// DefaultReindexMaxIndexBytes caps the maximum catalog PK index size
	// (256 GiB) that automated reindex will touch before skipping with
	// outcome="skipped_max_index_bytes". REINDEX INDEX CONCURRENTLY builds _ccnew
	// proportional to live rows rather than dead pages, while this cap provides
	// an explicit upper-bound operator safety guard.
	DefaultReindexMaxIndexBytes = int64(256) << 30

	// DefaultReindexMinIndexBytesPerRow is the minimum IndexBytes/EstimatedRows
	// ratio (8 KiB/row) before automated reindex triggers.
	DefaultReindexMinIndexBytesPerRow = int64(PartitionSizeWarnBytesPerRow)

	reindexCleanupTimeout = 2 * time.Minute
	reindexUnlockTimeout  = 5 * time.Second
)

// reindexLeafPattern matches only valid eshu_search_index_terms leaf names
// before any SQL statement runs.
var reindexLeafPattern = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_$]*\.)?eshu_search_index_terms_p[0-9]{2}$`)

// tryReindexLockQuery takes the session advisory lock under LockClass 7427
// with a key namespace disjoint from generation pre-delete locks.
const tryReindexLockQuery = `SELECT pg_try_advisory_lock(7427, hashtext('reindex:' || $1::text))`

// unlockReindexQuery releases the session advisory lock acquired by
// tryReindexLockQuery.
const unlockReindexQuery = `SELECT pg_advisory_unlock(7427, hashtext('reindex:' || $1::text))`

const (
	setLockTimeoutSessionQuery      = `SELECT set_config('lock_timeout', $1, false)`
	setStatementTimeoutSessionQuery = `SELECT set_config('statement_timeout', $1, false)`
)

// resolveLeafQuery resolves a terms leaf's catalog schema and relname through
// pg_inherits so all subsequent DDL identifiers come from catalog rows.
const resolveLeafQuery = `-- retention: search index reindex resolve leaf
SELECT leaf_ns.nspname, leaf_cls.relname
FROM pg_inherits AS inh
JOIN pg_class AS leaf_cls ON leaf_cls.oid = inh.inhrelid
JOIN pg_namespace AS leaf_ns ON leaf_ns.oid = leaf_cls.relnamespace
WHERE inh.inhparent = to_regclass(format('%I.%I', current_schema(), 'eshu_search_index_terms'))
  AND (
      leaf_cls.oid::regclass::text = $1
      OR leaf_ns.nspname || '.' || leaf_cls.relname = $1
      OR leaf_cls.relname = $1
  )
ORDER BY 1, 2
LIMIT 1
`

// resolveLeafPKQuery discovers the leaf's valid primary-key index from
// pg_inherits/pg_index/pg_class/pg_namespace without hardcoding <leaf>_pkey.
const resolveLeafPKQuery = `-- retention: search index reindex resolve leaf pk
SELECT idx_ns.nspname, idx_cls.relname
FROM pg_inherits AS inh
JOIN pg_class AS leaf_cls ON leaf_cls.oid = inh.inhrelid
JOIN pg_namespace AS leaf_ns ON leaf_ns.oid = leaf_cls.relnamespace
JOIN pg_index AS idx ON idx.indrelid = leaf_cls.oid
JOIN pg_class AS idx_cls ON idx_cls.oid = idx.indexrelid
JOIN pg_namespace AS idx_ns ON idx_ns.oid = idx_cls.relnamespace
WHERE inh.inhparent = to_regclass(format('%I.%I', current_schema(), 'eshu_search_index_terms'))
  AND leaf_ns.nspname = $1
  AND leaf_cls.relname = $2
  AND idx.indisprimary
  AND idx.indisvalid
ORDER BY idx_cls.relname
LIMIT 1
`

// findInvalidReindexIndexesQuery discovers leftover invalid non-PK _ccnew or
// _ccold indexes on a terms leaf so pre- and post-failure cleanup drops them.
const findInvalidReindexIndexesQuery = `-- retention: search index reindex find invalid indexes
SELECT idx_ns.nspname, idx_cls.relname
FROM pg_inherits AS inh
JOIN pg_class AS leaf_cls ON leaf_cls.oid = inh.inhrelid
JOIN pg_namespace AS leaf_ns ON leaf_ns.oid = leaf_cls.relnamespace
JOIN pg_index AS idx ON idx.indrelid = leaf_cls.oid
JOIN pg_class AS idx_cls ON idx_cls.oid = idx.indexrelid
JOIN pg_namespace AS idx_ns ON idx_ns.oid = idx_cls.relnamespace
WHERE inh.inhparent = to_regclass(format('%I.%I', current_schema(), 'eshu_search_index_terms'))
  AND leaf_ns.nspname = $1
  AND leaf_cls.relname = $2
  AND NOT idx.indisprimary
  AND NOT idx.indisvalid
  AND (idx_cls.relname LIKE '%\_ccnew%' ESCAPE '\' OR idx_cls.relname LIKE '%\_ccold%' ESCAPE '\')
ORDER BY idx_cls.relname
`

// leafLockContendedQuery checks non-blockingly whether another backend already
// holds ShareUpdateExclusiveLock or stronger on the target leaf or its PK.
const leafLockContendedQuery = `-- retention: search index reindex check pg_locks
SELECT EXISTS (
    SELECT 1
    FROM pg_locks AS l
    JOIN pg_class AS rel_cls ON rel_cls.oid = l.relation
    JOIN pg_namespace AS rel_ns ON rel_ns.oid = rel_cls.relnamespace
    WHERE l.locktype = 'relation'
      AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
      AND l.granted
      AND l.pid <> pg_backend_pid()
      AND (
          (rel_ns.nspname = $1 AND rel_cls.relname = $2)
          OR (rel_ns.nspname = $3 AND rel_cls.relname = $4)
      )
      AND l.mode IN (
          'ShareUpdateExclusiveLock',
          'ShareLock',
          'ShareRowExclusiveLock',
          'ExclusiveLock',
          'AccessExclusiveLock'
      )
)
`

const readRelationSizeQuery = `-- retention: search index reindex relation size
SELECT COALESCE(pg_relation_size(c.oid), 0)
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relname = $2
`

func quoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func quoteQualifiedIdent(schema, name string) string {
	return quoteIdent(schema) + "." + quoteIdent(name)
}

func leafEmptyQuery(schema, rel string) string {
	return fmt.Sprintf(`SELECT NOT EXISTS (SELECT 1 FROM %s LIMIT 1)`, quoteQualifiedIdent(schema, rel))
}

func dropIndexConcurrentlyQuery(schema, idx string) string {
	return fmt.Sprintf(`DROP INDEX CONCURRENTLY IF EXISTS %s`, quoteQualifiedIdent(schema, idx))
}

func reindexIndexConcurrentlyQuery(schema, idx string) string {
	return fmt.Sprintf(`REINDEX INDEX CONCURRENTLY %s`, quoteQualifiedIdent(schema, idx))
}
