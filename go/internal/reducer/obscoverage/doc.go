// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package obscoverage correlates AWS-native observability objects (CloudWatch
// alarms and dashboards, X-Ray sampling rules) and Grafana-stack declared/
// applied/observed metadata against the monitored CloudResource nodes they
// cover, and publishes those decisions as durable reducer facts plus, for the
// exact-match subset, canonical COVERS graph edges.
//
// The family owns two handlers over one shared classifier pipeline (issue
// #391): ObservabilityCoverageCorrelationHandler builds a provenance-only
// decision (and gap finding) per candidate via
// BuildObservabilityCoverageDecisionsWithSiblings,
// covering both the AWS-native alarm/dashboard/X-Ray join
// (observability_coverage_correlation_index.go,
// observability_coverage_correlation_classify.go) and the Grafana-stack
// declared/applied/observed metadata evidence
// (observability_coverage_metadata.go); ObservabilityCoverageMaterializationHandler
// (issue #391 PR3) re-runs the same classifier and projects only the
// exact-coverage decisions that resolved a target CloudResource uid into
// canonical COVERS edges, gated on the #805 PR1 canonical-nodes-committed
// readiness phase so edges never resolve against a generation whose nodes
// have not yet committed.
//
// A coverage decision measures whether a CloudResource is watched, not
// whether what it is watched by is healthy: no metric value, alert state, or
// dashboard body is ever read as graph truth, only the identity link between
// the observability object and its target. See
// #391.
//
// Since #12236 the family also materializes the observability graph
// topology: ExtractObservabilityTopologyRows builds GrafanaDashboard,
// ObservabilitySource, AlertRule, LokiLogStream, and TempoService nodes
// plus exact bridges to datasources, KubernetesWorkload,
// KubernetesNamespace, Workload, and runbook Repositories. The correlation
// handler drives it through its optional TopologyWriter (its intent already
// triggers on observability.* facts and carries no canonical-nodes claim
// gate); the materialization handler drives the identical idempotent batch
// when its edge writer implements the same port. Correlation stays
// exact-only: partial or ambiguous label keys emit no bridge, and a delta
// generation never retracts stale topology.
//
// A #12436 zero-refresh intent (reducercontract.IsZeroRefresh) reaches the
// correlation handler when a complete generation carried no observability.*
// facts. zeroRefreshGate calls ObservabilityAssetsProjector.ProbeScope before
// any fact load: a superseded generation acks superseded with no graph or
// read-model call on every attempt; no prior observability_assets_current
// rows on the first attempt (AttemptCount <= 1) acks a zero-write success;
// otherwise the handler runs the read-model prune FIRST, under the
// advisory-locked active_generation_id fence in ReplaceScopeGeneration, and
// the topology retract with complete=true SECOND. A Superseded answer from
// that fenced write stops the intent with zero graph calls, on zero-refresh
// and fact-triggered intents alike, so a stale intent never retracts a newer
// generation's topology. A topology or coverage-write failure after the
// prune is retried with AttemptCount > 1, which bypasses the no-rows fast
// exit and reruns the idempotent zero-row prune and retract. It records
// eshu_dp_read_model_zero_refresh_total{lane="observability_assets"} (refreshed
// once, only after the prune, retract, and coverage write land) and logs
// "read model zero-refresh evaluated".
//
// AWS collector scopes are partitioned per service
// (aws:<account>:<region>:<service_kind>), so a cloudwatch slice holds the
// alarm objects but no monitored-service facts. Both handlers therefore take
// an optional CrossScopeTargets loader (cloudjoin.SiblingTargetLoader,
// #12977): when the intent scope is AWS and the generation names alarm
// dimension keys, the loader replays matching aws_resource facts from active,
// node-committed sibling scopes in the same (account_id, region), the handler
// re-fences every replayed envelope to that pair, and the siblings feed the
// classifier as target-only candidates via a separate index argument — never
// as observability objects, gap candidates, or quarantine entries, and never
// into the assets read model or the topology writer, which stay scope-local.
//
// # Package boundary
//
// Imports point strictly downward: this package reaches [cloudjoin] (the
// sibling-target loader port only), [reducercontract],
// [factdecode], [factload], [factwrite], [gpphase], [payloadcore],
// [schemadecode], internal/facts, internal/telemetry, and internal/truth, and
// never the parent internal/reducer package. The reducer root keeps
// compatibility aliases in the obscoverage stanza of compat_cloud.go so its own
// callers compile unchanged; that direction is root importing this family,
// never the reverse. See README.md in this directory before adding an import.
//
// # Observability
//
// ObservabilityCoverageCorrelationHandler.Handle emits
// eshu_dp_observability_coverage_correlations_total (labeled by domain,
// outcome, and coverage_signal) once per non-empty outcome after classifying
// a batch. ObservabilityCoverageMaterializationHandler.Handle wraps its work
// in the reducer.observability_coverage_materialization span and emits
// eshu_dp_observability_coverage_edges_total (labeled by coverage_signal and
// resolution_mode) for each materialized exact-coverage edge; provenance-only
// coverage never produces an edge and is counted by
// ObservabilityCoverageCorrelations instead. Both handlers route decode
// failures through the shared eshu_dp_reducer_input_invalid_facts_total
// counter, and every execution stays covered by
// eshu_dp_reducer_executions_total and eshu_dp_reducer_run_duration_seconds.
package obscoverage
