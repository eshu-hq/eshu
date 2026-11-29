// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// ProofSupportRowsUpsertSQL returns the statement the impact writer runs to
// upsert its supports (#10880 PR-C2): arguments $1 fact ids, $2 scope ids,
// $3 generation ids, $4 source confidences, $5 stable fact keys, $6 payloads
// (JSON text), one array element per row. It lives in a _test.go file so no
// binary carries it; a live proof that EXPLAINs the shipped statement reads it
// here instead of copying its text.
func ProofSupportRowsUpsertSQL() string { return upsertSupplyChainImpactSupportRowsSQL }
