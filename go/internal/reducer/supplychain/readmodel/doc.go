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
// Every projection emits eshu_dp_supply_chain_read_model_rows_total{table,
// outcome}, the span attributes supply_chain.stale_skipped and
// supply_chain.fence_rejection_reason, and the log "supply chain read model
// projection completed" with fence_rejection_reason superseded_generation,
// stale_fence, or none. The log is WARN for stale_fence and INFO otherwise.
package readmodel
