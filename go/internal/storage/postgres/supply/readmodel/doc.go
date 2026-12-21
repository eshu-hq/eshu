// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel persists the #12257 supply-chain current-state read
// models created by migration 497: sbom_components_current,
// security_scanning_alerts_current, cicd_runs_current, and
// cicd_deployments_current.
//
// Each write method applies one scope generation inside a single transaction
// serialized by a per-(table, scope) advisory lock keyed via
// hashtextextended, so writers of one scope never interleave and no
// transaction takes more than one lock. Rows are upserted in bounded UNNEST
// batches under a generation-aware fence guard and removed only on tombstone
// evidence under the same guard, so retries and replays converge and a late
// retry never regresses newer state. The fencing token is the work item's
// lease token and restarts at 1 every generation (#12769), so the guard
// compares (fencing_token, observed_at) when the stored row's generation_id
// matches the write's, and (observed_at, fencing_token, generation_id) when
// it differs; a newer generation on its first lease always replaces an older
// generation that retried, and of two generations with the same
// (observed_at, fencing_token) the bytewise greater generation_id wins in
// either arrival order. A write whose
// generation is no longer the scope's active generation changes nothing and
// reports WriteResult.Superseded.
//
// [Store.ReplaceSBOMComponents] additionally prunes, for each document the
// write fully replaces ([SBOMDocumentReplace]), the stored components that
// document no longer lists. [Store.UpsertCICD] never prunes: CI/CD
// generations can be partial deltas. [Store.UpsertScanningAlerts] deletes
// the superseded alias row of an alert the reducer canonicalized
// ([ScanningAlert.SupersededRepositoryID], #12784), in the same transaction
// and under the same fence as a tombstone, and reports it as Pruned. It
// sweeps absent rows only under an explicit proven-complete,
// whole-generation, zero-quarantine [ScanningAlertCoverage] verdict
// (#12785): inside the same lock and active-generation gate, canonical
// rows whose fence the verdict strictly outranks and whose generation
// differs are deleted (Swept), while never-canonicalized legacy rows are
// retained and counted (LegacyRetained). Partial, page-capped, unstamped,
// quarantined, and single-partition writes never sweep, because one alert
// generation may be projected by several reducer partitions. Stamped
// verdicts persist to security_scanning_alert_coverage_current (migration
// 534) under the same fence so query surfaces can disclose bounded
// coverage. [Store.PurgeRetiredScopeScanningAlerts] (#9071) runs under the
// same per-(table, scope) advisory lock and active-generation check, verifies
// the active generation is status='active' with the required retirement
// freshness_hint, and deletes all rows for scope_id from both
// security_scanning_alerts_current and
// security_scanning_alert_coverage_current (returning Superseded if a newer
// non-retirement generation activated in between).
//
// security_scanning_alerts_current is metadata only. [ScanningAlert] declares
// no field that can carry a raw secret value, a matched snippet, a SARIF
// message, or a free-text comment.
//
// Decoding fact payloads and calling these writers belong to reducer
// projectors; this package must not import reducer, projector, or query
// packages.
package readmodel
