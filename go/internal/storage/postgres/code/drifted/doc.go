// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package drifted owns the Postgres candidate-evidence loader and active
// finding read store for the code_drifted (near-duplicate function) domain
// (#6833, #6837, #7228).
//
// [PostgresCodeDriftedEvidenceLoader] nominates bounded candidate pairs per
// repository from code_fingerprint_band (skipping overfull buckets above
// MaxBandBucketSize and excluding equality-owned pairs before per-entity
// budget ranking), hydrates kept members from code_function_fingerprint and
// content_entities, decodes persisted shingle sets without reading
// source_cache, and reports pipeline exclusion and bucket-shape stats.
//
// [PostgresCodeDriftedFindingStore] reads active, non-tombstoned
// reducer_code_drifted_finding rows for one repository from fact_records,
// decoding each payload through factschema.DecodeReducerCodeDriftedFinding so
// malformed stored facts fail closed rather than assembling into findings.
//
// This package is a storage leaf: it imports only Postgres leaf helpers
// (array, db, facts/payload, internal/pgshared), facts, contracts,
// sdk/go/factschema, sdk/go/parsercontract/fingerprint, and telemetry, and
// never imports the parent storage/postgres package.
package drifted
