// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel projects supply-chain facts into the #12257 current-state
// read models: sbom_components_current, security_scanning_alerts_current,
// cicd_runs_current, and cicd_deployments_current.
//
// A [Projector] runs inside an existing reducer domain handler through an
// optional hook field: SBOM components inside
// sbom_attestation_attachment, scanning alerts inside
// security_alert_reconciliation, and CI/CD runs and deployments inside
// ci_cd_run_correlation. Each method decodes only the facts of the intent's
// own scope generation through the typed schemadecode seams, quarantines a
// malformed fact as input_invalid (returned in [Result.Quarantined] for the
// handler to record once), and hands one batched write to the
// storage/postgres/supply/readmodel store.
//
// Rows are copied field by field from the typed contracts. Scanning alert
// rows carry metadata only; the Secret Scanning contract declares no raw
// secret field, and no free-text message reaches a row.
//
// Each row's fence carries its fact's generation, lease fencing token, and
// observed_at, and the store orders them with the generation-aware rule
// (#12769): the token orders one generation's writes, observed_at orders
// writes of different generations.
//
// A scanning alert projection also folds every decoded alert's
// collection-coverage stamp and any non-tombstoned explicit
// security_alert.scanning_coverage fact (#13065) into one verdict per
// (alert_kind, provider) for security_scanning_alert_coverage_current
// (#12785). The fold fails closed: any incomplete alert or explicit verdict,
// truncation, or incomplete reason makes the verdict incomplete; when alerts
// are present complete requires an explicit complete stamp on every alert
// (an unstamped-only alert group with no explicit verdict stays unstamped),
// while a literal zero-alert surface carrying an explicit complete
// scanning_coverage verdict proves complete coverage; and every verdict
// carries the projection's quarantine count.
// ScanningAlertsRequest.WholeGeneration marks a generation-wide load whose
// proven-complete verdict may sweep superseded rows in the store; a
// single-partition projection persists its verdict but never sweeps.
// Generations carrying neither scanning alerts nor scanning_coverage facts
// fail closed and skip the store without synthesizing a complete verdict.
// Sweeps log "scanning alert coverage sweep applied" with swept_count and
// legacy_retained_count.
//
// [Projector.PurgeRetiredScopeScanningAlerts] handles explicit security-alert
// scope retirement (#9071): it delegates to the store's fenced purge verifying
// the active generation carries shard.RetirementFreshnessHint, removes rows
// from security_scanning_alerts_current and
// security_scanning_alert_coverage_current for the retired scope, and logs
// "retired scope scanning alerts purged" (or "retired scope scanning alerts
// skipped" when superseded by a newer non-retirement generation).
//
// A scanning alert projection keys each row by the canonical
// repository:r_<hex> id (#12784) when the request carries a
// ScanningAlertsRequest.ResolveRepository resolver: a resolved alert or
// tombstone is stored under the canonical id, keeps the raw provider id on
// provider_repository_id, and hands the store that raw id as
// SupersededRepositoryID, so the store deletes any row stored under it in
// the same transaction. An unresolved or ambiguous repository keeps its raw
// id; the alert is never dropped or quarantined for it. [Result.Repositories]
// counts each distinct repository identity by outcome.
//
// Every projection emits eshu_dp_supply_chain_read_model_rows_total{table,
// outcome}, the span attributes supply_chain.stale_skipped and
// supply_chain.fence_rejection_reason, and the log "supply chain read model
// projection completed" with fence_rejection_reason superseded_generation,
// stale_fence, or none. A scanning alert projection run with a resolver also
// logs repositories_resolved, repositories_unresolved, and
// repositories_ambiguous and sets the span attributes
// supply_chain.repositories_resolved, supply_chain.repositories_unresolved,
// supply_chain.repositories_ambiguous, and supply_chain.pruned (superseded
// alias rows deleted). The log is WARN for stale_fence or for any
// unresolved or ambiguous repository, and INFO otherwise.
package readmodel
