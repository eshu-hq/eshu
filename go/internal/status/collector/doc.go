// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector holds the collector-fleet family of the status report:
// backpressure, fact-evidence, generation dead letters, the readiness
// catalog, promotion proofs, unified runtime status, and vulnerability
// source checkpoints. The root internal/status package aggregates this
// package into RawSnapshot and Report, so the root imports collector; this
// package must never import the root or a sibling leaf. The one declared
// exception is cloud: collector imports cloud to fold AWSScanStatus rows
// into RuntimeStatus, because AWS cloud-scan evidence is one of the inputs
// the unified collector runtime view merges.
//
// BackpressureSnapshot reports bounded workflow-claim pressure for one
// collector family/instance/source-system tuple (pending, claimed, retrying,
// dead-lettered, terminal-failed, expired, active/overdue claims, and the
// oldest ages in each state). It deliberately excludes scope ids, source
// locators, generation ids, payload excerpts, and failure messages so the
// operator surface stays credential-safe.
//
// FactEvidence summarizes persisted source, reducer, or clean-scan fact
// evidence for one collector runtime (observation count, last-observed/updated
// timestamps, bounded source-system names) without exposing source payload
// identifiers. Zero-fact FactEvidence rows with EvidenceSourceCleanScan and
// non-zero timestamps represent active, non-stream-dropped zero-fact
// generations (such as empty OCI registries or repositories with zero open
// security alerts), transitioning runtime health from registered to observed
// and reporting a distinct readiness blocker ("clean scan completed with zero
// facts") rather than "no fact evidence observed yet" (#12477). Unattributable
// zero-count rows never synthesize a phantom unregistered runtime row when
// registered instances exist for that family.
//
// GenerationDeadLetterSnapshot captures collector generation commit failures
// quarantined before normal projector/reducer work items existed.
//
// CatalogEntry, DefaultCatalog, and KnownKinds describe the readiness
// catalog: the deterministic spine of the promotion-proof report. Every
// catalog entry produces at least one proof row even when no instance is
// configured, so an unconfigured lane is explicit rather than silently
// absent. DefaultCatalog mirrors scope.AllCollectorKinds so a new collector
// kind automatically gets a synthesized readiness lane.
//
// RuntimeStatus is the unified operator view of one collector runtime
// identity, merged from workflow-coordinator registration, AWS cloud-scan
// evidence (including aws_warning denied/skipped service rollups that mark
// health partial instead of observed), vulnerability-source evidence, and
// persisted fact evidence.
// RuntimeStatuses derives it without I/O. PromotionProof and PromotionProofs
// derive the per-collector-family readiness verdict (implemented, partial,
// failed, stale, gated, disabled, permission_hidden, or unsupported) from a
// RuntimeStatus and the catalog, following a fixed precedence so a reviewer
// always sees the most actionable blocker first. When a family has both active
// (enabled) and retired disabled sibling instances, active instances are
// authoritative for PromotionProofs and RollupFamilyProofs; PromotionDisabled
// is reported only when every configured instance for that family is disabled
// or deactivated, and retired disabled siblings are surfaced separately as
// non-blocking historical metadata in RetiredDisabledInstances (RetiredInstance)
// and FamilyProof (#12218).
//
// TerminalFailure is the newest unresolved terminal work-item failure for one
// collector instance, supplied by the storage reader through
// Evidence.TerminalFailures. The reader selects it by the failed_terminal
// work-item status, not the last_failure_terminal flag, so every value is
// terminal and carries no flag of its own. RuntimeStatuses degrades the matching registered
// instance and sets LastFailureClass, LastFailureOperation,
// LastFailureTerminal, and LastFailureAt; PromotionProofs then reports the
// instance as failed with the blocker "terminal fetch failure: <class>
// (<operation>)". BoundedFailureClassForInstance (and its kind-only form BoundedFailureClassForKind) and
// BoundedFailureOperation keep both
// tokens inside a closed vocabulary (anything else reads as "unknown"; the
// class set is per collector kind), and
// the failure message and provider status code are never carried.
//
// A TerminalFailure may be acknowledged by an operator (#8830). The reader
// returns up to two per instance: the newest unresolved failure no
// acknowledgement covers, and the newest covered one. RuntimeStatuses fills
// LastFailure* and degrades the instance only for the first. The second becomes
// the distinct AcknowledgedFailure sub-record and raises health to partial
// (never healthy; a degraded failure on another scope or a stale vulnerability
// source still wins on health), and
// PromotionProofs reports promotion_state partial with the blocker "terminal
// fetch failure acknowledged: <class> (<operation>)". The operator's reason is
// admin-only and never carried here.
//
// VulnerabilitySourceState captures one durable vulnerability-intelligence
// source checkpoint for operator status and API readiness surfaces. Its
// runtime health follows the terminal status, except that a succeeded row
// whose FreshnessState is stale reads stale, not observed (#9477). Stale ranks
// above partial and below degraded, and PromotionProofs maps it to
// PromotionStale with a source-freshness blocker.
//
// RuntimeStatuses and PromotionProofs are collector-fleet business logic
// that read coordinator, AWS-scan, vulnerability-source, and fact-evidence
// data every one of which the root aggregates into Report. Because this
// package cannot import the root Report type, the root projects the Report
// fields this package's functions need through Report.CollectorEvidence,
// and callers pass that Evidence to the collector-native entry points:
// collector.RuntimeStatuses(report.CollectorEvidence()) and
// collector.PromotionProofs(report.CollectorEvidence(), opts).
//
// The *JSON projections in this package (BackpressureJSONRows,
// RuntimeStatusesJSON, PromotionProofsJSON, VulnerabilitySourcesJSON) are the
// operator-facing wire contract: their struct tags are published API
// consumed by the status HTTP surfaces and MCP status tools, and are locked
// by byte-for-byte goldens at internal/status/testdata/render_json_golden.json,
// render_text_golden.txt, and render_json_key_paths_golden.txt. A golden
// failure is an API break to justify, not a golden to regenerate reflexively.
//
// Symbols in this package alias github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector for core callers (eshu-sdk#143 AC3);
// behavior is owned by the SDK package with zero behavior change.
package collector
