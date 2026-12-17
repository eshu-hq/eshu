// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sqlguard holds Level-2 static Postgres scaling guardrail tests
// (#12922, epic #11935).
//
// The package contains no production code; its unit tests run automatically in
// go-test and go-race without a database connection and enforce three
// mechanical ratchets over repository Go sources and SQL files:
//
//  1. No new runtime LOCK TABLE ... IN (ACCESS EXCLUSIVE|EXCLUSIVE) MODE calls
//     in production Go code (shrink-only per-file allowlist that fails on new
//     files, count growth, or stale zero-match entries).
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
package sqlguard
