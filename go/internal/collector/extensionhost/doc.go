// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package extensionhost runs out-of-tree collector SDK extensions through the
// same claim-aware collector intake used by first-party hosted collectors.
//
// Callers provide an already-claimed workflow item, a component manifest, and a
// host-owned runner; the package returns collected generations or classified
// failures for collector.ClaimedService. When the manifest sets
// spec.quotas.maxFactsPerGeneration, the host counts emitted facts across
// pages and fails closed with FactQuotaExceededError before exceeding the
// effective cap after Config.QuotaOverride (Quota.Resolve). It validates SDK output and
// manifest-declared payload schema references before mapping facts, rejects
// returned claim identity mismatches, and keeps workflow claim mutation,
// stale-fence handling, and commits outside the extension boundary.
//
// Two runners implement the Runner contract: ProcessRunner launches a local
// process (development and first-party use), and OCIRunner launches a
// digest-pinned OCI artifact under container isolation (no network by default,
// read-only root filesystem, non-root user, all capabilities dropped, no new
// privileges, and no Eshu datastore/graph/reducer/API/MCP/workflow handles).
// Both speak the same bounded JSON SDK contract over stdin/stdout; OCIRunner
// refuses any image reference that is not digest-pinned. Both also implement
// the optional PagedRunner contract: on collector-sdk/v1alpha3 the Source
// re-invokes the runner with each page's resume cursor until a final page
// closes the generation, then validates and commits the reassembled result
// as one. Runners without paged support keep the legacy single-call path,
// which fails a result carrying a page envelope terminal as invalid_result
// instead of committing one page as the whole generation. A paged runner
// returns the page on CallResult.Page; a page on the embedded SDK result fails
// the same way. A continuation page that returns a retryable or terminal
// verdict with no facts ends the stream with that verdict and commits nothing,
// even without a page envelope.
//
// The host is the owning decision site for the activation and emission stages
// of producer-grant admission. Config.GrantObserver receives one allow or deny
// decision per core-owned fact kind, and GrantTelemetry turns those decisions
// into the eshu_dp_component_producer_grant_decisions_total counter, a span
// event, and structured log keys without ever carrying credentials, grant
// scope, or fact payloads. Observation is additive: a denied grant still fails
// the result closed.
//
// StatusTelemetry is the production StatusRecorder (#8908). Through the
// optional ResultRecorder interface the Source reports one ResultRecord per
// claim, for every SDK state and host verdict, and StatusTelemetry turns status
// rows and results into the eshu_dp_component_extension_* instruments and one
// bounded log line, never labeling a scope, instance, or URL. Three allowlisted
// satellite stderr relays ride on that same result line for validated SDK
// results only (never host verdicts or raw satellite strings): input-limit byte
// figures on non-complete/non-unchanged claims (#9823), NVD seed figures on
// complete claims (#11387), and AWS per-service read timings plus Inspector v2
// posture read counters, dropped-record count, and truncation flag on aws
// claims (#12630, scanned streaming up to 512 KiB / 2,048 lines while raw
// stderr stays capped at 64 KiB; service names validated against the static
// host-canonical AWS service vocabulary superset of
// coordinator/aws/freshness.SupportedServiceKinds() plus ssm_host_inventory
// and trustedadvisor, chosen for forward compatibility without relaying
// arbitrary satellite strings). For host verdicts
// (ResultOriginHost), ResultRecord also carries a closed bounded FailureReason
// (HostFailureReason*) plus numeric process exit metadata (LaunchExitCode,
// LaunchStderrBytes, LaunchElapsed) logged as extension_status.failure_reason,
// extension_status.exit_code, extension_status.stderr_bytes, and
// extension_status.elapsed_seconds without leaking raw stderr or claim
// identity. Config.MaxExecutionDuration decouples the satellite's hard
// execution deadline from the short dispatch-time claim lease TTL renewed by
// ClaimedService heartbeats (#12854); aborted runs count on
// eshu_dp_extension_execution_aborts_total and distinguish execution_timeout
// (ErrExecutionTimeout) from claim_lease_lost (collector.ErrClaimLeaseLost).
// Host launch_failure errors wrap typed sentinel causes
// (ErrDispatchLeaseExpired, ErrExecutionTimeout, ErrProcessLaunch,
// ErrOCILaunch, ErrDerivedTargetResolve, ErrScopeQueryResolve,
// ErrDecodeResult, etc.) and expose a bounded FailureOperation token
// (launch_<reason>) so ClaimedService and collector readiness preserve the
// launch cause even when attempt_budget_exhausted escalates the claim to
// terminal. A retryable
// result's classified failure carries the largest status retry_after_seconds,
// clamped to MaxRetryAfterDelay, as RetryAfterDelay for ClaimedService pacing.
//
// When Config.TokenProvider is set, the host mints one GitHub App installation
// token per opted-in claim and injects it into the request config under
// HostMintedGitHubTokenKey; only the minted token crosses the extension
// boundary, never the App private key. Only a claim whose targets entry
// carries auth_mode host_minted mints (eshu-hq/eshu#10483), as does a claim
// carrying a host-resolved derived target; any other claim
// keeps the static path with the provider never consulted. A coordinator-minted
// GHSA window scope inherits its anchor's opt-in and installation when it has
// no exact entry of its own (eshu-hq/eshu#10533), resolved only via the strict
// GHSA window parser; the injected token still stamps the WINDOW scope id.
// A mint denial fails the claim terminal with a bounded auth_denied failure
// before the runner launches, while a transient mint fault stays retryable.
//
// When Config.DerivedTargetResolver is set, the host adds a derived scope's
// target to the per-claim config under HostDerivedTargetKey. A Go reachability
// scope also selects its installation through a host-and-owner key resolved from
// that target, because a static table cannot name scopes that are derived. The
// generation the claim commits carries that target's commit in SourceCommitSHA, so
// the coordinator can compare evidence with the repository's active commit. Every
// other scope's generation stays as it was. For terraform_state claims targeting
// derived state_snapshot:* scopes, Request.Claim.Scope.Kind, collectedGeneration,
// and CommitHandler.buildTarget set ScopeKind to scope.KindStateSnapshot (#12217).
//
// When Config.ClaimOutcomeRecorder is set, the Source reports one
// ClaimOutcome per claim on every exit path and, for a completed claim, the
// same outcome again from ObserveClaimedGenerationCommitted once
// ClaimedService has durably committed or resolved the generation (#9420), or
// from ObserveClaimedGenerationRefused when the committer refused it (#10037).
// The vulnerability-intelligence host uses it to write
// vulnerability_source_states; an attempt-row write error fails the claim
// retryable with FailureClassSourceStateRecord.
//
// When Config.AWSCarryForward is set (the aws collector kind only, #12471),
// resolveResult asks the awscarry.Carrier which predecessor rows the claim
// carries for services whose loader was throttled or timed out, appends them
// to the claim's own envelopes before the generation is built, and chains the
// carrier's source-verification writer ahead of any commit-policy writer in
// the same commit transaction. Carried rows pass the same live producer-grant
// check as the claim's own facts; an unreadable grant set fails the claim
// retryable under awscarry.FailureClassGrantRead. A failed source read fails
// the claim retryable under awscarry.FailureClassSourceRead; a source that
// moved before commit refuses the generation with awscarry.ErrSourceChanged.
//
// Freshness hints: both Source.collectedGeneration and CommitHandler preserve
// empty hints and explicit source hints (ETag, cursor, or revision) trimmed
// verbatim. When an extension emits the generic placeholder "snapshot"
// (case-insensitive), both paths derive the same deterministic
// "snapshot:v1:<sha256>" fingerprint over component ID, component version, and
// the sorted deduplicated fact tuples (fact kind, stable fact key, tombstone
// flag, and canonical JSON payload), omitting volatile generation IDs,
// timestamps, and fact IDs. Consecutive identical runs still skip as unchanged,
// while fact-set changes or component handoffs produce a distinct hint and
// commit.
//
// CommitRouter fronts several CommitHandler instances on one
// CommitClaimFacts listener. It shares the handler's envelope gates,
// dispatches on the result echo's claim.instance_id, and fails closed
// (400 missing, 403 unconfigured, always workflowv1.CodeInvalid) with
// no default route and no fallthrough between instances, so one
// producer's carrier can never be admitted under another instance's
// manifest, grants, or source-system binding.
//
// Host-side security-alert scope retirement (#9071): when NextClaimed claims a
// security_alert work item whose AcceptanceUnitID is a retirement unit
// (shard.IsRetirementAcceptanceUnitID), the host fulfills it directly without
// building a satellite request, minting a host token, or launching a runner.
// It returns an empty TrustedDeletion generation carrying
// shard.RetirementFreshnessHint and a zero-repository unread.Writer, logs
// "security_alert.scope_retired", and records a completed ResultOriginHost
// outcome; replaying an already-retired scope skips as unchanged in
// ClaimedService.
//
// OpenTelemetry propagation and satellite telemetry replay: runClaim wraps
// satellite execution in an extensionhost.run_claim span carrying only bounded
// collector_kind and protocol_version attributes. W3C Trace Context headers are
// propagated exclusively via TRACEPARENT and TRACESTATE environment variables
// across every SDK protocol (v1alpha1 through v1alpha4) so wire Request JSON
// remains backwards-compatible with pre-v0.5.0 strict decoders
// (DisallowUnknownFields). Both ProcessRunner and OCIRunner forward only
// allowlisted non-secret OTEL_EXPORTER_OTLP_* variables (excluding *_HEADERS
// unless explicitly set in Env); ProcessRunner also strips stale inherited
// TRACEPARENT/TRACESTATE when the call context has no active span and respects
// ScrubEnv consistently while explicit Env always wins. Paged v1alpha3
// reassembly merges Result.Telemetry across every page without dropping
// non-final pages. The shared runtime/replay Replayer replays validated eshu_dp_* counter and
// histogram deltas into core's cumulative MeterProvider under closed
// instrument/series cardinality caps, class-based label-key and URL/IP/hostname
// value filters, negative-value/bounds checks, and per-histogram bounds-match
// enforcement without ever failing a claim. Single-bucket histogram deltas
// replay the exact mean (preserving count, sum, and bucket counts); multi-bucket
// deltas approximate observations with deterministic per-bucket representative
// values and cap each delta at 4096 observations. All drops and truncations
// increment eshu_dp_extensionhost_collector_telemetry_drops_total{reason} using
// the closed reason set (invalid_snapshot, series_cap, instrument_cap,
// forbidden_label, bounds_mismatch, negative_value, count_truncated).
package extensionhost
