// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ssmhost loads SSM host inventory fact envelopes
// from Postgres and indexes them per EC2 managed-node host tuple for downstream
// supply-chain impact and host-advisory evaluation.
// ListSSMHostFactEnvelopes loads last-complete-capture envelopes for a
// caller-supplied instance ID set; facts/store.FactStore forwards that read.
//
// Reads serve each host's last complete capture (LastCaptureSQLTail), not the
// active generation alone: the collector emits no rows for a host whose capture
// is denied, stale, incomplete, deferred, or unchanged (eshu-hq/eshu#12589).
// Reads exclude tombstones and run inside one read-only repeatable-read
// snapshot when supported by the queryer, paging in
// ascending fact_id order with separate first-page and cursor-page predicates
// (never an optional cursor OR predicate). Empty selector calls fail closed with
// no query rather than issuing an unconstrained scan.
//
// Decoding and stream freshness/coherence verdicts delegate strictly to
// go/internal/contract/aws/ssmhost and go/internal/facts/cloud without direct
// payload map inspection, keeping the consumer contract under the checked-in
// payload-usage manifest and preserving the frozen 21-kind factimpact catalog.
package ssmhost
