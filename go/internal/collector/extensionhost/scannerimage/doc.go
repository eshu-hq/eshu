// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scannerimage holds the host-side behavior the extension host owns
// for ADR-0001 split claim-plane derived container-image scopes
// (image://derived/...).
//
// In split claim-plane deployments, scanner_worker extensions hold no database
// handle and core PostgreSQL does not store workflow_runs, workflow_work_items,
// workflow_claims, or collector_instances. Before launching a scanner extension
// for an image://derived/ claim, DerivedImageTargetResolver calls
// storage/postgres/scannerimage.Store.LookupAuthorizedTarget
// (eshu_security.authorize_scanner_attempt_v2) with the claim's workflow.v1
// identity and live registry_domains config, placing the verified target under
// extensionhost.HostDerivedTargetKey. Authority denials wrap
// collector.ErrSlotScopeTransport so the claim fails terminal without launching
// the extension; transient database faults stay retryable.
//
// After ClaimedService durably commits the claim's generation, OutcomeRecorder
// records the immutable scanner_image_scan_results receipt and closes the
// attempt via Store.RecordScanResult (eshu_security.record_scanner_scan_result_v1).
// Non-image://derived/ scopes (including go-reachability://) are ignored with
// zero database queries.
package scannerimage
