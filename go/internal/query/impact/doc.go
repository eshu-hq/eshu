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
// Repository blast radius and change surface share one directional
// definition of repository impact edges (edge_materialization_gate.go):
// consumers are read incoming over DEPENDS_ON, USES_MODULE, and READS_CONFIG_FROM
// (stored consumer->provider) and CORRELATES_DEPLOYABLE_UNIT (stored
// workload repository -> deployment repository), while repositories a
// provider or GitOps hub impacts are read outgoing over
// PROVISIONS_DEPENDENCY_FOR (stored provider->consumer) and
// DISCOVERS_CONFIG_IN (stored deployment repository -> workload
// repository). DEPLOYS_FROM is stored in both semantic directions, so each
// edge is placed by its evidence_kinds (#12670): a deployer kind (ArgoCD
// Application or ApplicationSet template source, Flux GitRepository source,
// Crossplane package install, or a Helm values, Kustomize, or Docker Compose
// image reference) reads it outgoing, deployer -> deployed repository;
// otherwise a consumer kind (Helm chart, Kustomize resource or Helm chart,
// Docker Compose build context, Dockerfile source label, GitHub Actions
// reusable workflow, ApplicationSet deploy source) reads it incoming,
// consumer -> provider, unless a hub stores it toward one of its own apps
// (the app correlates back to the hub); an edge with null, empty, or only
// unknown kinds is walked in neither direction. No edge is walked in both directions, so an anchor's own
// upstream dependencies, a consumer's provisioner or chart repository, and
// sibling apps behind a shared hub are never reported as impacted.
// Crossplane claim consumers reached through an XRD
// the target repository defines (K8sResource-[:SATISFIED_BY]->CrossplaneXRD)
// complete the surface, so GitOps hub repositories report their deployment
// and claim surface instead of zero (#12644). Every traversal stays
// anchored, bounded, and deterministically ordered, and excludes the anchor
// repository itself.
//
// Handler.LiveKubernetes attaches the bounded live_kubernetes section to
// resource investigation and trace-resource-to-code when the resolved anchor
// is a CloudResource or DNSRecord, through kubernetes.LiveEnricher's
// ForGraphTarget. A failed live read never fails either route.
//
// Bounded list routes accept an offset (0..10000) beside limit and answer
// with offset, next_offset, and the canonical pagination block (#12741).
// Each reads a window of offset+limit rows, orders it deterministically, and
// cuts one page; multi-section routes cut the same window from every section.
// A continuation that would pass the offset ceiling is withheld.
package impact
