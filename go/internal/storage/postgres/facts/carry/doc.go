// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package carry is the Postgres side of AWS transient carry-forward
// (eshu-hq/eshu#12471). Store implements awscarry.Store.
//
// ReadCarrySource runs one statement, so the source generation and its rows
// come from one snapshot. The source is the scope's newest pending or active
// generation other than the one being committed, ordered by ingested_at and
// generation_id like the freshness and unchanged-skip lookups. Standard rows
// match a slice when their fact_kind is a carried kind, the kind's payload
// service field equals the slice's service, and the payload region is the
// slice's region or the global region — or any region when slice.SoleLoader is
// true (eshu-hq/eshu#12482). Sole-loader-only fixed-service kinds (Trusted
// Advisor checks and resources) match only when slice.SoleLoader is true and
// selector.FixedService equals the slice's service, ignoring payload region;
// inactive fixed-service selectors are omitted from the query so ordinary
// carries never index-scan them. Reads are bounded by (scope_id, generation_id)
// through a fact_records index, and a service prefilter lets the planner drop
// other services' rows before the per-kind selector join. A cut
// Inspector2 posture read (eshu-hq/eshu#12540) uses the same statement with the
// posture kind as its only selector, so a claim with a failed slice and a cut
// runs it twice. Payloads decode with json.Number, so a carried payload
// re-encodes with its stored digits.
//
// VerifySourceWriter returns a collector.GenerationStateWriter. The ingestion
// committer runs it inside the commit transaction after it holds the scope row
// lock and has upserted the new generation. The writer re-reads the source
// with FOR SHARE and records the markers, a posture cut's marker naming its
// effect, on the new generation only when the source is unchanged. Otherwise it returns *awscarry.SourceChangedError,
// which is retryable, and the committer rolls back the generation and all its
// facts. The writer adds a share lock on one scope_generations row after the
// scope row lock. Paths that block on generation rows take the scope row
// first, and the rest use SKIP LOCKED or never wait on what the commit holds,
// so it adds no lock cycle (see README.md).
//
// CountNonCarriedPriorFacts and EvaluateNonCarriedGuard serve the #12590
// destructive-successor guard probe for non-carried AWS services
// (ssm_host_inventory regional, trustedadvisor account-global). They run on
// the commit transaction only when a full AWS successor's raw collector ratio
// falls under half and the stream recorded a transient loader failure for a
// non-carried service whose own rows were absent.
package carry
