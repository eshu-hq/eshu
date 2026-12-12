// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package impact holds the impact-analysis handler family (Issue #6060,
// lane B): the Handler HTTP surface plus every file that declares one
// of its methods, the pre-change check types, and the exported seam the
// staying root package consumes through aliases. Non-method helpers that the
// family needs but do not touch handler state live in deployment.
//
// A failed backend read answers a fixed message per route step and records
// the error on the request span; the backend error text never reaches the
// response body (#7674). A client cancel answers 499 and a stale PostgreSQL
// reader answers a retryable 503.
//
// Repository blast radius and change surface traverse the full repository
// dependency and GitOps deployment edge set (DEPENDS_ON, DEPLOYS_FROM,
// DISCOVERS_CONFIG_IN, PROVISIONS_DEPENDENCY_FOR, USES_MODULE,
// READS_CONFIG_FROM, CORRELATES_DEPLOYABLE_UNIT) in both stored directions,
// plus Crossplane claim consumers reached through an XRD the target
// repository defines (K8sResource-[:SATISFIED_BY]->CrossplaneXRD), so GitOps
// hub repositories report their deployment and claim surface instead of zero
// (#12644). Every traversal stays anchored, bounded, and deterministically
// ordered, and excludes the anchor repository itself.
//
// Handler.LiveKubernetes attaches the bounded live_kubernetes section to
// resource investigation and trace-resource-to-code when the resolved anchor
// is a CloudResource or DNSRecord, through kubernetes.LiveEnricher's
// ForGraphTarget. A failed live read never fails either route.
package impact
