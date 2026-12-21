// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sqlguard holds Level-2 static Postgres scaling guardrail tests
// (#12922, epic #11935).
//
// The package contains no production code; its unit tests run automatically in
// go-test and go-race without a database connection and enforce four
// mechanical ratchets over repository Go sources and SQL files:
//
//  1. Zero runtime LOCK [TABLE] ... taking EXCLUSIVE or ACCESS EXCLUSIVE mode
//     in production Go code (zero-tolerance empty allowlist after #12919 burned
//     down the last two sites).
//  2. No new fact_records (or fact_records_<family> partition leaf) payload
//     JSONB expression or gin_trgm_ops indexes in migrations >= 525 (zero
//     tolerance) or schema/data-plane/postgres/ baseline files (shrink-only
//     per-file allowlist).
//  3. No new unqualified or hardcoded-public to_regclass('...') calls in
//     migrations >= 525 (zero tolerance), production Go code (zero tolerance;
//     allowlist burned down to empty), or schema/data-plane/postgres/ baseline
//     files (shrink-only allowlist). Callers must qualify against
//     current_schema() (for example current_schema() || '.table' or
//     format('%I.%I', current_schema(), ...)), use a dynamic parameter/column,
//     or target an explicit non-public schema.
//  4. No new unpruned fixed-fact_kind fact_records reads in production Go
//     code: a FROM/JOIN fact_records statement pinning fact_kind to %-free
//     string literals (= or IN in a WHERE/ON clause, never $N/ANY/CASE/
//     FILTER/SELECT-projection/Sprintf/negation) must filter domain_family
//     with = or IN in a WHERE/ON clause on the same fact_records alias
//     (= ANY(...) and (= '...' OR ... IS NULL) match =; exact-count per-file
//     burn-down allowlist, #13139, target #13121).
package sqlguard
