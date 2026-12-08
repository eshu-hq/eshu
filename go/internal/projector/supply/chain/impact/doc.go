// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package impact builds the supply_chain_impact reducer intent
// from one immutable scope generation. The trigger fires on the earliest
// accepted fact across sixteen candidate kinds, in original generation
// order: vulnerability CVE, affected-package, EPSS-score, known-exploited,
// and suppression facts, a provider security-alert fact, package-registry
// package identity, an SBOM component or parseable SBOM document (#11689),
// OCI manifest/index/tag-observation/referrer facts, runtime declaration
// version facts, and AWS SSM host application/platform facts. Unparseable
// sbom.document facts (parse_status in {unparseable, parse_failed, malformed,
// invalid}) are rejected so corrupt scans never retract prior findings. When
// none of those is present, a git generation (one holding a git repository
// fact) enqueues one marker intent instead, anchored on its earliest
// dependency row (a content_entity Variable whose config_kind is dependency)
// or on its repository fact, carrying payload trigger=manifest_dependency
// (#9874): the reducer then reopens the scopes holding advisory evidence for
// the changed packages rather than running a findings pass. Finally, a clean
// SBOM-removal generation on an SBOM scope (sbom://, sbom_attestation:, or
// sbom-attestation:) —
// either completely empty or carrying clean attestation facts with no
// scan-failure signal (sbom.warning, scanner_worker.warning, or unparseable
// document/statement) — raises a retracting pass (#11689) so removed SBOM
// documents retract prior findings and reopen foreign holders while
// warning-bearing or malformed scans do not. For non-derived scanner-worker
// scopes (image:, scanner-worker:, scanner_worker:, explicitly excluding
// image://derived/), vulnerability.os_package and clean scanner_worker.analysis
// facts (when no scanner_worker.warning is present) also emit
// supply_chain_impact intents (#11943 Stage 2B-1). The manifest marker predicate
// and the parse_status check read only a few keys from the already-decoded
// payload map and decode no JSON; schema-version admission stays with
// root projection. The reducer's DomainSupplyChainImpact handler owns the
// cross-source vulnerability-to-package-to-deployment join; this package
// only selects the trigger fact, a short human-readable reason, and the
// source-system label. The intent's source-system label is the shared
// two-tier projectorintent.SourceSystem fallback (trimmed
// SourceRef.SourceSystem, else trimmed CollectorKind) — the pre-extraction
// local helper had the identical body, so this is a behavior-preserving
// substitution, not a change. Root projector assembly owns lookup
// construction and lifetime, invocation order, queue writes, retries, and
// telemetry.
package impact
