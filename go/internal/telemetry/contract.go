// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package telemetry defines the frozen Go data-plane observability contract.
package telemetry //nolint:filelength // 685-line contract doc: SpanNames/LogKeys/MetricDimensionKeys tables are referenced as a single frozen table by the X2 verifier and dashboards. Splitting breaks the table → row parity guarantee. //nolint:dirgate // #6777 approved tree keeps this base-registry file at root beside the contract/ declaration subpackage; registration order lives in registration.go.

import (
	"errors"
	"maps"
	"strings"
)

const (
	// DefaultServiceNamespace is the stable namespace shared by Go data-plane
	// runtimes when they publish telemetry resources.
	DefaultServiceNamespace = "eshu"
	// DefaultSignalName is the shared OTEL instrumentation name for the data
	// plane bootstrap substrate.
	DefaultSignalName = "eshu/go/data-plane"

	// InstrumentationScopeName is the stable package-level scope name used by
	// the telemetry bootstrap contract itself.
	InstrumentationScopeName = "eshu/go/internal/telemetry"
)

// Metric dimension keys define the stable labels used by the Go data-plane
// telemetry contract.
const (
	MetricDimensionScopeKind     = "scope_kind"
	MetricDimensionSource        = "source"
	MetricDimensionSourceSystem  = "source_system"
	MetricDimensionCollectorKind = "collector_kind"
	// MetricDimensionCollectorInstanceID labels per-family instruments with
	// the collector instance. The value space is the operator-configured
	// instance set, so it stays low-cardinality.
	MetricDimensionCollectorInstanceID = "collector_instance_id"
	// MetricDimensionClaimPriority labels fair-claim instruments with the
	// scheduler target-class rank (0-4, see schedule.TargetClassRank). The
	// value space is the closed rank set, so it stays low-cardinality.
	MetricDimensionClaimPriority = "claim_priority"
	// MetricDimensionClaimMode labels reducer live-lease-conflict deferrals
	// (#11081) with the closed claim path that deferred: "batch"
	// (ReducerQueue.ClaimBatch) or "single" (ReducerQueue.Claim). Derived
	// from the caller, never from row data.
	MetricDimensionClaimMode = "claim_mode"
	// MetricDimensionConstraint labels reducer live-lease-conflict deferrals
	// (#11081) with the closed unique index that rejected the claim:
	// "main" (fact_work_items_reducer_live_lease_uniq) or the retained closed
	// label "mirror" (retired with fact_work_item_leases in #12918 PR 3).
	// Derived from pgconn pgErr.ConstraintName, never from row data.
	MetricDimensionConstraint = "constraint"
	// MetricDimensionFairnessKey labels the bounded top-N per-key depth
	// gauge only (at most WorkflowFairnessTopKeys series per collector
	// family, enforced at the emission site). Raw fairness keys embed
	// account and provider identifiers and are otherwise unbounded: they
	// belong on spans and logs, never on any other metric label.
	MetricDimensionFairnessKey = "fairness_key"
	MetricDimensionDomain      = "domain"
	// MetricDimensionPacingSignal labels claim-pacing instruments (#8470)
	// with the engaging depth signal. The value space is the closed pair
	// "domain" / "global", so it stays low-cardinality.
	MetricDimensionPacingSignal = "pacing_signal"
	// MetricDimensionExecutionMode labels shared-edge write instruments
	// with the closed execution-mode set ("group", "artifact-sequential").
	// Producers must never use raw statement text or row data here.
	MetricDimensionExecutionMode = "execution_mode"
	MetricDimensionPartitionKey  = "partition_key"
	// MetricDimensionPartitionID labels per-(domain, partition) shared-projection
	// histograms with the numeric partition slot (0-based, bounded by
	// ESHU_SHARED_PROJECTION_PARTITION_COUNT). It is a small closed set (≤64
	// partitions by operator choice), never a raw intent id or scope id.
	MetricDimensionPartitionID  = "partition_id"
	MetricDimensionRunner       = "runner"
	MetricDimensionLookupResult = "lookup_result"
	MetricDimensionErrorType    = "error_type"
	MetricDimensionRepoSizeTier = "repo_size_tier"
	MetricDimensionSkipReason   = "skip_reason"
	MetricDimensionNodeType     = "node_type"
	// MetricDimensionNodeLabel labels graph maintenance metrics with a closed
	// Cypher label such as Repository, Platform, or EvidenceArtifact. Producers
	// must never use raw node ids, names, paths, or provider locators here.
	MetricDimensionNodeLabel = "node_label"
	// MetricDimensionAgeBucket labels active-generation gauges with a closed
	// activation-age bucket (fresh, aging, draining, stuck). Producers must
	// never use raw scope ids, generation ids, or timestamps here.
	MetricDimensionAgeBucket  = "age_bucket"
	MetricDimensionEdgeType   = "edge_type"
	MetricDimensionWritePhase = "write_phase"
	MetricDimensionOutcome    = "outcome"
	// MetricDimensionStatement labels the per-statement impact write-transaction
	// histogram (#11430) with the closed 14-member set: conflict_lock,
	// suppression_diff, affected_product_diff, admission, stored_read, fact_insert,
	// supports_upsert, winners_capture, retract, supports_delete, recovery_read,
	// pass_state, go_evidence_close, commit — never a raw statement, scope,
	// generation, CVE, fact id or repository.
	MetricDimensionStatement = "statement"
	// MetricDimensionAdvisoryType labels the GHSA rolling-window signals
	// (#10037) with the closed advisory type: reviewed or malware.
	// Producers must never use raw scope ids or window bounds here.
	MetricDimensionAdvisoryType = "advisory_type"
	// MetricDimensionPhase labels the delta-baseline fence counter (#7319)
	// with the closed phase that decided: preflight or ack. The
	// package-consumption scope-rebuild counter (#7663) uses it for its
	// closed pass phase: initial or dirty_repair. The keyed winners tick
	// (#9975) uses it for its closed tick phase, the
	// SupplyChainImpactWinnersPhase* constants.
	MetricDimensionPhase = "phase"
	// MetricDimensionWriter labels the Repository stub-creation counter
	// (#7446) with the closed shared-edge writer: repo_dependency or
	// submodule_pin.
	MetricDimensionWriter = "writer"
	// MetricDimensionDirection labels the retired-relationship counter
	// (#7324 item: per-direction split) with the closed direction of the
	// dropped edge from the retired Repository: incoming or outgoing.
	// Producers must never use raw relationship types here; those stay in
	// the log's capped per-type map.
	MetricDimensionDirection = "direction"
	// MetricDimensionEdgeClass labels the retired-relationship counter
	// (#7324 item: per-type split) with the closed owner family derived
	// from the dropped edge's evidence_source: projector (projector/*),
	// reducer (any other present source), or other (missing source).
	MetricDimensionEdgeClass = "class"
	// MetricDimensionState labels the repository selection scope gauge
	// (#7625) with the closed selection state: selected, not_listed_pending,
	// not_listed, archived_excluded, or rule_excluded.
	MetricDimensionState = "state"
	// MetricDimensionSelectorKind labels the repository selection evaluation
	// counter (#7625, #7765) with the closed selector kind: github_org,
	// explicit, or gitlab_group.
	MetricDimensionSelectorKind = "selector_kind"
	// MetricDimensionClassification labels the repository selection probe
	// counter and classification gauge (#8454) with the closed upstream
	// classification: transferred, renamed, still_present,
	// not_found_or_inaccessible, kept_prior (counter only), or unclassified
	// (gauge only).
	MetricDimensionClassification = "classification"
	// MetricDimensionGuardrail labels counters for bounded guardrail classes
	// that are not admission or correlation outcomes.
	MetricDimensionGuardrail = "guardrail"
	// MetricDimensionPolicyID labels bounded policy counters, such as search
	// decay scoring decisions, with a configured low-cardinality policy token.
	MetricDimensionPolicyID = "policy_id"
	// MetricDimensionEvidenceClass labels search and evaluation counters with a
	// closed evidence family such as ci_run, deployment_event, or
	// relationship_candidate.
	MetricDimensionEvidenceClass = "evidence_class"
	MetricDimensionBackendKind   = "backend_kind"
	// MetricDimensionConfidence labels reducer read-model metrics with a closed
	// confidence enum such as exact, partial, or unknown.
	MetricDimensionConfidence = "confidence"
	// MetricDimensionRiskType labels posture-observation metrics with bounded
	// risk classes, never raw principal, role, path, or policy identifiers.
	MetricDimensionRiskType = "risk_type"
	// MetricDimensionSeverity labels posture-observation metrics with bounded
	// operator severity classes.
	MetricDimensionSeverity = "severity"
	MetricDimensionResult   = "result"
	MetricDimensionReason   = "reason"
	MetricDimensionKind     = "kind"
	MetricDimensionAction   = "action"
	// MetricDimensionLinkKind labels changed-since link metrics with the
	// closed link kind (root, incremental, none).
	MetricDimensionLinkKind = "link_kind"
	// MetricDimensionMCPMethod labels eshu_dp_mcp_transport_auth_denied_total
	// with the bounded JSON-RPC method a denied MCP transport request named
	// (initialize, tools/list, tools/call, ping, notifications/initialized,
	// "sse", "other", or "unknown"), never a raw unbounded string parsed from
	// an unauthenticated request body.
	MetricDimensionMCPMethod = "mcp_method"
	// MetricDimensionMCPTransportAuthDenyReason labels
	// eshu_dp_mcp_transport_auth_denied_total with the closed enum of why the
	// MCP transport refused a request, which an operator has to read before
	// deciding whether anything is wrong at all:
	//   - unauthenticated: no credential, or one that did not resolve. This is
	//     the series to watch for credential stuffing and catalog enumeration.
	//   - session_principal_mismatch: a valid credential posted into an SSE
	//     session a different principal opened.
	//   - route_policy: a credential that authenticated and was then refused
	//     by route admission -- an all-scope bearer on GET /sse or
	//     POST /mcp/message under hosted_multi_tenant or an unrecognized
	//     governance mode, where its grant predicate would go inert and the
	//     read would cross tenants. The deployment is behaving as configured;
	//     the remedy is a narrower credential or hosted_single_tenant, never a
	//     credential reset.
	// The string value is "reason" -- the same short label as
	// MetricDimensionReason, which the metricDimensionKeys registry
	// deduplicates on -- but the constant exists so this counter's closed
	// vocabulary is anchored to the contract. The producer is the eshu-mcp
	// satellite's transport-auth layer since #13258 retired the in-tree MCP
	// transport; core keeps the label contract so dashboards and alerts keep
	// one vocabulary.
	MetricDimensionMCPTransportAuthDenyReason = "reason"
	// MetricDimensionAuthPath labels every eshu_dp_gcp_freshness_events_total
	// series with a bounded four-value enum: "shared_token" or "oidc" (the
	// webhook listener's accepted auth path that authenticated the inbound
	// push), "none" (the webhook listener rejected the request — neither path
	// matched), or "n/a" (AuthPathNotApplicable: the coordinator's downstream
	// handoff loop, which has no request to authenticate, and the webhook
	// intake host, which is not the provider-authenticating hop). Every producer of this counter MUST set
	// this label so all series share one label set; producers must never use
	// a raw header, token, or claim value here.
	MetricDimensionAuthPath  = "auth_path"
	MetricDimensionProvider  = "provider"
	MetricDimensionEventKind = "event_kind"
	MetricDimensionDecision  = "decision"
	MetricDimensionStatus    = "status"
	MetricDimensionOperation = "operation"
	// MetricDimensionScopeClass labels scoped content-search metrics with the
	// scope shape that ran: "single" (one repository) or "multi" (a set).
	// Derived from the operation, never from repo ids.
	MetricDimensionScopeClass = "scope_class"
	// MetricDimensionPatternClass labels scoped content-search metrics with
	// the pattern shape that ran: "trigram", "no_trigram", "short", or
	// "wildcard". Derived from the raw pattern by
	// query.scopedSearchPatternClass; the label carries the class only, never
	// the pattern text.
	MetricDimensionPatternClass = "pattern_class"
	// MetricDimensionGate labels graph-write backpressure metrics with the
	// permit-pool class a write drew from: "canonical" (canonical,
	// handler-edge, shared-projection, secrets/IAM, orphan-sweep, and
	// materializer writes), "semantic" (the semantic entity write path), or
	// "aggregate" (the legacy-only-mode outer pool that bounds the combined
	// canonical+semantic total to the legacy ceiling; only emits while neither
	// per-class env is set). Splitting the pool by gate is issue #4448: before
	// the split, a slow semantic write could starve canonical writes (and vice
	// versa) because both drew from one shared permit pool (head-of-line
	// blocking). The value space is this closed three-member set plus
	// "unknown" as the coercion target for any out-of-vocabulary value a
	// future call-site mistake might pass (see
	// graphbackpressure.IsValidGateName); it must never carry a raw operation
	// or statement name.
	MetricDimensionGate    = "gate"
	MetricDimensionService = "service"
	// MetricDimensionErrorClass labels counters with a decoded aws_warning
	// error class (throttled, network_timeout, access_denied,
	// permission_denied, not_found, loader_error). The class set is closed,
	// so it stays low-cardinality; provider error codes are never used.
	MetricDimensionErrorClass     = "error_class"
	MetricDimensionAccount        = "account"
	MetricDimensionRegion         = "region"
	MetricDimensionMediaFamily    = "media_family"
	MetricDimensionArtifactFamily = "artifact_family"
	MetricDimensionEcosystem      = "ecosystem"
	MetricDimensionStatusClass    = "status_class"
	// MetricDimensionRoute labels per-endpoint API/MCP request metrics with the
	// matched route pattern (e.g. "GET /api/v0/iac/resources"). The value space
	// is the fixed set of registered routes, so it stays low-cardinality; raw
	// request paths with identifiers are never used.
	MetricDimensionRoute        = "route"
	MetricDimensionFailureClass = "failure_class"
	// MetricDimensionAttempt labels deferral-classification counters with the
	// reducer attempt bucket that produced the verdict ("1", "2", "3plus").
	// Producers MUST use AttemptBucketForCount; raw attempt numbers are not
	// allowed. The bucket set is closed, so it stays low-cardinality.
	MetricDimensionAttempt = "attempt"
	// MetricDimensionOrigin labels the advisory-group projection
	// winners-watermark wait verdicts (#11080) with the closed advisory
	// origin the verdict attributes to: "nvd" for CVE-class groups,
	// "ghsa" for GHSA-class groups, "other" for anything else. Producers
	// MUST pass one of the three closed values; raw advisory or group ids
	// are never allowed.
	MetricDimensionOrigin   = "origin"
	MetricDimensionFactKind = "fact_kind"
	// MetricDimensionSourceFileKind labels content-entity emission counters with
	// a bounded classification of the originating source file:
	//   "code"             — ordinary source file parsed by the language engine
	//   "package_manifest" — dependency manifest or lockfile (go.mod, package-lock.json, Cargo.lock, etc.)
	//   "config"           — infra / config artifact (Dockerfile, Terraform, Helm, etc.)
	//   "other"            — any other artifact type returned by the parser
	//
	// This dimension lets operators distinguish a content_entity explosion caused
	// by a lockfile parser from normal code-entity growth without manual SQL.
	// Cardinality is bounded: producers MUST use the SourceFileKind* constants.
	MetricDimensionSourceFileKind = "source_file_kind"
	// MetricDimensionBootstrapPhase labels bootstrap pipeline phase duration
	// histograms with a bounded phase name from the BootstrapPhase* set.
	// Producers MUST use those constants; raw stage strings are not allowed.
	MetricDimensionBootstrapPhase = "bootstrap_phase"
	// MetricDimensionResourceScope labels Kubernetes live collection metrics
	// with a bounded resource scope such as namespaces, pods, deployments, or
	// services. It is a closed enum of resource families, never namespace or
	// object names, so it stays low-cardinality.
	MetricDimensionResourceScope = "resource_scope"
	MetricDimensionDocumentType  = "document_type"
	// MetricDimensionSafeLocatorHash labels Terraform-state metrics with the
	// scope-level safe locator hash so operators can group counters per state
	// without exposing bucket names, S3 keys, or local paths.
	MetricDimensionSafeLocatorHash = "safe_locator_hash"
	// MetricDimensionWarningKind labels Terraform-state warning metrics with
	// the warning category (state_in_vcs, state_too_large, output_value_dropped,
	// etc.) emitted by the streaming parser.
	MetricDimensionWarningKind = "warning_kind"
	// MetricDimensionPack labels correlation metrics with the rule-pack
	// identifier (e.g. "terraform_config_state_drift"). The value space is the
	// fixed set of pack names registered through FirstPartyRulePacks().
	MetricDimensionPack = "pack"
	// MetricDimensionRule labels correlation metrics with one rule name from
	// the rule pack (e.g. "match-config-against-state"). Cardinality is
	// bounded by the rule count in each pack.
	MetricDimensionRule = "rule"
	// MetricDimensionDriftKind labels drift-detection metrics with the closed
	// enum of drift kinds: added_in_state, added_in_config, attribute_drift,
	// removed_from_state, removed_from_config.
	MetricDimensionDriftKind = "drift_kind"
	// MetricDimensionDriftUnresolvedModuleReason labels
	// eshu_dp_drift_unresolved_module_calls_total with the closed enum of
	// reasons the drift loader could not resolve a Terraform module call's
	// source to a local directory under the same repo snapshot:
	// external_registry, external_git, external_archive, cross_repo_local,
	// cycle_detected, depth_exceeded, module_renamed. The string value is
	// "reason" — same short label as MetricDimensionReason but the constant
	// exists so the drift counter's semantic dimension is anchored to this contract and
	// future contributors can find every counter that uses it via
	// grep-by-constant. Referenced from
	// go/internal/storage/postgres/tfstate/drift_evidence_module_prefix.go.
	MetricDimensionDriftUnresolvedModuleReason = "reason"
	// MetricDimensionResourceType labels
	// eshu_dp_drift_schema_unknown_composite_total with the Terraform resource
	// type (e.g. "aws_s3_bucket") whose composite attribute the streaming
	// nested walker dropped or refused before capture. Cardinality is bounded
	// by the schema bundle; the high-cardinality attribute_key stays in summary
	// warning facts and structured logs; metric labels must stay
	// low-cardinality.
	MetricDimensionResourceType = "resource_type"
	// MetricDimensionCompositeSkipReason labels
	// eshu_dp_drift_schema_unknown_composite_total with a closed enum that
	// disambiguates why the streaming nested walker dropped a composite. The
	// cases carry different operator signals:
	//   - schema_unknown: the resolver does not recognize the (resource_type,
	//     attribute_key) pair; refresh the provider-schema bundle.
	//   - shape_mismatch: the resolver recognizes the pair, but the state
	//     JSON shape disagreed with the schema and the walker bailed mid-walk;
	//     investigate the state file and the walker error.
	//   - known_sensitive_key: the redaction policy classified the top-level
	//     composite source path as sensitive before the walker started.
	//   - unknown_redaction_ruleset or unknown_field_kind: redaction policy
	//     setup was incomplete or unsafe, so the parser failed closed.
	// Cardinality is bounded by the closed enum. The closed-enum values live
	// in terraformstate.CompositeCaptureSkipReason* and producers MUST use
	// those constants.
	//
	// The wire key intentionally shares the "reason" string with
	// MetricDimensionReason and MetricDimensionDriftUnresolvedModuleReason
	// because the metricDimensionKeys() registry deduplicates on the wire
	// label; the constant exists so the composite counter's semantic
	// dimension is anchored to this contract and grep-by-constant locates
	// every counter that uses it.
	MetricDimensionCompositeSkipReason = "reason"
	// MetricDimensionRelationshipType labels the AWS relationship edge
	// projection counter (eshu_dp_aws_relationship_edges_total) with the AWS
	// relationship type (e.g. "USES_KMS_KEY", "ATTACHED_TO_VPC"). Cardinality is
	// bounded by the closed set of relationship types the scanner fleet emits.
	MetricDimensionRelationshipType = "relationship_type"
	// MetricDimensionJoinMode labels the AWS relationship edge projection counter
	// with the closed enum of target resolution modes the in-memory join index
	// uses: arn, bare_id, correlation_anchor, or unresolved when no endpoint was
	// found. It lets an operator answer "which join mode is losing edges, and is
	// it because the target service was not scanned in this scope?" at 3 AM.
	MetricDimensionJoinMode = "join_mode"
	// MetricDimensionOwnershipFamily labels graphowner's per-writer-family
	// signals with a closed enum of writer names. Two independent closed sets
	// share this key (the metricDimensionKeys registry dedupes on the wire
	// label, matching MetricDimensionReason's documented sharing convention):
	// the #5007 cross-scope ownership contention counter
	// (eshu_dp_cross_scope_ownership_contended_rows_total) uses cloud_resource,
	// ec2_instance, kubernetes_workload; the #5101 lock-only gate locked-rows
	// counter and lock-wait histogram
	// (eshu_dp_lock_only_gate_locked_rows_total,
	// eshu_dp_lock_only_gate_lock_wait_seconds) use rds_posture,
	// ec2_internet_exposure, ec2_block_device_kms_posture,
	// s3_internet_exposure, ec2_instance_identity, indirect_exposure,
	// cloudflare_node_properties. It lets an operator answer
	// "which node family is losing cross-scope contention, or generating
	// lock-only gating volume/wait, and how often?" at 3 AM. The #12258
	// supply-chain graph counter (eshu_dp_supply_chain_graph_writes_total)
	// reuses it for sbom_attestation_graph, cicd_graph,
	// security_alert_graph, and advisory_group_impact. The #12263 graph
	// bridge counter (eshu_dp_graph_bridge_writes_total) reuses it for
	// work_item_graph, incident_work_item_tracking,
	// documentation_document_graph, and incident_security_finding.
	MetricDimensionOwnershipFamily = "family"
	// MetricDimensionCoverageSignal labels the observability coverage correlation
	// counter (eshu_dp_observability_coverage_correlations_total) with the closed
	// enum of coverage signal classes: alarm, composite_alarm, dashboard,
	// datasource, folder, alert_rule, log_group, trace_sampling, scrape_target,
	// rule, metric_route, log_route, trace_route, log_signal, trace_signal, and
	// unsupported. Cardinality is bounded by that closed set so an operator can
	// answer "which observability signal class is losing coverage?" at 3 AM.
	MetricDimensionCoverageSignal = "coverage_signal"
	// MetricDimensionResolutionMode labels the observability coverage COVERS edge
	// projection counter (eshu_dp_observability_coverage_edges_total) with the
	// closed enum of target resolution modes the coverage index uses: arn,
	// bare_id, or correlation_anchor. It lets an operator answer "which identity
	// path proved the covered edges, and is exact coverage shrinking?" at 3 AM.
	MetricDimensionResolutionMode = "resolution_mode"
	// MetricDimensionEndpointKind labels the security-group endpoint node
	// materialization counter (eshu_dp_security_group_endpoint_nodes_total) with
	// the closed enum of network-reachability endpoint node kinds the reducer
	// materializes: cidr_block or prefix_list. Cardinality is bounded by that
	// closed set so an operator can answer "are CIDR or prefix-list endpoint nodes
	// landing, and did a generation produce zero?" at 3 AM.
	MetricDimensionEndpointKind = "endpoint_kind"
	// MetricDimensionPrincipalKind labels the IAM CAN_ASSUME edge projection
	// counter (eshu_dp_iam_can_assume_edges_total) with the closed enum of
	// resolved assuming-principal node kinds: role or user. Cardinality is
	// bounded by that closed set so an operator can answer "are role- or
	// user-assumed trust edges landing, and did a generation produce zero?" at
	// 3 AM.
	MetricDimensionPrincipalKind = "principal_kind"
	// MetricDimensionCloudFormationSection labels
	// CloudFormationPositionFallbacks (issue #5328) with the closed
	// CloudFormation section name the fallback occurred in: Parameters,
	// Conditions, Resources, or Outputs. Never a raw entity or export name.
	MetricDimensionCloudFormationSection = "cloudformation_section"
)

// Span names define the stable data-plane tracing contract.
const (
	SpanCollectorObserve     = "collector.observe"
	SpanCollectorStream      = "collector.stream"
	SpanScopeAssign          = "scope.assign"
	SpanFactEmit             = "fact.emit"
	SpanProjectorRun         = "projector.run"
	SpanReducerIntentEnqueue = "reducer_intent.enqueue"
	SpanReducerRun           = "reducer.run"
	SpanReducerBatchClaim    = "reducer.batch_claim"
	// SpanSupplyChainImpactFanOut wraps one supply-chain impact pass's holder
	// fan-out (#9695): the holder read and the reopen statements. Attributes
	// carry the source scope, generation, holder count, and outcome counts.
	SpanSupplyChainImpactFanOut = "supply_chain_impact.fanout"
	// SpanSupplyChainImpactSuppressionDiff wraps one supply-chain impact
	// pass's suppression diff (#10019): the candidate read and the walk,
	// inside the writer transaction. The handler opens it around the write
	// when the pass's generation carries suppressions; attributes carry the
	// action, baseline kind, row and id counts, and the diff duration.
	SpanSupplyChainImpactSuppressionDiff = "supply_chain_impact.suppression_diff"
	// SpanSupplyChainImpactWinnersResweep wraps one supply-chain impact winners
	// resweep (#9774): the lease-held transaction that reconciles the winners
	// read model. Attributes carry the inserted, updated, deleted and unchanged
	// row counts, or skipped when another resweep was in flight.
	SpanSupplyChainImpactWinnersResweep = "supply_chain_impact.winners_resweep"
	// SpanMediaTranscriptEngineRun wraps one out-of-process local
	// speech-to-text engine run behind the document/media Engine contract
	// (#9729). Attributes carry the engine name, closed outcome, input bytes,
	// audio duration, and segment counts; never transcript text or paths.
	SpanMediaTranscriptEngineRun = "media.transcript_engine.run"
	// SpanMediaTranscriptExtract wraps one media transcript extraction: media
	// preflight, the engine call, and redaction into documentation facts
	// (#9729, caller lane #8879). Attributes carry only bounded values
	// (status, input bytes, segment and redaction counts), never transcript
	// text.
	SpanMediaTranscriptExtract = "media.transcript_extract"
	// SpanReducerChangedSinceLink wraps one changed-since link transaction
	// (#7127 PR-3a): one activation of one scope linked, broken or retried.
	SpanReducerChangedSinceLink = "reducer.changed_since_link"
	// SpanReducerActivationObligationSettle wraps one activation obligation
	// settle (#7584): finalize, the maintenance callback when the phase is
	// missing, and the second finalize, with scope_id, generation_id,
	// claim_token, outcome and any hold or failure reason as attributes.
	SpanReducerActivationObligationSettle = "reducer.activation_obligation_settle"
	// SpanReducerProducerActivationSettle wraps one producer activation
	// settle (#7635): claim age, the dependency-index reopen and the
	// token-fenced completion, with scope_id, generation_id, claim_token,
	// outcome and any failure reason as attributes.
	SpanReducerProducerActivationSettle = "reducer.producer_activation_settle"
	// SpanReducerEshuSearchIndexWrite wraps the reducer-owned persisted search
	// index write path for curated EshuSearchDocument projection. It covers
	// document/term retire, document/term upsert, and stats refresh work so a
	// trace can distinguish index refresh latency from the broader reducer run.
	SpanReducerEshuSearchIndexWrite = "reducer.eshu_search_index_write"
	// SpanReducerDriftEvidenceLoad wraps the PostgresDriftEvidenceLoader call
	// for one config_state_drift intent. Children spans on the InstrumentedDB
	// surface each component query (config-side terraform_resources, active
	// state-snapshot lookup, current and optional prior state-resources, and
	// the prior-config-addresses walk that activates removed_from_config).
	// Operators reading a trace can tell which of those is slow without
	// instrumenting each call site individually.
	SpanReducerDriftEvidenceLoad = "reducer.drift_evidence_load"
	// SpanReducerAWSRuntimeDriftEvidenceLoad wraps the Postgres AWS runtime
	// drift loader. Child Postgres query spans expose the AWS-resource scan,
	// bounded active-state ARN join, and config-owner lookup per state scope.
	SpanReducerAWSRuntimeDriftEvidenceLoad = "reducer.aws_runtime_drift_evidence_load"
	// SpanReducerCodeDriftedEvidenceLoad wraps the Postgres code-drifted
	// loader. Child Postgres query spans expose the band self-join
	// nomination, the member row lookup, and the exclusion counters per
	// repo scope.
	SpanReducerCodeDriftedEvidenceLoad = "reducer.code_drifted_evidence_load"
	// SpanReducerMultiCloudRuntimeDriftEvidenceLoad wraps the Postgres
	// multi-cloud runtime drift loader (issues #1997, #1998). Child Postgres
	// query spans expose the observed provider-inventory scan, the bounded
	// active-state identity join, and the config-owner lookup per state scope so
	// a trace shows which sub-scan is slow without instrumenting each call site.
	SpanReducerMultiCloudRuntimeDriftEvidenceLoad = "reducer.multi_cloud_runtime_drift_evidence_load"
	// SpanReducerAWSRelationshipMaterialization wraps the AWS relationship edge
	// projection (issue #805): fact load, in-memory join-index build, target
	// resolution across the three join modes, and the batched MATCH-MATCH-MERGE
	// edge write. The span carries materialized vs unresolved edge counts so a
	// trace shows whether forward-looking targets degraded gracefully.
	SpanReducerAWSRelationshipMaterialization = "reducer.aws_relationship_materialization"
	// SpanReducerAWSCloudImageMaterialization wraps the AWS cloud-image edge
	// projection (issue #5450): fact load, source CloudResource join-index
	// build, resolved_image_uri digest-ref parsing, and the batched
	// MATCH-MATCH-MERGE CloudResource -> ContainerImage edge write. The span
	// carries materialized vs skipped edge counts (by policy/resolution
	// disposition) so a trace shows whether the tag-only ECS policy skip, an
	// unresolved digest, or an unscanned source degraded gracefully without
	// fabricating an edge.
	SpanReducerAWSCloudImageMaterialization = "reducer.aws_cloud_image_materialization"
	// SpanReducerCloudResourceOwnershipCorrelation wraps derived cloud resource
	// ownership correlation (#12462): fact load, bounded workflow-image and
	// graph evidence reads, deterministic tiered ECR/Lambda correlation,
	// unconditional retract, and DERIVED_OWNED_BY edge projection.
	SpanReducerCloudResourceOwnershipCorrelation = "reducer.cloud_resource_ownership_correlation"
	// SpanReducerTerraformStateCloudMaterialization wraps the Terraform state
	// to CloudResource APPLIED_AS edge projection (#12219): fact load,
	// active-state migration-180 ARN lookup, exact-only arbitration, retract,
	// and MATCH-MATCH-MERGE edge write.
	SpanReducerTerraformStateCloudMaterialization = "reducer.terraform_state_cloud_materialization"
	// SpanReducerDNSRecordMaterialization wraps the multi-cloud DNS record
	// materialization (#12224): typed AWS/GCP/Azure DNS fact decode, active
	// sibling CloudResource join, Postgres read-model write, and :DNSRecord /
	// IN_ZONE / exact ROUTES_TO graph projection with generation-scoped retract.
	SpanReducerDNSRecordMaterialization = "reducer.dns_record_materialization"
	// SpanReducerCloudflareResourceMaterialization wraps Cloudflare resource
	// materialization (#12303): typed Cloudflare fact decode, active-generation
	// cross-cloud origin correlation, origin-bypass posture evaluation, and
	// :CloudResource / FRONTED_BY / ROUTES_TO graph projection.
	SpanReducerCloudflareResourceMaterialization = "reducer.cloudflare_resource_materialization"
	// SpanReducerCloudSecurityFindingMaterialization wraps cloud security
	// finding materialization (#12405): typed cloud_security_finding decode,
	// cross-source coalescing, verified :CloudResource AFFECTS correlation, and
	// per-source-service lifecycle retraction.
	SpanReducerCloudSecurityFindingMaterialization = "reducer.cloud_security_finding_materialization"
	// SpanReducerGCPRelationshipMaterialization wraps the GCP relationship edge
	// projection (issue #2348): fact load, in-memory join-index build keyed by
	// full resource name, support_state-aware target resolution, and the batched
	// MATCH-MATCH-MERGE GCP_<TYPE> edge write. The span carries materialized vs
	// skipped edge counts so a trace shows whether GCP relationship targets
	// degraded gracefully.
	SpanReducerGCPRelationshipMaterialization = "reducer.gcp_relationship_materialization"
	// SpanReducerObservabilityCoverageMaterialization wraps the observability
	// coverage COVERS edge projection (issue #391 PR3): fact load, classifier
	// re-run, exact-coverage edge-row extraction, and the batched
	// MATCH-MATCH-MERGE COVERS edge write. The span carries materialized vs
	// skipped edge counts so a trace shows whether derived/provenance-only
	// coverage degraded gracefully without fabricating edges.
	SpanReducerObservabilityCoverageMaterialization = "reducer.observability_coverage_materialization"
	// SpanReducerIAMCanAssumeMaterialization wraps the IAM CAN_ASSUME trust-graph
	// edge projection (issue #1134 PR2): fact load, in-memory role/user join-index
	// build, assume-principal resolution, retract, and the batched
	// MATCH-MATCH-MERGE CAN_ASSUME edge write. The span carries materialized vs
	// skipped edge counts so a trace shows whether external/service/wildcard/
	// unscanned principals degraded gracefully without fabricating edges.
	SpanReducerIAMCanAssumeMaterialization = "reducer.iam_can_assume_materialization"
	// SpanReducerKubernetesCorrelationMaterialization wraps the live-workload
	// RUNS_IMAGE edge projection (issue #388 PR3): fact load, classifier re-run plus
	// digest->uid source resolution, exact-image edge-row extraction, and the batched
	// MATCH-MATCH-MERGE RUNS_IMAGE edge write grouped by source-node label. The span
	// carries materialized vs skipped edge counts so a trace shows whether
	// provenance-only or digest-unresolvable correlation degraded gracefully without
	// fabricating or dangling edges.
	SpanReducerKubernetesCorrelationMaterialization = "reducer.kubernetes_correlation_materialization"
	// SpanReducerKubernetesTopologyMaterialization wraps the live Kubernetes
	// topology projection (#12231): fact load, node and edge row build, the
	// batched node and MATCH-MATCH-MERGE edge writes, and the scoped stale
	// retracts. It carries node, edge, and skipped-reference counts.
	SpanReducerKubernetesTopologyMaterialization = "reducer.kubernetes_topology_materialization"
	// SpanReducerCrossplaneSatisfiedByMaterialization wraps the Crossplane
	// Claim -> XRD SATISFIED_BY edge projection (issue #5347): own-scope
	// content-entity fact load, cross-scope active CrossplaneXRD fact load,
	// (group, kind) resolution against exactly one XRD, retract, and the
	// batched MATCH-MATCH-MERGE SATISFIED_BY edge write. The span carries
	// materialized vs ambiguous-skipped edge counts so a trace shows whether
	// a 2+ XRD match degraded gracefully without fabricating a representative
	// edge.
	SpanReducerCrossplaneSatisfiedByMaterialization = "reducer.crossplane_satisfied_by_materialization"
	// SpanReducerS3LogsToMaterialization wraps the S3 LOGS_TO server-access-log
	// edge projection (issue #1144 PR2): fact load, in-memory S3 bucket-name
	// join-index build, source/target bucket resolution, retract, and the batched
	// MATCH-MATCH-MERGE LOGS_TO edge write. The span carries materialized vs
	// skipped edge counts so a trace shows whether cross-account or unscanned log
	// targets degraded gracefully without fabricating edges.
	SpanReducerS3LogsToMaterialization = "reducer.s3_logs_to_materialization"
	// SpanReducerRDSPostureMaterialization wraps the RDS posture node-property
	// projection (issue #1233): fact load, the cloud_resource_uid canonical-nodes
	// readiness gate, source RDS CloudResource resolution, scoped property retract,
	// and the batched MATCH+SET posture write. It lets traces distinguish
	// source-unresolved posture facts from graph backend latency without adding
	// high-cardinality metric labels.
	SpanReducerRDSPostureMaterialization = "reducer.rds_posture_materialization"
	// SpanReducerEC2InstanceIdentityMaterialization wraps the EC2 instance
	// identity node-property projection (issue #5448): fact load, the
	// cloud_resource_uid canonical-nodes readiness gate on the EC2 instance
	// node phase (published by DomainEC2InstanceNodeMaterialization, a
	// DISTINCT entity key from the generic aws_resource node phase RDS
	// posture gates on), scoped property retract, and the batched MATCH+SET
	// ami_id write. The span makes it visible in a trace that this domain only
	// ever augments an already-materialized node and never creates one.
	SpanReducerEC2InstanceIdentityMaterialization = "reducer.ec2_instance_identity_materialization"
	// SpanReducerEC2UsesProfileMaterialization wraps the EC2 USES_PROFILE
	// instance-profile edge projection (issue #1146 PR-B): fact load, the dual-key
	// canonical-nodes readiness gate (the EC2 instance node phase plus the IAM
	// instance-profile node phase, published under different entity keys), in-memory
	// instance-profile ARN join-index build, source/target resolution, retract, and
	// the batched MATCH-MATCH-MERGE USES_PROFILE edge write. The span carries
	// materialized vs skipped edge counts so a trace shows whether cross-account or
	// unscanned profiles degraded gracefully without fabricating edges.
	SpanReducerEC2UsesProfileMaterialization = "reducer.ec2_uses_profile_materialization"
	// SpanReducerIAMInstanceProfileRoleMaterialization wraps the IAM
	// instance-profile HAS_ROLE edge projection (issue #1299): fact load, the
	// cloud_resource_uid canonical-nodes readiness gate, in-memory role ARN
	// join-index build, profile->role resolution, retract, and the batched
	// MATCH-MATCH-MERGE HAS_ROLE edge write. The span carries materialized vs
	// skipped edge counts so a trace shows whether cross-account or unscanned roles
	// degraded gracefully without fabricating edges.
	SpanReducerIAMInstanceProfileRoleMaterialization = "reducer.iam_instance_profile_role_materialization"
	// SpanReducerEC2InternetExposureMaterialization wraps EC2 internet-exposure
	// node-property projection (issue #1301): fact load, EC2 canonical-node
	// readiness, ENI/security-group/rule joins, conservative exposed/not_exposed/
	// unknown derivation, scoped retract, and the batched MATCH-only CloudResource
	// property write. The span makes missing reachability evidence visible without
	// treating absent evidence as safe.
	SpanReducerEC2InternetExposureMaterialization = "reducer.ec2_internet_exposure_materialization"
	// SpanReducerEC2BlockDeviceKMSPostureMaterialization wraps EC2 block-device
	// KMS posture node-property projection (issue #1304): fact load, the dual-key
	// canonical-nodes readiness gate (EC2 instance nodes plus EBS/KMS CloudResource
	// nodes), in-memory volume/KMS join-index build, conservative encrypted/
	// not_encrypted/mixed/unknown derivation, scoped retract, and the batched
	// MATCH-only EC2 CloudResource property write. The span makes missing volume
	// facts, missing KMS key facts, AWS-managed/default keys, and detached volumes
	// visible without treating absent evidence as safe.
	SpanReducerEC2BlockDeviceKMSPostureMaterialization = "reducer.ec2_block_device_kms_posture_materialization"
	// SpanReducerS3InternetExposureMaterialization wraps S3 internet-exposure
	// node-property projection (issue #1232): fact load, in-memory S3 bucket-name
	// source resolution, conservative exposed/not_exposed/unknown derivation,
	// scoped retract, and the batched MATCH-only CloudResource property write. The
	// span makes unknown/partial posture visible without treating absent evidence
	// as safe.
	SpanReducerS3InternetExposureMaterialization = "reducer.s3_internet_exposure_materialization"
	// SpanReducerSecurityGroupReachabilityMaterialization wraps the security-group
	// network-reachability edge projection (issue #1135 PR2b, Option D): fact load,
	// the triple canonical-nodes readiness gate, in-memory join-index build, SG
	// anchor + endpoint resolution, port-precise rule-node extraction, and the
	// batched MERGE of :SecurityGroupRule nodes plus the ALLOWS_INGRESS/EGRESS and
	// TO edges. The span carries materialized rule/edge counts and the skipped
	// tally so a trace shows whether rules degraded gracefully (unscanned SG or
	// endpoint) without fabricating or dangling edges.
	SpanReducerSecurityGroupReachabilityMaterialization = "reducer.security_group_reachability_materialization"
	// SpanReducerIAMEscalationMaterialization wraps the IAM privilege-escalation
	// CAN_ESCALATE_TO edge projection (issue #1134 PR3): fact load, the
	// cloud_resource_uid canonical-nodes readiness gate, in-memory ARN join-index
	// build, per-principal primitive evaluation against the curated escalation
	// catalog, conservative single-target resolution, and the batched MERGE of
	// CAN_ESCALATE_TO edges. The span carries materialized edge counts and the
	// skipped/deferred tally so a trace shows why escalation edges degraded
	// gracefully (wildcard/many target, Deny, condition, unscanned) without
	// fabricating or dangling edges.
	SpanReducerIAMEscalationMaterialization = "reducer.iam_escalation_materialization"
	// SpanReducerIAMCanPerformMaterialization wraps the IAM CAN_PERFORM
	// effective-permission edge projection (issue #1134 PR4a/PR4b reducer): fact load, the
	// cloud_resource_uid canonical-nodes readiness gate, in-memory ARN join-index
	// build, per-principal evaluation of the closed sensitive-action catalog against
	// the principal's trusted-Allow identity statements and exact resource-policy
	// grantees, conservative exact/single-glob single-target resolution requiring
	// the catalog-expected resource type, and the batched static-token MERGE of
	// CAN_PERFORM edges. The span carries materialized edge counts and the skipped
	// tally so a trace shows why CAN_PERFORM edges degraded gracefully
	// (uncatalogued, wildcard/many target, public or unscanned principal, Deny,
	// condition, NotAction/NotResource, self-loop) without fabricating or dangling
	// edges.
	SpanReducerIAMCanPerformMaterialization = "reducer.iam_can_perform_materialization"
	// SpanReducerValueFlowRefreshGate bounds one producer's affected-repo
	// gate read (issue #6785), carrying the producer domain, the outcome,
	// and the affected repo count.
	SpanReducerValueFlowRefreshGate = "reducer.value_flow_refresh_gate"
	// SpanReducerSecretsIAMGraphProjection wraps the secrets/IAM graph projection
	// (exact read-model rows into SecretsIAM* nodes and SECRETS_IAM_* edges).
	SpanReducerSecretsIAMGraphProjection = "reducer.secrets_iam_graph_projection"
	// SpanReducerSecretsIAMTrustChain wraps one secrets/IAM trust-chain
	// reducer intent. It carries the seed and loaded fact counts plus the
	// expansion pass count, and one duration event per phase (load, build,
	// write, follow-up), so a generation that burns its handler bound shows
	// which phase consumed it (#12614).
	SpanReducerSecretsIAMTrustChain = "reducer.secrets_iam_trust_chain"
	SpanCanonicalWrite              = "canonical.write"
	SpanCanonicalProjection         = "canonical.projection"
	SpanCanonicalRetract            = "canonical.retract"

	SpanEvidenceDiscovery                 = "ingestion.evidence_discovery"
	SpanIaCReachabilityMaterialization    = "iac_reachability.materialize"
	SpanSQLRelationshipMaterialization    = "reducer.sql_relationship_materialization"
	SpanInheritanceMaterialization        = "reducer.inheritance_materialization"
	SpanCrossRepoResolution               = "reducer.cross_repo_resolution"
	SpanCodeImportRepoEdge                = "reducer.code_import_repo_edge"
	SpanSharedAcceptanceLookup            = "shared_acceptance.lookup"
	SpanSharedAcceptanceUpsert            = "shared_acceptance.upsert"
	SpanQueryRelationshipEvidence         = "query.relationship_evidence"
	SpanQueryEvidenceCitationPacket       = "query.evidence_citation_packet"
	SpanQueryDocumentationFindings        = "query.documentation_findings"
	SpanQueryDocumentationFacts           = "query.documentation_facts"
	SpanQueryDocumentationEvidencePacket  = "query.documentation_evidence_packet"
	SpanQueryDocumentationPacketFreshness = "query.documentation_packet_freshness"
	// SpanQuerySemanticEvidence wraps opt-in semantic documentation observation
	// and code-hint fact reads. It is separate from deterministic documentation,
	// code, and graph-truth routes so API/MCP callers can distinguish semantic
	// provenance from canonical truth in traces.
	SpanQuerySemanticEvidence = "query.semantic_evidence"
	// SpanQuerySemanticSearch wraps bounded curated search-document retrieval
	// exposed through the HTTP API and MCP transport.
	SpanQuerySemanticSearch = "query.semantic_search"
	// SpanQuerySemanticSearchPersistedIndex times the persisted BM25 lookup,
	// including row iteration and document decoding.
	SpanQuerySemanticSearchPersistedIndex = "query.semantic_search.persisted_index"
	// SpanQuerySemanticSearchVectorReady times the optional freshness probe.
	SpanQuerySemanticSearchVectorReady = "query.semantic_search.vector_ready"
	// SpanQueryDocumentationAggregate wraps cheap-summary count and inventory
	// aggregates over reducer-owned documentation findings. Replaces the
	// page-and-iterate caller pattern for ecosystem-level questions like
	// "how many findings per status?".
	SpanQueryDocumentationAggregate   = "query.documentation_aggregate"
	SpanQueryDeadIaC                  = "query.dead_iac"
	SpanQueryIaCUnmanagedResources    = "query.iac_unmanaged_resources"
	SpanQueryIaCManagementStatus      = "query.iac_management_status"
	SpanQueryIaCManagementExplanation = "query.iac_management_explanation"
	SpanQueryIaCTerraformImportPlan   = "query.iac_terraform_import_plan"
	SpanQueryAWSRuntimeDriftFindings  = "query.aws_runtime_drift_findings"
	// SpanQueryTerraformConfigStateDriftFindings wraps the bounded active
	// Terraform config-vs-state drift finding read
	// (POST /api/v0/terraform/config-state-drift/findings, issue #5442). The
	// span carries only stable route and capability attributes; state-snapshot
	// scope, resource address, and evidence identifiers remain in the
	// authorized response and out of telemetry.
	SpanQueryTerraformConfigStateDriftFindings = "query.terraform_config_state_drift_findings"
	// SpanQueryReplatformingSelectors wraps the bounded active AWS collector
	// scope inventory read (GET /api/v0/replatforming/selectors). The span carries
	// only stable route and capability attributes; account, region, service, and
	// scope identifiers remain in the authorized response and out of telemetry.
	SpanQueryReplatformingSelectors = "query.replatforming_selectors"
	// SpanQueryReplatformingRollups wraps the bounded replatforming drift and
	// readiness rollup read (POST /api/v0/replatforming/rollups). It aggregates
	// active AWS runtime drift and IaC findings by account, environment, and
	// service over the provider-neutral source-state taxonomy. The span carries
	// only the stable http.route and eshu.capability attributes; per-resource
	// identities stay out of span and metric labels.
	SpanQueryReplatformingRollups = "query.replatforming_rollups"
	// SpanQueryReplatformingPosture wraps the aggregated IaC coverage and
	// migration-readiness read (GET /api/v0/replatforming/posture). Besides
	// route and capability it carries only replatforming.target_cloud, the
	// bounded group count, and the truncation flag; account and resource
	// identities stay in the authorized response.
	SpanQueryReplatformingPosture = "query.replatforming_posture"
	// SpanQueryReplatformingRogueResources wraps the bounded unmanaged
	// CloudResource page (GET /api/v0/replatforming/rogue-resources). Besides
	// route and capability it carries only target_cloud, the matching total,
	// and the truncation flag.
	SpanQueryReplatformingRogueResources = "query.replatforming_rogue_resources"
	// SpanQueryReplatformingPlan wraps the service-scoped replatforming plan
	// composition (POST /api/v0/replatforming/plans). It composes a
	// provider-neutral ReplatformingPlan over reducer-owned IaC management and
	// runtime-drift evidence and carries the stable http.route and
	// eshu.capability attributes so the plan compose read is distinguishable from
	// the underlying unmanaged-resource and import-plan reads.
	SpanQueryReplatformingPlan = "query.replatforming_plan"
	// SpanQueryReplatformingOwnership wraps the bounded unmanaged-resource
	// ownership packet read (POST /api/v0/replatforming/ownership-packets). It
	// composes owner, repository, module, service, and environment candidates for
	// active AWS drift findings from reducer-owned fields. The span carries only
	// the stable http.route and eshu.capability attributes; per-resource
	// identities and candidate values stay out of span and metric labels.
	SpanQueryReplatformingOwnership = "query.replatforming_ownership"
	// SpanQueryIaCResources wraps the bounded Terraform/IaC resource list read
	// over the authoritative graph (GET /api/v0/iac/resources). It carries the
	// stable http.route and eshu.capability attributes so the IaC inventory
	// browse read is distinguishable from dead-IaC and management reads.
	SpanQueryIaCResources        = "query.iac_resources"
	SpanQueryInfraResourceSearch = "query.infra_resource_search"
	// SpanQueryInfraRelationships wraps the bounded per-entity relationship read
	// over the authoritative graph (POST /api/v0/infra/relationships, the MCP
	// analyze_infra_relationships tool). It carries the stable http.route and
	// eshu.capability attributes plus the resolved relationship_filter so an
	// operator can confirm whether a relationship_type argument narrowed the read.
	SpanQueryInfraRelationships = "query.infra_relationships"
	// SpanQueryInfraResourceAggregate wraps cheap-summary count and inventory
	// aggregates over the authoritative infrastructure graph. Replaces the
	// page-and-iterate caller pattern for ecosystem-level questions like
	// "how many resources per provider?".
	SpanQueryInfraResourceAggregate = "query.infra_resource_aggregate"
	// SpanQueryEcosystemDependencyGraph wraps the bounded single-call
	// ecosystem dependency graph read (GET
	// /api/v0/ecosystem/dependency-graph). It carries only the stable
	// http.route and eshu.capability attributes; repository identities and
	// match patterns stay out of span and metric labels.
	SpanQueryEcosystemDependencyGraph = "query.ecosystem_dependency_graph"
	// SpanQueryContainerImageList wraps the bounded container-image (OCI) list
	// read over the authoritative (:ContainerImage) graph that backs the
	// console Images browse surface.
	SpanQueryContainerImageList = "query.container_image_list"
	// SpanQueryContainerImageTagHistory wraps the bounded, ordered read of one
	// image_ref's captured ContainerImageTagObservation history (issue #5459):
	// what digest a tag was first observed as, and the order its digests
	// changed.
	SpanQueryContainerImageTagHistory = "query.container_image_tag_history"
	// SpanQueryCloudResourceList wraps the bounded keyset-paged list of cloud
	// provider resources (CloudResource nodes) served by GET
	// /api/v0/cloud/resources. Distinct from the aggregate span so operators can
	// separate per-row inventory browsing from rollup counts.
	SpanQueryCloudResourceList = "query.cloud_resource_list"
	// SpanQuerySSMHostInventoryReadback wraps the bounded, paged readback of
	// admitted SSM host inventory observations with their read-time capture
	// status served by GET /api/v0/cloud/ssm-host-inventory. The span carries
	// only the stable http.route and eshu.capability attributes; host
	// identities, capture times, and application row contents stay out of span
	// and metric labels.
	SpanQuerySSMHostInventoryReadback = "query.ssm_host_inventory_readback"
	SpanQuerySSMHostInventorySummary  = "query.ssm_host_inventory_summary"
	// SpanQueryCloudDNSRecords wraps the bounded, keyset-paged active-generation
	// multi-cloud DNS record readback served by GET /api/v0/cloud/dns-records
	// and list_dns_records (#12224).
	SpanQueryCloudDNSRecords = "query.cloud_dns_records"
	// SpanQueryCloudInventoryReadback wraps the bounded, paginated readback of
	// canonical multi-cloud resource identities (reducer_cloud_resource_identity
	// rows) served by GET /api/v0/cloud/inventory. It is distinct from the
	// graph-backed cloud_resource_list span because this read resolves
	// reducer-owned canonical identity facts from Postgres rather than the
	// CloudResource graph projection. The span carries only the stable http.route
	// and eshu.capability attributes; cloud_resource_uid, raw identities,
	// account/project/subscription scopes, and provider locators stay out of span
	// and metric labels.
	SpanQueryCloudInventoryReadback = "query.cloud_inventory_readback"
	// SpanQueryCloudRuntimeDriftFindings wraps the bounded, paginated readback of
	// provider-neutral runtime drift findings (reducer_multi_cloud_runtime_drift_finding
	// rows) served by POST /api/v0/cloud/runtime-drift/findings. It is distinct
	// from the AWS-specific aws_runtime_drift_findings span because this read
	// resolves the provider-neutral drift fact keyed on canonical
	// cloud_resource_uid so AWS, GCP, and Azure findings share one surface. The
	// span carries only the stable http.route and eshu.capability attributes;
	// cloud_resource_uid, raw identities, scope ids, and provider locators stay
	// out of span and metric labels.
	SpanQueryCloudRuntimeDriftFindings        = "query.cloud_runtime_drift_findings"
	SpanQueryCodeStructuralInventory          = "query.code_structural_inventory"
	SpanQueryCodeDivergence                   = "query.code_divergence_findings"
	SpanQueryCodeTopicInvestigation           = "query.code_topic_investigation"
	SpanQueryDeadCodeInvestigation            = "query.dead_code_investigation"
	SpanQueryChangeSurfaceInvestigation       = "query.change_surface_investigation"
	SpanQueryEntityMap                        = "query.entity_map"
	SpanQueryResourceInvestigation            = "query.resource_investigation"
	SpanQueryPackageRegistryPackages          = "query.package_registry_packages"
	SpanQueryPackageRegistryVersions          = "query.package_registry_versions"
	SpanQueryPackageRegistryDependencies      = "query.package_registry_dependencies"
	SpanQueryDependencies                     = "query.dependencies"
	SpanQueryManifestDependencies             = "query.manifest_dependencies"
	SpanQueryCodeownersOwnership              = "query.codeowners_ownership"
	SpanQueryOwnershipResolve                 = "query.ownership_resolve"
	SpanQueryRuntimeDeclarations              = "query.runtime_declarations"
	SpanQueryTerraformProviders               = "query.terraform.providers"
	SpanQueryTerraformModules                 = "query.terraform.modules"
	SpanQueryDeploymentConfig                 = "query.deployment_config"
	SpanQueryRepositoryDeployedInfrastructure = "query.repository_deployed_infrastructure"
	SpanQueryRepositoryWorkingContext         = "query.repository_working_context"
	SpanQueryToxicCombinations                = "query.toxic_combinations"
	SpanQuerySecurityFindings                 = "query.security_findings"
	SpanQuerySecurityFindingsSummary          = "query.security_findings_summary"
	SpanQuerySecurityFindingsCoverage         = "query.security_findings_coverage"
	SpanQuerySecurityCVECorrelation           = "query.security_cve_correlation"
	SpanQuerySecurityPosture                  = "query.security_posture"
	SpanQuerySecurityRemediationTopActions    = "query.security_remediation_top_actions"
	SpanQuerySecurityRemediationResources     = "query.security_remediation_resources"
	SpanQuerySecurityGroups                   = "query.security_groups"
	SpanQuerySecurityEdgeCloudflare           = "query.security_edge_cloudflare"
	SpanQuerySecurityComputePostureList       = "query.security_compute_posture_list"
	SpanQuerySecurityComputePostureSummary    = "query.security_compute_posture_summary"
	SpanQuerySecurityRemediationProgress      = "query.security_remediation_progress"
	SpanQuerySecurityTrustedAdvisorChecks     = "query.security_trusted_advisor_checks"
	SpanQuerySecurityTrustedAdvisorSummary    = "query.security_trusted_advisor_summary"
	SpanQuerySecurityTrustedAdvisorResources  = "query.security_trusted_advisor_resources"
	SpanQueryHostBlastRadius                  = "query.host_blast_radius"
	SpanTerraformStateClaimProcess            = "tfstate.collector.claim.process"
	SpanTerraformStateDiscoveryResolve        = "tfstate.discovery.resolve"
	SpanTerraformStateSourceOpen              = "tfstate.source.open"
	SpanTerraformStateParserStream            = "tfstate.parser.stream"
	SpanTerraformStateFactEmitBatch           = "tfstate.fact.emit_batch"
	SpanTerraformStateCoordinatorDone         = "tfstate.coordinator.complete"
	SpanWebhookHandle                         = "webhook.handle"
	SpanWebhookStore                          = "webhook.store"
	SpanOCIRegistryScan                       = "oci_registry.scan"
	SpanOCIRegistryAPICall                    = "oci_registry.api_call"
	SpanKubernetesLiveSnapshot                = "kubernetes_live.snapshot"
	SpanKubernetesLiveAPICall                 = "kubernetes_live.api_call"
	SpanVaultLiveSnapshot                     = "vault_live.snapshot"
	SpanPackageRegistryObserve                = "package_registry.observe"
	SpanPackageRegistryFetch                  = "package_registry.fetch"
	SpanAWSCollectorClaimProcess              = "aws.collector.claim.process"
	SpanAWSCredentialsAssumeRole              = "aws.credentials.assume_role"
	SpanAWSServiceScan                        = "aws.service.scan"
	SpanAWSServicePaginationPage              = "aws.service.pagination.page"
	// SpanReducerValueFlowInputsFence wraps the #6923 value-flow refresh
	// singleton's input-liveness fence read: one statement checking whether
	// every active-generation writer of the cloud-sink chain
	// (code_function_summary, code_call_materialization,
	// workload_materialization, workload_cloud_relationship_materialization,
	// iam_can_perform_materialization, aws_resource_materialization) and the
	// runs_in/invokes_cloud_action shared-projection intents have drained,
	// run before the fixpoint solve so a refusal costs one index probe and no
	// graph read. The span carries the fence outcome so a trace shows
	// whether the singleton deferred, was abandoned past the bound,
	// proceeded straight to the solve, or hit a fence read error.
	SpanReducerValueFlowInputsFence = "reducer.value_flow_inputs_fence"

	// SpanQueryResourceToCodeTraversal wraps the trace-resource-to-code
	// graph traversal stage (#7931 option C, observability only): the
	// resolved-anchor traversal build plus the bounded graph run, through
	// Go-side page shaping. It carries the closed stage-timing attribute
	// set (start label, max depth, limit, scoped, rows expanded vs rows
	// returned, max depth reached, traversal milliseconds) so an operator
	// can tell a slow traversal from slow shaping without changing the
	// traversal statement or the response.
	SpanQueryResourceToCodeTraversal = "query.resource_to_code.traversal"

	// SpanQueryReadCache wraps one query read-cache middleware lookup and
	// optional singleflight backend fetch (#12490). Attributes carry only
	// bounded route family and outcome tokens, never credentials, tenants,
	// or cache keys.
	SpanQueryReadCache = "query.read_cache"

	// Dependency service spans — track external call performance.
	SpanPostgresExec  = "postgres.exec"
	SpanPostgresQuery = "postgres.query"
	SpanNeo4jExecute  = "neo4j.execute"
)

// Log keys define the structured logging contract for terminal failures and
// retryable failure classification.
const (
	LogKeyScopeID      = "scope_id"
	LogKeyScopeKind    = "scope_kind"
	LogKeySourceSystem = "source_system"
	LogKeyGenerationID = "generation_id"
	// LogKeyFairnessKey carries the raw fairness key on spans and logs.
	// MetricDimensionFairnessKey names the only metric label allowed to
	// carry key values (the bounded top-N depth gauge).
	LogKeyFairnessKey            = "fairness_key"
	LogKeyRefusedGenerationID    = "refused_generation_id"
	LogKeyHealedGenerationID     = "healed_generation_id"
	LogKeyOutcome                = "outcome"
	LogKeyCollectorKind          = "collector_kind"
	LogKeyDomain                 = "domain"
	LogKeyPartitionKey           = "partition_key"
	LogKeyRequestID              = "request_id"
	LogKeyFailureClass           = "failure_class"
	LogKeyRefreshSkipped         = "refresh_skipped"
	LogKeyPipelinePhase          = "pipeline_phase"
	LogKeyAcceptanceScopeID      = "acceptance.scope_id"
	LogKeyAcceptanceUnitID       = "acceptance.unit_id"
	LogKeyAcceptanceSourceRunID  = "acceptance.source_run_id"
	LogKeyAcceptanceGenerationID = "acceptance.generation_id"
	LogKeyAcceptanceStaleCount   = "acceptance.stale_count"
	// LogKeyResourceFingerprint carries a deterministic hash of a raw cloud
	// or infrastructure resource identifier. Use it when an operator needs to
	// correlate logs without exposing ARNs, state addresses, or secret-shaped
	// resource names.
	LogKeyResourceFingerprint = "resource.fingerprint"
	// LogKeyResourceIdentityKind tells operators which identity shape produced
	// LogKeyResourceFingerprint. Closed values are emitted by
	// SafeResourceLogIdentity.
	LogKeyResourceIdentityKind = "resource.identity_kind"
	// LogKeyResourceType is a bounded resource family derived from a safe
	// prefix such as an AWS ARN resource prefix or Terraform resource type.
	LogKeyResourceType = "resource.type"

	// LogKeyDriftPriorConfigDepth is the effective prior-config-walk depth
	// bound applied when scanning prior repo-snapshot generations for
	// removed_from_config evidence. Emitted by the drift evidence loader so
	// operators can confirm the ESHU_DRIFT_PRIOR_CONFIG_DEPTH knob took effect.
	LogKeyDriftPriorConfigDepth = "depth"
	// LogKeyDriftPriorConfigAddresses is the count of unique resource addresses
	// found across all prior-config-snapshot generations within the depth window.
	// A lower-than-expected count here is the first signal that the window is
	// too narrow to catch a removal.
	LogKeyDriftPriorConfigAddresses = "prior_config_addresses"
	// LogKeyDriftStateOnlyAddresses is the count of addresses present in state
	// but absent from the current config snapshot. Includes both
	// removed_from_config candidates (promoted) and plain added_in_state
	// addresses (outside the depth window).
	LogKeyDriftStateOnlyAddresses = "state_only_addresses"
	// LogKeyDriftAddressesPromoted is the count of state-only addresses that
	// were found in the prior-config set and promoted to
	// PreviouslyDeclaredInConfig=true, enabling the classifier to emit
	// removed_from_config. The wire key intentionally matches the classifier
	// kind label so log lines and metric labels share the same terminology.
	LogKeyDriftAddressesPromoted = "addresses_promoted_to_removed_from_config"
	// LogKeyDriftMultiElementPrefix is the dot-path prefix at which a
	// multi-element repeated nested block was truncated to its first element by
	// either the state-loader flatten step
	// (storage/postgres/tfstate_drift_evidence_state_row.go) or the parser's
	// seenBlockTypes guard (parser/hcl/terraform_resource_attributes.go).
	// Operators read this to identify which allowlist entry would silently lose
	// drift signal once a multi-element entry lands. High-cardinality identifier;
	// stays in log attrs, never a metric label.
	LogKeyDriftMultiElementPrefix = "multi_element.prefix"
	// LogKeyDriftMultiElementCount is the number of elements present in a
	// truncated repeated block on the state-flatten side. Always >= 2 by
	// construction; singleton repeated blocks do not truncate. A higher value
	// means more drift signal was discarded by the first-wins policy. Only the
	// state-flatten emission carries this attr — the parser walker sees
	// duplicates one-at-a-time during recursion and cannot precount cheaply.
	LogKeyDriftMultiElementCount = "multi_element.count"
	// LogKeyDriftMultiElementSource identifies which truncation site emitted the
	// log. Closed enum: "parser_walk" (HCL walkBlockAttributes seenBlockTypes
	// guard) or "state_flatten" (Postgres flattenStateAttributes first-element
	// recursion). The two sources have different attr shapes (state side has
	// count, parser side does not); the source field disambiguates them.
	LogKeyDriftMultiElementSource = "multi_element.source"
	// LogKeyDriftCompositeResourceType is the Terraform resource type carried
	// alongside eshu_dp_drift_schema_unknown_composite_total log lines so an
	// operator reading either signal sees the same dimension key. Duplicates
	// the metric label's resource_type by intent — log lines must carry
	// enough context for a triage operator to pivot without re-reading the
	// counter export.
	LogKeyDriftCompositeResourceType = "resource_type"
	// LogKeyDriftCompositeAttributeKey is the high-cardinality attribute key
	// the streaming nested walker dropped. Stays in log attrs (never metric
	// labels) because attribute keys are unbounded across provider versions;
	// operators investigating a counter spike read this key to learn which
	// nested block disagrees with the bundle.
	LogKeyDriftCompositeAttributeKey = "attribute_key"
	// LogKeyDriftCompositePath is the source-prefixed walker path
	// (resources.*.attributes.<key>) where the composite-capture skip
	// happened. Anchors the log line to the parser surface that emitted it
	// so a future second emitter (e.g., reducer-side composite reasoning)
	// can carry the same key with a different prefix.
	LogKeyDriftCompositePath = "path"
	// LogKeyDriftCompositeError carries the walker's diagnostic error string
	// (errCompositeSchemaUnknown for "bundle behind reality" or a
	// walker-internal parse error for "state shape disagreed with schema").
	// Closed enum at the parser boundary; future emitters may add new
	// classes.
	LogKeyDriftCompositeError = "error"
	// LogKeyDriftCompositeReason is the closed-enum reason emitted on the
	// same log line as the eshu_dp_drift_schema_unknown_composite_total
	// counter's `reason` label so operators reading either signal see the
	// same value. The closed-enum values live in
	// terraformstate.CompositeCaptureSkipReason*.
	LogKeyDriftCompositeReason = "reason"
	// LogKeyLeaseTTLSeconds is a runner's configured partition-lease TTL,
	// in seconds. It is always the emitter's local configured value, never
	// another holder's remaining lease time. Sweep/cleanup cycle logs emit
	// it on completion (the TTL claimed at cycle start — there is no
	// renewal, so a slow cycle's `duration_seconds` can exceed it even on
	// success; compare the two fields before inferring ownership lasted
	// through completion) and on failure (the
	// TTL that would have guarded the cycle — the claim itself may have
	// errored before any lease was held — so operators pair a failure log
	// with its error before inferring anything about expiry, #7047). The
	// repo-dependency contention log emits the local claim TTL while
	// another owner holds the partition, and the lease-release-failure
	// warning emits the TTL after which the lease expires server-side
	// if the failed release left it held (#6747).
	LogKeyLeaseTTLSeconds = "lease_ttl_seconds"
)

// Bootstrap captures the minimum OpenTelemetry-first runtime settings needed
// by the Go data-plane bootstrap substrate.
type Bootstrap struct {
	ServiceName      string
	ServiceNamespace string
	MeterName        string
	TracerName       string
	LoggerName       string
}

// NewBootstrap constructs the stable telemetry bootstrap configuration for a
// service name.
func NewBootstrap(serviceName string) (Bootstrap, error) {
	serviceName = strings.TrimSpace(serviceName)
	if serviceName == "" {
		return Bootstrap{}, errors.New("service name is required")
	}

	return Bootstrap{
		ServiceName:      serviceName,
		ServiceNamespace: DefaultServiceNamespace,
		MeterName:        DefaultSignalName,
		TracerName:       DefaultSignalName,
		LoggerName:       DefaultSignalName,
	}, nil
}

// Validate checks that the bootstrap contract is fully populated.
func (b Bootstrap) Validate() error {
	if strings.TrimSpace(b.ServiceName) == "" {
		return errors.New("service name is required")
	}
	if strings.TrimSpace(b.ServiceNamespace) == "" {
		return errors.New("service namespace is required")
	}
	if strings.TrimSpace(b.MeterName) == "" {
		return errors.New("meter name is required")
	}
	if strings.TrimSpace(b.TracerName) == "" {
		return errors.New("tracer name is required")
	}
	if strings.TrimSpace(b.LoggerName) == "" {
		return errors.New("logger name is required")
	}

	return nil
}

// ResourceAttributes returns the stable resource labels for the service.
func (b Bootstrap) ResourceAttributes() map[string]string {
	return maps.Clone(map[string]string{
		"service.name":      b.ServiceName,
		"service.namespace": b.ServiceNamespace,
	})
}

// InstrumentationScopeName returns the frozen scope name for the telemetry
// package bootstrap contract.
func (b Bootstrap) InstrumentationScopeName() string {
	return InstrumentationScopeName
}

const (
	// MetricDimensionRead labels eshu_dp_status_snapshot_read_duration_seconds
	// with the status snapshot reader that ran. The value set is closed: one
	// constant per reader in postgres.StatusStore.ReadStatusSnapshotFiltered
	// (scope_counts, active_work_summary, coordinator, and so on).
	// It also labels the eshu_dp_package_manifest_dependency_read_* histograms
	// with the query text a manifest dependency read ran: plain or
	// maven_family (#9586). It labels
	// eshu_dp_crossplane_redrive_targets_enqueued_total and
	// eshu_dp_crossplane_redrive_pages_processed_total with the redrive
	// discovery leg: active or delta_base (#10094).
	MetricDimensionRead = "read"

	// MetricDimensionCaller labels eshu_dp_terraform_backend_canonical_read_duration_seconds
	// with the service that ran the read. The value set is closed: one
	// constant per production wiring site (api, workflow-coordinator,
	// reducer, ingester, bootstrap-index, projector) plus unknown for reads
	// whose caller was not threaded through (#10102). Raw caller strings
	// must never reach the wire: the tfstate sensor normalizes anything
	// outside the closed set to unknown.
	MetricDimensionCaller = "caller"

	// MetricDimensionGauge labels the eshu_dp_gauge_snapshot_* metrics with the
	// observable gauge (or gauge family) whose graph-backed values a background
	// snapshot refresher serves to /metrics scrapes (#7062). The value set is
	// closed: one constant per registered refresher source in
	// go/cmd/reducer (edges_by_source_tool, files_by_language,
	// graph_orphan_nodes).
	MetricDimensionGauge = "gauge"

	// MetricDimensionProperty labels
	// eshu_dp_graph_oversized_index_keys_skipped_total with the indexed
	// graph property whose value was too large. The value set is closed: the
	// properties the Go-owned graph schema indexes (#7058).
	MetricDimensionProperty = "property"

	// MetricDimensionTable labels the six unscoped content-search instruments
	// (eshu_dp_content_search_unscoped_total and its duration, overrun,
	// tail-cancel, step-cancel and no-progress siblings) with the table the
	// budgeted walk searched. For those six instruments the value set is
	// closed: content_files for the file route and content_entities for the
	// entity route (#7009). The key is shared: the generation-retention
	// rows-pruned counter (eshu_dp_generation_retention_rows_pruned_total)
	// also carries "table", with its own bounded retention table names, so a
	// consumer must not read the two-value set off the key alone.
	MetricDimensionTable = "table"
)
