// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

// ContentFilesSourceOnlyPredicateSQL returns the partial-index WHERE predicate
// of migration 525 (content_files_source_content_lower_trgm_idx, #12975):
// every indexed file that is not a known lockfile and whose stored lowercase
// copy is at most 256 KiB. Pass "" for unaliased DDL or a table prefix such
// as "content_files." for aliased queries. Queries must emit this predicate
// verbatim so PostgreSQL can prove the partial index applies. Every
// expression is IMMUTABLE on PostgreSQL 18 (textlike, octet_length), which a
// partial-index predicate requires.
func ContentFilesSourceOnlyPredicateSQL(tablePrefix string) string {
	return tablePrefix + "relative_path NOT LIKE '%package-lock.json' AND " +
		tablePrefix + "relative_path NOT LIKE '%yarn.lock' AND " +
		tablePrefix + "relative_path NOT LIKE '%pnpm-lock.yaml' AND " +
		tablePrefix + "relative_path NOT LIKE '%composer.lock' AND " +
		tablePrefix + "relative_path NOT LIKE '%Cargo.lock' AND " +
		tablePrefix + "relative_path NOT LIKE '%poetry.lock' AND " +
		tablePrefix + "relative_path NOT LIKE '%Gemfile.lock' AND " +
		"octet_length(" + tablePrefix + "content_lower) <= 262144"
}

// ContentEntitiesNonLockfilePredicateSQL returns the partial-index WHERE
// predicate of migration 526 (content_entities_source_non_lockfile_trgm_idx,
// #12975): every entity row that is not a lockfile variable row. Pass "" for
// unaliased DDL or a table prefix for aliased queries. jsonb ->> is
// IMMUTABLE on PostgreSQL 18, which a partial-index predicate requires.
func ContentEntitiesNonLockfilePredicateSQL(tablePrefix string) string {
	return "COALESCE(" + tablePrefix + "metadata->>'lockfile', 'false') <> 'true'"
}
