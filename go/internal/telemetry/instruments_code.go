// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the code domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_code_call_delta_scope.go (issue #13610). ---

// registerCodeCallDeltaScopeUnusable registers the #10023 counter of
// delta-generation repositories whose code-call file scope could not be
// built. The code_call_materialization handler records it once per such
// repository before it fails the work item closed (non-retryable, failure
// class code_call_delta_scope_unusable), so the item dead-letters on its
// first attempt instead of rewriting the repository's CALLS edges from the
// delta's rows only. The reason label is the closed codecall
// DeltaScopeUnusableReason set (missing_local_path, unnormalizable_path,
// no_changed_paths). Repository, scope, and generation ids never become
// labels; they travel on the ERROR log and the dead-letter row.
//
// The git collector emits the code_call_materialization marker on delta
// generations (#10049), so the counter counts the delta repositories the
// fence turns away.
func registerCodeCallDeltaScopeUnusable(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CodeCallDeltaScopeUnusable, err = meter.Int64Counter(
		"eshu_dp_code_call_delta_scope_unusable_total",
		metric.WithDescription("Delta-generation repositories whose code-call file scope could not be built, "+
			"by bounded reason (missing_local_path, unnormalizable_path, no_changed_paths); "+
			"each one fails its code_call_materialization work item closed to a dead letter "+
			"(failure_class code_call_delta_scope_unusable) and its CALLS edges wait for the next full generation"),
	); err != nil {
		return fmt.Errorf("register CodeCallDeltaScopeUnusable counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_code_reachability_idle.go (issue #13610). ---

// Closed kind values for eshu_dp_code_reachability_projection_cycles_total
// (#10870). Every runner cycle records exactly one kind, so the counter is
// the issue's idle-cost signal: probe_skip cycles cost one index-only probe,
// every other kind cost one full candidate query.
const (
	// CodeReachabilityCycleKindProbeSkip means the cursor probe had not
	// advanced (and no audit was due): the full candidate query did not run.
	CodeReachabilityCycleKindProbeSkip = "probe_skip"
	// CodeReachabilityCycleKindProbeTriggeredFull means a probe advance past
	// the cursor triggered the full candidate query.
	CodeReachabilityCycleKindProbeTriggeredFull = "probe_triggered_full"
	// CodeReachabilityCycleKindAuditFull means the periodic audit forced the
	// full candidate query (startup/unknown cursor, probe error, probe
	// regression, or audit interval elapsed).
	CodeReachabilityCycleKindAuditFull = "audit_full"
	// CodeReachabilityCycleKindDrainFull means the previous full query was
	// productive and the probe has not advanced: the backlog may hold more
	// than one batch, so the cycle drains it with another full query. It is
	// not an audit — the probe path forced the query, and it carries no
	// audit log line.
	CodeReachabilityCycleKindDrainFull = "drain_full"
	// CodeReachabilityCycleKindProductive means the full candidate query
	// found snapshots to project.
	CodeReachabilityCycleKindProductive = "productive"
)

// Closed trigger values for
// eshu_dp_code_reachability_projection_inputs_found_total (#10870): which
// full-query path surfaced the projected snapshots.
const (
	// CodeReachabilityTriggerProbe means the probe path (advance or backlog
	// drain) ran the full query that found the inputs — not the audit
	// backstop.
	CodeReachabilityTriggerProbe = "probe"
	// CodeReachabilityTriggerAudit means the audit forced the full query
	// that found the inputs — including the short-list-miss class the
	// audit backstop exists to catch.
	CodeReachabilityTriggerAudit = "audit"
)

// Closed outcome values for eshu_dp_code_reachability_delta_loads_total.
const (
	CodeReachabilityDeltaLoadOutcomeLoaded          = "loaded"
	CodeReachabilityDeltaLoadOutcomeBaseUnavailable = "base_unavailable"
)

// registerCodeReachabilityIdle registers the #10870 code-reachability
// idle-probe instruments on inst. Labels are closed bounded sets: kind (the
// five cycle kinds above) and trigger (probe, audit). No scope, generation,
// repository, or run value ever rides a label.
func registerCodeReachabilityIdle(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CodeReachabilityProjectionCycles, err = meter.Int64Counter(
		"eshu_dp_code_reachability_projection_cycles_total",
		metric.WithDescription("Code-reachability projection runner cycles by kind (probe_skip, probe_triggered_full, audit_full, drain_full, productive); only non-skip kinds run the full candidate query"),
	); err != nil {
		return fmt.Errorf("register CodeReachabilityProjectionCycles counter: %w", err)
	}
	if inst.CodeReachabilityProjectionInputsFound, err = meter.Int64Counter(
		"eshu_dp_code_reachability_projection_inputs_found_total",
		metric.WithDescription("Code-reachability projection inputs found by the full candidate query, by trigger (probe, audit); an audit rate above zero is the short-list-miss class"),
	); err != nil {
		return fmt.Errorf("register CodeReachabilityProjectionInputsFound counter: %w", err)
	}
	if inst.CodeReachabilityProjectionBackoff, err = meter.Float64Gauge(
		"eshu_dp_code_reachability_projection_backoff_seconds",
		metric.WithDescription("Current code-reachability projection idle backoff delay in seconds; 0 means a productive cycle re-polled immediately"),
	); err != nil {
		return fmt.Errorf("register CodeReachabilityProjectionBackoff gauge: %w", err)
	}
	if inst.CodeReachabilityDeltaLoads, err = meter.Int64Counter(
		"eshu_dp_code_reachability_delta_loads_total",
		metric.WithDescription("Code-reachability delta-generation chain loads by closed outcome (loaded, base_unavailable)"),
	); err != nil {
		return fmt.Errorf("register CodeReachabilityDeltaLoads counter: %w", err)
	}
	return nil
}

// RecordCodeReachabilityDeltaLoad increments eshu_dp_code_reachability_delta_loads_total
// for one delta-generation reachability load outcome (loaded or base_unavailable).
func (inst *Instruments) RecordCodeReachabilityDeltaLoad(ctx context.Context, outcome string) {
	if inst == nil || inst.CodeReachabilityDeltaLoads == nil || outcome == "" {
		return
	}
	inst.CodeReachabilityDeltaLoads.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// --- Consolidated from instruments_config_artifacts.go (issue #13610). ---

// Config-artifact instruments (#7126): the read-path candidate counter
// (#7951) and the per-repository derive counter and duration histogram
// (#8155). They share one file so the root package stays within the 40-file
// directory cap.

// Outcome values of eshu_dp_config_artifact_candidates_total (#7951). The set
// is closed.
const (
	// ConfigArtifactCandidateOutcomeHydrated counts candidates the load read
	// or blank-checked.
	ConfigArtifactCandidateOutcomeHydrated = "hydrated"
	// ConfigArtifactCandidateOutcomeUnhydrated counts candidates inside a list
	// window that the request budget left unread.
	ConfigArtifactCandidateOutcomeUnhydrated = "unhydrated"
	// ConfigArtifactCandidateOutcomeListTruncated counts related repositories
	// whose file list was cut at the 5,000-file window.
	ConfigArtifactCandidateOutcomeListTruncated = "list_truncated"
)

// registerConfigArtifactCandidates registers the #7951 counter of
// config-artifact candidates by outcome.
func registerConfigArtifactCandidates(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ConfigArtifactCandidates, err = meter.Int64Counter(
		"eshu_dp_config_artifact_candidates_total",
		metric.WithDescription("Total config-artifact candidates of the deployment-artifact read path, by outcome "+
			"(hydrated: read or blank-checked; unhydrated: inside a list window but left unread because the request budget ran out; "+
			"list_truncated: one per related repository whose file list was cut at the 5,000-file window)"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactCandidates counter: %w", err)
	}
	return nil
}

// Trigger values of the config-artifact derive metrics (#8155). The set is
// closed and matches artifacts.Trigger in
// go/internal/storage/postgres/config/artifacts.
const (
	// ConfigArtifactDeriveTriggerWrite is a derive the content Write runs as
	// its last step.
	ConfigArtifactDeriveTriggerWrite = "write"
	// ConfigArtifactDeriveTriggerBackfill is a reducer walker derive during
	// the first full walk.
	ConfigArtifactDeriveTriggerBackfill = "backfill"
	// ConfigArtifactDeriveTriggerRepair is a reducer walker derive of a
	// repository the dirty join named.
	ConfigArtifactDeriveTriggerRepair = "repair"
)

// Outcome values of eshu_dp_config_artifact_derives_total (#8155). The set is
// closed. The storage package owns the matching Go constants, including
// OutcomeCanceled (PR3b-2c-2); a parity test pins both sets.
const (
	// ConfigArtifactDeriveOutcomeOK is a derive that wrote rows and a state
	// row for its content version.
	ConfigArtifactDeriveOutcomeOK = "ok"
	// ConfigArtifactDeriveOutcomeSuperseded is a derive that rolled back
	// without writing because a newer version or extractor already owns the
	// state row.
	ConfigArtifactDeriveOutcomeSuperseded = "superseded"
	// ConfigArtifactDeriveOutcomeError is a derive that failed with an error
	// other than the classes below; the state row records the failure.
	ConfigArtifactDeriveOutcomeError = "error"
	// ConfigArtifactDeriveOutcomePanic is a derive that recovered a panic.
	ConfigArtifactDeriveOutcomePanic = "panic"
	// ConfigArtifactDeriveOutcomeTimeout is a derive that ran past its
	// deadline (ESHU_CONFIG_ARTIFACT_DERIVE_TIMEOUT).
	ConfigArtifactDeriveOutcomeTimeout = "timeout"
	// ConfigArtifactDeriveOutcomeCanceled is a derive whose caller context
	// was canceled (shutdown, supersede, or a lost claim). It is kept apart
	// from error so a shutdown wave does not read as a derive-error wave.
	ConfigArtifactDeriveOutcomeCanceled = "canceled"
	// ConfigArtifactDeriveOutcomeEncodingUnsupported is a derive refused
	// because the start-up encoding check failed, so no derive runs in that
	// process.
	ConfigArtifactDeriveOutcomeEncodingUnsupported = "encoding_unsupported"
	// ConfigArtifactDeriveOutcomeFenceMissing is a derive refused because the
	// start-up fence check did not vouch for the content version fence, so no
	// derive runs in that process.
	ConfigArtifactDeriveOutcomeFenceMissing = "fence_missing"
)

// configArtifactDeriveDurationBuckets are the boundaries, in seconds, of
// eshu_dp_config_artifact_derive_duration_seconds. 1 ms is the round-trip
// floor of a tiny repository; 2 s is the S1 per-repository cap, so le="2"
// reads that bar directly; 10 s is the default derive deadline; 15 s is the
// caller-facing worst case (the deadline plus the 5 s failure-record bound);
// 30 s covers an operator-raised deadline before +Inf.
var configArtifactDeriveDurationBuckets = []float64{
	0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15, 30,
}

// ConfigArtifactDeriveTriggers returns a copy of the closed trigger set, in
// declaration order.
func ConfigArtifactDeriveTriggers() []string {
	return []string{
		ConfigArtifactDeriveTriggerWrite,
		ConfigArtifactDeriveTriggerBackfill,
		ConfigArtifactDeriveTriggerRepair,
	}
}

// ConfigArtifactDeriveOutcomes returns a copy of the closed outcome set, in
// declaration order.
func ConfigArtifactDeriveOutcomes() []string {
	return []string{
		ConfigArtifactDeriveOutcomeOK,
		ConfigArtifactDeriveOutcomeSuperseded,
		ConfigArtifactDeriveOutcomeError,
		ConfigArtifactDeriveOutcomePanic,
		ConfigArtifactDeriveOutcomeTimeout,
		ConfigArtifactDeriveOutcomeCanceled,
		ConfigArtifactDeriveOutcomeEncodingUnsupported,
		ConfigArtifactDeriveOutcomeFenceMissing,
	}
}

// ConfigArtifactDeriveDurationBuckets returns a copy of the derive duration
// histogram boundaries, in seconds.
func ConfigArtifactDeriveDurationBuckets() []float64 {
	return slices.Clone(configArtifactDeriveDurationBuckets)
}

// AttrTrigger returns a trigger attribute. v must be one of
// ConfigArtifactDeriveTriggers.
func AttrTrigger(v string) attribute.KeyValue {
	return attribute.String(contract.MetricDimensionTrigger, v)
}

// registerConfigArtifactDeriveInstruments registers the #8155 derive counter
// and duration histogram on inst. PR3b-2c-2 first emits them.
func registerConfigArtifactDeriveInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ConfigArtifactDerives, err = meter.Int64Counter(
		"eshu_dp_config_artifact_derives_total",
		metric.WithDescription("Per-repository config-artifact derives by trigger (write, backfill, repair) and outcome "+
			"(ok, superseded, error, panic, timeout, canceled, encoding_unsupported, fence_missing). "+
			"No repository label"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactDerives counter: %w", err)
	}
	if inst.ConfigArtifactDeriveDuration, err = meter.Float64Histogram(
		"eshu_dp_config_artifact_derive_duration_seconds",
		metric.WithDescription("Wall time of one per-repository config-artifact derive, by trigger. "+
			"The caller can wait up to the derive deadline plus the 5 s failure-record bound"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(configArtifactDeriveDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactDeriveDuration histogram: %w", err)
	}
	return nil
}

// registerConfigArtifactDerives appends the trigger dimension and the derive
// span (#8155). outcome is already in the root registry.
func registerConfigArtifactDerives() {
	metricDimensionKeys = append(metricDimensionKeys, contract.MetricDimensionTrigger)
	spanNames = append(spanNames, contract.SpanConfigArtifactsDerive)
}

// Outcome values of eshu_dp_config_artifact_reconcile_total (#8155, decision
// record section 3.5). The set is closed. The reducer walker reports one
// point per repository per cycle: repaired (the derive wrote rows), match (a
// backfill walk found the repository already current, so the advance-only
// write rolled back), superseded (a repair lost to a racing Write),
// error (any failure, including the read-model-off refusals), skipped (over
// the failure limit, not derived). reason is already in the root registry.
const (
	// ConfigArtifactReconcileOutcomeMatch is a walk derive that found the
	// repository already current and wrote nothing.
	ConfigArtifactReconcileOutcomeMatch = "match"
	// ConfigArtifactReconcileOutcomeRepaired is a derive that wrote rows.
	ConfigArtifactReconcileOutcomeRepaired = "repaired"
	// ConfigArtifactReconcileOutcomeSuperseded is a repair derive that
	// rolled back because a racing Write owns a newer version.
	ConfigArtifactReconcileOutcomeSuperseded = "superseded"
	// ConfigArtifactReconcileOutcomeError is a derive that failed, or a
	// transport failure calling it.
	ConfigArtifactReconcileOutcomeError = "error"
	// ConfigArtifactReconcileOutcomeSkipped is a dirty-listed repository the
	// walker did not derive because it is over the failure limit.
	ConfigArtifactReconcileOutcomeSkipped = "skipped"
)

// ConfigArtifactReconcileOutcomes returns a copy of the closed reconcile
// outcome set, in declaration order.
func ConfigArtifactReconcileOutcomes() []string {
	return []string{
		ConfigArtifactReconcileOutcomeMatch,
		ConfigArtifactReconcileOutcomeRepaired,
		ConfigArtifactReconcileOutcomeSuperseded,
		ConfigArtifactReconcileOutcomeError,
		ConfigArtifactReconcileOutcomeSkipped,
	}
}

// registerConfigArtifactWalkerInstruments registers the #8155 walker counter
// and stale-repos gauge on inst. PR3b-2 first emits them.
func registerConfigArtifactWalkerInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ConfigArtifactReconcile, err = meter.Int64Counter(
		"eshu_dp_config_artifact_reconcile_total",
		metric.WithDescription("Per-repository config-artifact walker outcomes by outcome "+
			"(match, repaired, superseded, error, skipped). "+
			"No repository label"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactReconcile counter: %w", err)
	}
	if inst.ConfigArtifactStaleRepos, err = meter.Int64Gauge(
		"eshu_dp_config_artifact_stale_repos",
		metric.WithDescription("Config-artifact repositories needing a derive at the last walker cycle, "+
			"by dirty-join reason (missing, failed, stale_version, stale_extractor, retry). "+
			"Bounded to the walk page budget (PageBudget, 500 by default): a larger backlog reads as the budget, not the true backlog. "+
			"Skipped repositories stay counted under their reason. No repository label"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactStaleRepos gauge: %w", err)
	}
	return nil
}

// Outcome values of eshu_dp_config_artifact_shadow_compare_total (#8155,
// decision record section 3.5). The set is closed and matches the shadow
// compare alphabet in go/internal/content/artifacts; a parity test pins both
// sides.
const (
	// ConfigArtifactShadowCompareOutcomeMatch is a related repository whose
	// stored rows equal its live rows.
	ConfigArtifactShadowCompareOutcomeMatch = "match"
	// ConfigArtifactShadowCompareOutcomeMismatch is a related repository
	// whose stored and live rows differ. The request serves the live
	// answer.
	ConfigArtifactShadowCompareOutcomeMismatch = "mismatch"
	// ConfigArtifactShadowCompareOutcomeStoredMissing is a related
	// repository with no trusted stored rows, so there was nothing to
	// compare. It is not a mismatch.
	ConfigArtifactShadowCompareOutcomeStoredMissing = "stored_missing"
)

// ConfigArtifactShadowCompareOutcomes returns a copy of the closed shadow
// compare outcome set, in declaration order.
func ConfigArtifactShadowCompareOutcomes() []string {
	return []string{
		ConfigArtifactShadowCompareOutcomeMatch,
		ConfigArtifactShadowCompareOutcomeMismatch,
		ConfigArtifactShadowCompareOutcomeStoredMissing,
	}
}

// registerConfigArtifactShadowCompareInstruments registers the #8155 shadow
// compare counter on inst. PR3c-shadow registers it; the shadow wiring slice
// first emits it.
func registerConfigArtifactShadowCompareInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ConfigArtifactShadowCompare, err = meter.Int64Counter(
		"eshu_dp_config_artifact_shadow_compare_total",
		metric.WithDescription("Per-repository config-artifact shadow compare outcomes by outcome "+
			"(match, mismatch, stored_missing). "+
			"No repository label"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactShadowCompare counter: %w", err)
	}
	return nil
}

// Source values of eshu_dp_config_artifact_reads_total (#8155, decision
// record section 3.5). The set is closed.
const (
	// ConfigArtifactReadSourceStored is a related repository served from
	// trusted stored rows.
	ConfigArtifactReadSourceStored = "stored"
	// ConfigArtifactReadSourceLive is a related repository served live: the
	// whole mode in live and shadow mode, and the per-repository fallback
	// in stored mode.
	ConfigArtifactReadSourceLive = "live"
)

// Reason values of eshu_dp_config_artifact_reads_total (#8155, decision
// record section 3.5). The set is closed. missing, stale_version,
// stale_extractor and failed match the storage read-model reasons 1:1 (a
// parity test pins both sides); trusted, mode_live and stored_error extend
// the proposed set so every serving counts somewhere: the record's names are
// Proposed, and a closed counter needs a label for stored servings, for
// servings under a serve-live mode, and for the whole-read fallback.
const (
	// ConfigArtifactReadReasonTrusted is a related repository served from
	// trusted stored rows.
	ConfigArtifactReadReasonTrusted = "trusted"
	// ConfigArtifactReadReasonMissing is a stored-mode fallback for a
	// repository the stored read dropped.
	ConfigArtifactReadReasonMissing = "missing"
	// ConfigArtifactReadReasonStaleVersion is a stored-mode fallback for a
	// repository derived from older content than the current version.
	ConfigArtifactReadReasonStaleVersion = "stale_version"
	// ConfigArtifactReadReasonStaleExtractor is a stored-mode fallback for a
	// repository derived by another extractor version than the reader's.
	ConfigArtifactReadReasonStaleExtractor = "stale_extractor"
	// ConfigArtifactReadReasonFailed is a stored-mode fallback for a
	// repository with no successful derive yet.
	ConfigArtifactReadReasonFailed = "failed"
	// ConfigArtifactReadReasonModeLive is a related repository served live
	// because the mode serves everything live (live and shadow mode).
	ConfigArtifactReadReasonModeLive = "mode_live"
	// ConfigArtifactReadReasonStoredError is a stored-mode fallback for a
	// repository served live because the whole stored read failed (or no
	// reader is configured).
	ConfigArtifactReadReasonStoredError = "stored_error"
)

// ConfigArtifactReadSources returns a copy of the closed reads source set,
// in declaration order.
func ConfigArtifactReadSources() []string {
	return []string{
		ConfigArtifactReadSourceStored,
		ConfigArtifactReadSourceLive,
	}
}

// ConfigArtifactReadReasons returns a copy of the closed reads reason set,
// in declaration order.
func ConfigArtifactReadReasons() []string {
	return []string{
		ConfigArtifactReadReasonTrusted,
		ConfigArtifactReadReasonMissing,
		ConfigArtifactReadReasonStaleVersion,
		ConfigArtifactReadReasonStaleExtractor,
		ConfigArtifactReadReasonFailed,
		ConfigArtifactReadReasonModeLive,
		ConfigArtifactReadReasonStoredError,
	}
}

// registerConfigArtifactReadInstruments registers the #8155 reads counter on
// inst. The stored cutover registers it; the wiring slice first emits it.
// source and reason are already in the root dimension registry.
func registerConfigArtifactReadInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ConfigArtifactReads, err = meter.Int64Counter(
		"eshu_dp_config_artifact_reads_total",
		metric.WithDescription("Related repositories of the deployment-artifact read path served stored or live, "+
			"by source (stored: trusted stored rows; live: the whole mode in live and shadow mode, the per-repository fallback in stored mode) "+
			"and reason (trusted, missing, stale_version, stale_extractor, failed, mode_live, stored_error). "+
			"No repository label"),
	); err != nil {
		return fmt.Errorf("register ConfigArtifactReads counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_entity_context_resolution.go (issue #13610). ---

// MetricDimensionResolvedBy labels eshu_dp_entity_context_resolution_total
// with how GET /api/v0/entities/{entity_id}/context answered a request. The
// value set is closed: anchor, fallback, content, none.
const MetricDimensionResolvedBy = "resolved_by"

// AttrResolvedBy returns a resolved_by attribute naming how an entity-context
// request was answered. v must be one of anchor (an anchor statement, any
// statement that is not the unlabeled fallback, returned the row), fallback
// (the unlabeled fallback statement returned the row),
// content (the graph returned no row and the content store answered), or none
// (nothing answered, 404).
func AttrResolvedBy(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionResolvedBy, v)
}

// registerEntityContextResolutionInstruments registers the entity-context
// resolution counter on inst (#7212).
func registerEntityContextResolutionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.EntityContextResolution, err = meter.Int64Counter(
		"eshu_dp_entity_context_resolution_total",
		metric.WithDescription("Entity-context requests that ended without an error, by resolved_by (anchor: an anchor statement, any statement that is not the unlabeled fallback, returned the row; fallback: the unlabeled MATCH (e) statement returned the row; content: the graph returned no row and the content store answered; none: nothing answered, 404)"),
	); err != nil {
		return fmt.Errorf("register EntityContextResolution counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_language_query_metadata.go (issue #13610). ---

// MetricDimensionMetadataPath labels eshu_dp_language_query_metadata_rows_total
// with the content read that enriched a language-query row (#7247). The value
// set is closed: anchored (one entity_id = ANY lookup keyed by the graph rows'
// own ids) or page_read (the filtered content page merged by path, type, name
// and start line, which is not keyed to the graph rows).
const MetricDimensionMetadataPath = "metadata_path"

// AttrMetadataPath returns a metadata_path attribute. v must be anchored or
// page_read.
func AttrMetadataPath(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionMetadataPath, v)
}

// registerLanguageQueryMetadataInstruments registers the language-query
// content-metadata row counter on inst (#7247).
func registerLanguageQueryMetadataInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.LanguageQueryMetadataRows, err = meter.Int64Counter(
		"eshu_dp_language_query_metadata_rows_total",
		metric.WithDescription("Graph rows POST /api/v0/code/language-query sent to content-metadata enrichment, by metadata_path (anchored: one entity_id lookup keyed by the graph rows; page_read: the filtered content page merged by path/type/name/line) and outcome (enriched: the row merged content metadata; missing: the row merged no content metadata -- no matching content row, a content row with no metadata beyond fingerprint keys, or on anchored a content row in another repository)"),
	); err != nil {
		return fmt.Errorf("register LanguageQueryMetadataRows counter: %w", err)
	}
	return nil
}
