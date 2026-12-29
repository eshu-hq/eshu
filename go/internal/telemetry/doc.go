// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package telemetry owns Eshu's frozen Go data-plane OpenTelemetry contract:
// metric instruments, span names, structured log keys, and shared runtime
// attributes.
//
// The majority-share frozen contract lives in contract.go (metric, span,
// scope, phase, and failure-class names); the metric instruments themselves
// live in instruments.go. Per-family span, dimension, and log-key
// declarations that would otherwise grow contract.go unboundedly live one
// file per family under the leaf subpackages contract, contract/observability,
// and contract/thirdparty (issue #6777) instead of as flat contract_*.go
// files. registration.go and registration_steps.go hold the single explicit,
// ordered registrationSteps list that splices every subpackage family into
// the frozen spanNames, metricDimensionKeys, and logKeys slices — see that
// file's own comment before reordering it. Every subpackage identifier is
// still available as a root telemetry.* name via compat_contract.go,
// compat_observability.go, and compat_thirdparty.go. Metric names use the
// eshu_dp_ prefix; new dimensions and span names must be registered before
// use, including
// documentation extraction counters, Terraform-state collector spans, webhook
// listener spans, OCI registry collector spans, and the safe_locator_hash and
// warning_kind dimensions used by the tfstate output, module, warning emission,
// correlation drift-match, drift-admission, drift-intent enqueue, AWS
// cloud-runtime orphan and unmanaged resource, webhook, and OCI registry
// counters. Webhook listener intake registers provider,
// event_kind, decision, status, SpanWebhookHandle, and SpanWebhookStore. OCI
// registry intake registers operation, media_family, artifact_family,
// SpanOCIRegistryScan, and SpanOCIRegistryAPICall. The reducer drift handlers use
// SpanReducerDriftEvidenceLoad for config_state_drift and
// SpanReducerAWSRuntimeDriftEvidenceLoad for aws_cloud_runtime_drift so traces
// separate Terraform config-vs-state joins from AWS runtime ARN joins.
// SpanQueryChangeSurfaceInvestigation names the prompt-facing change-surface
// route that combines target resolution, content handles, and bounded graph
// traversal. SpanQueryHardcodedSecretInvestigation names the prompt-facing
// security route that returns redacted hardcoded-secret candidates from indexed
// content and keeps that span name in contract/query_spans.go.
// SpanQueryEvidenceCitationPacket names the prompt-facing citation
// hydration route that turns explicit content handles into bounded source and
// documentation proof. SpanQuerySemanticEvidence names the opt-in semantic
// documentation observation and code-hint fact read path, keeping semantic
// provenance traces separate from deterministic documentation, code, and graph
// truth routes. SpanQuerySBOMAttestationAttachments names the
// digest/document-anchored SBOM and attestation attachment read path.
// SpanQueryAdvisoryEvidence names the source-only advisory evidence read path,
// SpanQueryAdvisoryCatalog names the browsable, summary-only CVE-intelligence
// catalog read path,
// SpanQueryWorkItemEvidence names the bounded Jira/work-item source evidence
// read path,
// SpanQueryFreshnessGenerationLifecycle names the bounded scope generation
// lifecycle drilldown read path,
// SpanQueryFreshnessChangedSince names the bounded repository-scope changed-since
// delta read path,
// and SpanQuerySupplyChainImpactExplanation names the bounded vulnerability
// finding/advisory explanation route. Pipeline stage, graph-backend, and
// failure-class names
// stay centralized here so runtime packages can report comparable events
// without inventing local label vocabularies. The drift loader's module-aware join
// (issue #169) registers
// the DriftUnresolvedModuleCalls counter and the
// MetricDimensionDriftUnresolvedModuleReason dimension here so the closed
// enum of unresolvable-module reasons (external_registry, external_git,
// external_archive, cross_repo_local, cycle_detected, depth_exceeded,
// module_renamed) stays anchored to the contract surface. The
// streaming-nested-walker work in
// ADR 2026-05-12-tfstate-parser-composite-capture-for-schema-known-paths
// registers the DriftSchemaUnknownComposite counter and the
// MetricDimensionResourceType and MetricDimensionCompositeSkipReason
// dimensions here so operators can detect provider-schema drift and classify
// each skip's cause via the closed-enum reason label; high-cardinality
// companions (attribute_key, source path, error) stay in summary warning facts
// and bounded LogKeyDriftComposite* log attrs, out of metric labels.
// Scanner-worker contracts register analyzer, target_kind, and limit_kind
// dimensions plus claim, analyzer execution, and fact batch spans so isolated
// security analyzer runtimes can prove queue age, duration, CPU, memory,
// retry, dead-letter, target count, and result count without inventing local
// labels.
// Jira source collection registers SpanJiraObserve, SpanJiraFetch, and bounded
// jira.fetch span attributes for search pages, changelog pages, remote-link
// pages, metadata pages, emitted issues, emitted changelog events,
// emitted/rejected remote links, metadata objects scanned/emitted, unsupported
// provider links, unsupported metadata, permission-hidden metadata, stale
// metadata, metadata redactions, partial failures, rate limits, Retry-After
// seconds, and stale updated windows. These stay span attributes rather than
// metric labels so site IDs, issue keys, user identifiers, summaries, metadata
// names, custom-field IDs, and URLs remain out of dashboard cardinality.
// Grafana source collection registers SpanGrafanaObserve, SpanGrafanaFetch,
// provider request, fact emitted, rate-limit, retry, redaction, and fetch
// duration instruments. Instance IDs, titles, datasource names, URLs, query
// models, contacts, notification routes, and token values stay out of metric
// labels.
//
// Prometheus/Mimir source collection registers SpanPrometheusMimirObserve,
// SpanPrometheusMimirFetch, provider request, fact emitted, rate-limit, retry,
// redaction, stale, and fetch duration instruments. Instance IDs, scrape target
// URLs, label values, raw PromQL, annotations, tenant IDs, tenant headers, and
// token values stay out of metric labels.
//
// Loki source collection registers SpanLokiObserve, SpanLokiFetch, provider
// request, fact emitted, rate-limit, retry, redaction, high-cardinality
// rejection, stale, and fetch duration instruments. Instance IDs, label values,
// private URLs, raw LogQL, tenant IDs, tenant headers, and token values stay
// out of metric labels.
//
// Tempo source collection registers SpanTempoObserve, SpanTempoFetch, and
// bounded provider, fact, retry, rate-limit, redaction, high-cardinality, stale,
// and duration instruments for metadata-only trace-signal collection. Raw tag
// values, tenant IDs, trace IDs, spans, request attributes, TraceQL bodies, and
// provider response bodies stay out of metric labels.
// The winners maintainer registers SupplyChainImpactWinnersResweepDuration
// (eshu_dp_supply_chain_impact_winners_resweep_duration_seconds),
// SupplyChainImpactWinnersRows (eshu_dp_supply_chain_impact_winners_rows_total,
// labeled action: inserted, updated, deleted, unchanged),
// SupplyChainImpactWinnersResweepSkipped
// (eshu_dp_supply_chain_impact_winners_resweep_skipped_total) and
// SupplyChainImpactWinnersWatermarkAge
// (eshu_dp_supply_chain_impact_winners_watermark_age_seconds, an observable
// gauge that ages the watermark at scrape time so it climbs through a stall),
// #9774. The keyed resweep (#9805) adds the closed path label (full, keyed,
// audit) to the duration histogram and registers
// SupplyChainImpactWinnersKeysPerSweep, ...IdentifiersConsumed,
// ...CaptureRows (labeled source, counted by the writer through
// RecordSupplyChainImpactWinnersCapture once its transaction commits),
// ...BackstopRepairs, ...AuditSkipped (#9957, audits that could not take the
// resweep lock), and the observable
// gauges ...DirtyLogDepth and ...DirtyLogOldestAge (both union the staging
// queue, #10837), plus ...StagingDepth, ...StagingOldestAge, and the
// ...StagingCollapsed counter. SupplyChainImpactWinnersTickPhaseDuration
// (eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds, #9975) times
// each phase of a keyed tick under the closed phase label claim, collapse,
// consume, build_idents, build_active_facts, apply, sweep_start, stamp, commit, through
// RecordSupplyChainImpactWinnersTickPhase, so a slow tick reads as a slow read or
// a slow write; a phase that fails still records the time it spent.
// The supply-chain reducer registers SupplyChainImpactFanOut
// (eshu_dp_supply_chain_impact_fanout_total), labeled by reducer domain,
// outcome, and cause (epss, kev, advisory, suppression, package_evidence,
// mixed, other — the committing generation's evidence family, #9878); the
// read outcomes (read_error, read_timeout) also carry site (holders,
// in_flight, in_flight_early, manifest_generation, package, repository — the
// read that failed, #10564); the in-flight narrowing outcomes in_flight_kept,
// in_flight_narrowed, in_flight_early_read_failed, and
// in_flight_early_read_skipped count one point per in-flight claim (#10972),
// so an operator can see whether a source retraction reached the scopes
// that hold stale copies (reopened, replay_flagged, pending_noop,
// prefiltered_pending and stamp_widened from #10972, enqueued,
// dead_letter_reopened, dead_letter_skipped, no_active_generation,
// shadow_would_skip (#11613: counted when a succeeded reopen met every
// freshness condition but PR1 still reopened it), deferred;
// the two dead-letter outcomes also carry failure_class, #11147) and whether a pass fanned out only because a retry showed an earlier
// attempt may have died first (crash_recovery) or failed to read its holders
// (read_error, read_timeout), reopen a holder (reopen_error), or record its own
// state (state_error). The supply-chain reducer registers SupplyChainSuppressionDecisions
// (eshu_dp_supply_chain_suppression_decisions_total), labeled by reducer
// domain and outcome state (active, not_affected, accepted_risk,
// false_positive, ignored, expired, provider_dismissed, scope_mismatch,
// advisory_retracted), so operators can detect VEX/operator-policy suppression drift without
// re-running the reducer; provider-dismissed and scope-mismatch counts
// stay separated from operator-asserted hides because they keep audit
// signal rather than hiding findings. The same reducer registers the
// suppression-diff signals (#10019): SupplyChainSuppressionDiffTotal
// (eshu_dp_supply_chain_impact_suppression_diff_total, labeled by domain,
// outcome, and baseline kind), SupplyChainSuppressionDiffDuration
// (eshu_dp_supply_chain_impact_suppression_diff_duration_seconds),
// SupplyChainSuppressionWalkTruncatedTotal, and
// SupplyChainSuppressionNoIdentityScopeTotal, so an operator can see whether a
// suppression-only pass named its CVEs and from what baseline. The same
// reducer registers SupplyChainRemediationDecisions
// (eshu_dp_supply_chain_remediation_decisions_total), labeled by reducer
// domain, outcome (confidence: exact, partial, unknown), and reason (closed
// remediation-reason enum: direct_upgrade_allowed, direct_range_blocked,
// transitive_parent_upgrade_required, no_patched_version,
// multiple_patched_branches, package_manager_unsupported,
// manifest_range_missing, manifest_range_malformed,
// installed_version_missing, installed_version_malformed) so operators can
// see how often Eshu produces an exact advisory-only safe-upgrade path
// versus how many findings still need additional ecosystem support to
// graduate from unknown. It also registers SupplyChainSeverityDecisions
// (eshu_dp_supply_chain_severity_decisions_total), labeled by reducer domain
// and outcome (source_reported, derived_from_vector, label_only, none), so
// operators can watch vector- and label-derived severity replace "none" as
// scopes regenerate (#9693).
// Search decay scoring registers SearchDecayPolicyApplications
// (eshu_dp_search_decay_policy_applications_total), labeled by bounded
// policy_id, evidence_class, and outcome, so operators can diagnose which
// non-canonical ranking metadata policy affected results without turning
// evidence ids, graph handles, repository ids, or service ids into metric
// labels.
// Graph orphan cleanup registers GraphOrphanNodes
// (eshu_dp_graph_orphan_nodes), labeled only by closed node_label values, so
// operators can see residual zero-relationship graph nodes without exposing
// repository or resource identities.
// SpanAttrWorkItemEvidence* constants name the bounded work-item evidence
// query span counts for query volume, returned rows, evidence states, and
// truncation without adding tenant, user, issue, URL, or summary values to
// metric labels.
// SpanAttrGraphReadOutcome, SpanAttrGraphReadAttempts,
// SpanAttrGraphReadConfiguredDeadlineMS, and SpanAttrGraphReadQueryName
// describe the bounded Neo4jReader policy. The shared outcome vocabulary
// distinguishes a graph-policy deadline from an earlier caller deadline
// without recording raw (unredacted) query text, graph addresses, or raw
// driver errors. SpanAttrGraphReadStatementFingerprint (span, every read) and
// LogKeyGraphReadStatementFingerprint/LogKeyGraphReadStatementHead (the
// query.graph_read.warning log, slow/deadline/unavailable outcomes) name the
// exact Cypher statement shape behind a read: the fingerprint is a sha256 hash
// and the head is a bounded statement text, both computed over the statement's
// redacted shape (every numeric and string literal replaced by <REDACTED>,
// booleans and null kept, comments dropped, whitespace collapsed; implemented
// by the query-side graph statement redactor moved to eshu-api), so together
// they identify the statement shape without recording a bound parameter value
// or an inline literal.
// LogKeyGraphReadError (the query.graph_read.error log) is the one field that
// carries driver text, for a read the backend failed outside the deadline and
// availability classes: its first line passes through the same literal
// redaction and the lines that quote the statement are dropped, because the
// client-facing error is the fixed "graph query failed" (#7253).
// LogKeyPostgresStoreOperation, LogKeyPostgresStoreSQLState,
// LogKeyPostgresStoreStatementHead and LogKeyPostgresStoreError (the
// postgres.store.error log, #7253) are the Postgres counterpart: the error field
// describes the failure, truncated, because the client-facing error for a failed
// store read is one of four fixed strings, and withholds encode failure and data
// exception text, which can echo a bound value (#12063); the statement head
// carries the store's SQL with $N placeholders, never a bound value.
// Callers must reuse existing log keys and Attr* helpers before adding new
// names. High-cardinality values such as file paths, fact identifiers,
// repository names, delivery IDs, source paths, and attribute keys belong in
// spans or logs, never in metric labels, so dashboards and alerts stay bounded.
// SCIP snapshot attempt telemetry uses only bounded language and result labels;
// result values distinguish used, disabled, unsupported-language,
// unavailable-binary, indexer-failed, parse-failed, and empty-result outcomes
// without exposing repository names, file paths, or index paths.
// Resource identifiers that may carry sensitive names use SafeResourceLogAttrs
// before they enter logs, which preserves correlation through a deterministic
// fingerprint and bounded type fields without copying the raw identifier.
//
// Contract and logging leaf symbols in this package alias github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract for core callers (eshu-sdk#143 AC3);
// behavior is owned by the SDK package with zero behavior change.
// NewProviders also installs the global W3C TraceContext + Baggage propagator
// from github.com/eshu-hq/eshu-sdk/otel alongside the global TracerProvider
// and MeterProvider so HTTP and stdio propagation share one standard format.
package telemetry
