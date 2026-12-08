// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ssmhost loads active-generation SSM host inventory fact envelopes
// from Postgres and indexes them per EC2 managed-node host tuple for downstream
// supply-chain impact and host-advisory evaluation.
//
// Reads join fact_records against ingestion_scopes (active_generation_id) and
// scope_generations (status = 'active') with is_tombstone = FALSE inside one
// read-only repeatable-read snapshot when supported by the queryer, paging in
// ascending fact_id order with separate first-page and cursor-page predicates
// (never an optional cursor OR predicate). Empty selector calls fail closed with
// no query rather than issuing an unconstrained scan.
//
// Decoding and stream freshness/coherence verdicts delegate strictly to
// go/internal/reducer/ssmhost and go/internal/facts/cloud without direct
// payload map inspection, keeping the consumer contract under the checked-in
// payload-usage manifest and preserving the frozen 21-kind factimpact catalog.
package ssmhost
