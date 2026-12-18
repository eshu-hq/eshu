// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coordinator runs the workflow coordinator's reconcile,
// webhook-freshness handoff, expired-claim reap, and workflow-run reconciliation
// loops.
//
// Service reconciles declarative collector instances against the durable store
// on every reconcile interval. When the store also implements
// CollectorInstanceProjectionRepairer, each successful reconcile is followed by
// one projection repair pass whose failure is logged and never fails the tick
// (#11715). Periodic scheduled planners bucket their plan
// keys on that interval unless a collector instance sets scan_interval at the
// top level of its configuration, in which case that instance buckets on its
// own wider interval shifted by a deterministic per-instance phase (see
// scheduled_work.go). A component activation sets it with a top-level
// scan_interval key in its activation file, which the registry readback copies
// to the instance configuration and Config.Validate checks like any other
// instance's (#12470). In active mode it also applies optional hosted
// collector egress policy before planning supported collector work, requires
// explicit hosted extension egress policy before planning component extension
// work, drains expired claims on the reap interval, and advances workflow run progress.
// Config is loaded from workflow-coordinator environment variables; deployment
// mode is "dark" or "active" and active mode requires claims enabled with at
// least one enabled claim-capable collector instance. GCP collector instances
// may enable claims only with explicit live collection opt-in and bounded
// scopes; GCP planning creates workflow rows but does not resolve credentials
// or call Google Cloud APIs.
//
// packages.WorkPlanner and
// vulnerability.IntelligenceWorkPlanner each plan bounded work items without
// opening provider connections. Package and
// vulnerability planners preserve direct and owned target priority ahead of
// broad fanout and report aggregate skipped-target evidence when an
// owned-package derivation budget is exhausted or partial dependency evidence
// cannot safely become an exact vulnerability source query.
// Service reads one bounded owned-package lookahead beyond each planning
// budget so requested scope sets can show exhaustion without widening admitted
// work. The cicd/run child package plans bounded CI/CD run collection work from
// configured GitHub Actions repository targets while this package keeps the
// structural planner interface and scheduling position. The security/alert
// child package owns the equivalent provider security-alert planner while this
// package retains scheduling and durable admission. The sbom/attestation child
// follows the same boundary for hosted SBOM and attestation targets. Vault
// metadata planning moved out of tree to eshu-hq/eshu-collector-vault-live
// (#8869); this package no longer admits an enabled in-tree vault_live
// instance for claim scheduling.
// The tempo child owns deterministic Tempo trace-signal planning while
// this package retains scheduling order, tenant and egress filtering, the
// plan-key clock, durable admission, retries, and telemetry.
// The loki child owns deterministic Loki observability planning under
// the same boundary. It preserves each enabled target's durable partition
// identity as work-item metadata; claim ordering and pacing do not use that
// metadata. The parent coordinator's Postgres open-target admission prevents
// overlapping scheduled work.
// The root PagerDutyPlanner interface accepts pagerduty.PlanRequest.
// The child validates every configured target before filtering, checks
// configured webhook-scope membership, and plans deterministic
// incident-evidence work. This package retains authorization, scheduling, and
// freshness orchestration.
// The root JiraPlanner interface accepts jira.PlanRequest. The child
// validates every configured target before filtering, checks configured
// webhook-scope membership, and plans deterministic work-item evidence. This
// package retains authorization, scheduling, and freshness orchestration.
// When no in-tree PagerDuty or Jira instance authorizes an incident freshness
// trigger, the root routes it to the satellite activation whose host claim
// scope id equals the trigger scope and plans a webhook run of that whole
// activation through the extension planner (#12977).
// The root PrometheusMimirPlanner interface accepts
// prometheus.PlanRequest. The child plans bounded metric-metadata work,
// one item per enabled Prometheus or Grafana Mimir target, partitioned by
// target scope so concurrent reconciles never contend for one metric source.
// The root TempoPlanner interface accepts the child tempo.PlanRequest;
// the child emits one bounded trace-signal work item per enabled Grafana Tempo
// target and skips disabled targets. The root LokiPlanner interface likewise
// accepts loki.PlanRequest. The root GrafanaPlanner interface accepts
// grafana.PlanRequest. The child emits one bounded observability work
// item per enabled Grafana target, preserves configured order and per-target
// fairness metadata, and returns a populated run for valid empty selections.
// The coordinator retains collector-egress filtering, tenant-grant authorization,
// and Postgres open-target admission, which prevents overlapping scheduled work.
// The root TerraformStatePlanner interface accepts the child
// tfstate.PlanRequest; the child plans one bounded claimable work item per
// resolved Terraform-state discovery candidate, carrying candidate identity as
// a hashed planning ID so no raw bucket, key, or version locator reaches a
// durable row. The root retains scheduling order, the plan-key clock, durable
// admission, the waiting-on-git-generation continue path, retries, and
// telemetry.
// The root OCIRegistryPlanner interface accepts the oci/registry child's
// PlanRequest; the child plans one bounded claimable work item per
// configured repository target across Docker Hub, GHCR, ECR, Google Artifact
// Registry, Azure Container Registry, JFrog, and Harbor, resolving each into a
// shared normalized repository identity and rejecting duplicate normalized
// targets before any work item is built. The root retains scheduling order,
// the plan-key clock, durable admission, retries, and telemetry.
// The root GCPPlanner interface accepts the child gcp.PlanRequest; the
// child plans one bounded Cloud Asset Inventory work item per enabled GCP
// scope after explicit live opt-in and exposes EnabledScopes and
// ValidateClaimSchedulerConfiguration so the root freshness handoff loop and
// config loader can reuse the same scope parsing without depending on this
// package's private configuration types. The root ScannerWorkerPlanner
// interface accepts the scanner/worker child's PlanRequest (imported as
// scannerworker); the child plans explicit scanner-worker source evidence
// targets so a healthy worker must still have claimable work before a proof can
// count source evidence. The root AWSScheduledPlanner interface accepts the
// child scheduled.PlanRequest; the child plans ordinary AWS collector
// work from configured schedules. The root AWSFreshnessPlanner
// interface accepts the child freshness.PlanRequest; the child
// coalesces claimed webhook freshness triggers into one claimable work item
// per unique (account_id, region, service_kind) target and exposes
// ParseTargetScopes and TargetAuthorized so the root trigger-routing filter
// and the scheduled AWS planner share one definition of which
// configured targets a collector instance may collect. When no in-tree AWS
// instance authorizes a trigger, the root routes it to one collector-aws-cloud
// component activation through the child's ParseComponentTargetScopes and
// MatchComponentTarget, plans a webhook run of that whole activation through
// the extension planner under a min-interval bucket plan key, and defers the
// trigger (MarkTriggersDeferred) instead of handing it off when the admission
// inserts nothing (#12470). The root ComponentExtensionPlanner
// interface accepts the child extension.PlanRequest; the child
// plans source-evidence-only work for verified claim-capable component
// activations loaded from the local component registry after hosted extension
// egress policy allows the component identity, storing component identity,
// manifest digest, runtime protocol, and a safe config handle, not raw
// component configuration or credentials. The generic activation
// configuration's parse and validation contract lives in the
// dependency-neutral component/activation package rather than in either root
// or the planner: root's component_activation_config.go constructs it,
// pagerduty_service.go and governance_audit.go read it for reasons unrelated
// to component-extension scheduling, and extension plans from
// it, so no one of those four owns it. LoadConfigObserved also reports the
// producer-grant decisions of that registry readback (stage readback) and of
// each planned component's reload (stage activation) to a
// component.GrantObserver, without changing which activations are admitted.
// Incident freshness handoff narrows PagerDuty and Jira webhook wake-ups to
// authorized configured scope IDs before creating normal collector work. Planners
// produce workflow rows only. When a workflow tenant boundary is configured,
// Service intersects planned work items with active tenant/workspace scope
// grants before durable rows exist, and claim ownership and fact emission stay
// with the collector runtimes. When wired with a GovernanceAuditAppender,
// denied or unavailable collector and component-extension egress decisions append
// validation-safe audit events with hashed scope identity and low-cardinality
// reason codes before the coordinator skips claimable work.
// Scheduler planners call contract.ValidateSafePlanKey for the shared
// plan-key grammar. The contract package validates only the string. Service
// keeps ordering, admission, persistence, retry, and telemetry ownership.
// Service.PlanGoReachabilityScopeNow is the out-of-rotation one-shot
// (eshu-hq/eshu#10002): one repository through the real reachability.Plan and
// the real open-target admission, under a go-modules-operator-<request-id> plan
// key and the operator_recovery trigger. It resolves the instance from the
// durable set with the scheduled path's gates, reads the repository through
// the single-repo reader with rotation-identical eligibility, runs the
// commit-skew fence before admission, and reports the closed outcome set
// planned/already_open/not_eligible/dry_run. Business outcomes are not errors;
// a dry run and a same-request-id re-fire write nothing.
//
// semantic.ProviderWorker is the egress-gated semantic-provider execution worker,
// reached through the optional Service.SemanticProviderWorker field.
// It claims semantic extraction jobs, re-checks semantic egress fail-closed with
// semanticpolicy.EvaluateEgress before any provider dispatch, audits every egress
// decision, and dispatches only through an explicitly enabled provider client.
// The worker ships no real provider traffic by default: it is OFF unless
// ESHU_SEMANTIC_PROVIDER_WORKER_ENABLED is set, and the default
// semantic.DisabledProviderClient performs no network I/O, so an egress-allowed
// claim terminates as provider_execution_not_enabled. Real outbound traffic
// additionally requires the default-OFF ESHU_SEMANTIC_PROVIDER_EXECUTION_ENABLED
// flag and a concrete enabled client supplied by a future security-reviewed PR.
package coordinator
