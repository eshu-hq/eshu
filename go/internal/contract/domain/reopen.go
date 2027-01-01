// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"context"
	"time"
)

// ResolvedReadFingerprint identifies the resolved input one corpus-fenced
// by-repos read returned (#8283). RepoIDs is the normalized repository set
// the read asked for. Value is computed by the store in the same SQL
// statement as the rows and the fence verdict, so it describes exactly the
// rows the reducer read; callers treat it as opaque and never hash or
// compare it in Go. An empty RepoIDs means the run read no by-repos input.
type ResolvedReadFingerprint struct {
	RepoIDs []string
	Value   string
}

// EmptyResolvedReadFingerprint is the fingerprint value of a read that
// selected no resolved row, and of a run that read no by-repos input at all
// (a deployable_unit_correlation item with no workload candidate). The store's
// SQL coalesces an empty row set to this exact value, so it is never NULL
// and compares equal to itself on both sides of the reopen gate.
const EmptyResolvedReadFingerprint = "empty-resolved-input"

// DeployableUnitCorrelationLogicVersion is the version of the
// deployable_unit_correlation handler logic a recorded fingerprint was taken
// under (#8283). The reopen gate re-opens every item whose recorded version
// differs, so any change that can produce a different graph or admission
// decision from the same facts and resolved input MUST bump it: the handler
// and the code path its output passes through, which the doc comment on
// reducer.DeployableUnitCorrelationHandler lists. A change that cannot
// (logging, telemetry, refactors proven output-identical) must not.
//
// Version history:
//   - 1: initial reopen fingerprint contract (#8283).
//   - 2: skip generic Dockerfile wrapper dirs, fixture/example Dockerfiles,
//     Helm library charts, and multi-chart Helm chart repositories (#12571).
//   - 3: declarative correlation-pack/v1 abstain_ambiguous tie policy and
//     explicit resource_kind fallback requirement (#13749).
const DeployableUnitCorrelationLogicVersion = 3

// DeployableUnitReopenFingerprintRecorder stores the ResolvedReadFingerprint
// of a deployable_unit_correlation run that is about to succeed, so the
// deferred-maintenance reopen can leave the item succeeded while its
// resolved input is unchanged (#8283). The write is fenced on the exact claim
// (workItemID plus claimedAt, the claim's last_attempt_at) and must return an
// error wrapping ErrExecutionClaimRejected when that claim no longer holds
// the item.
type DeployableUnitReopenFingerprintRecorder interface {
	RecordDeployableUnitReopenFingerprint(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		fingerprint ResolvedReadFingerprint,
	) error
}

// AWSDriftReopenSnapshot is the ARN snapshot an aws_cloud_runtime_drift run
// read (#10878, first domain). ARNIDs and ARNPayloadHashes are parallel
// arrays in ascending ARN order; Fingerprint is
// ComputeARNInputFingerprint over the snapshot map. The next run diffs the
// recorded snapshot against its fresh load to narrow to changed ARNs.
type AWSDriftReopenSnapshot struct {
	ScopeID          string
	GenerationID     string
	ARNIDs           []string
	ARNPayloadHashes []string
	Fingerprint      string
}

// AWSDriftReopenFingerprintRecorder stores the AWSDriftReopenSnapshot of an
// aws_cloud_runtime_drift run that is about to succeed, so the
// deferred-maintenance reopen can leave the item succeeded while its ARN
// input is unchanged (#10878). The write is fenced on the exact claim
// (workItemID plus claimedAt, the claim's last_attempt_at) and must return
// an error wrapping ErrExecutionClaimRejected when that claim no longer
// holds the item. An unclaimed run records nothing.
//
// fullRun distinguishes a complete re-derivation (audit_due, fallback, or
// first run: each satisfies the daily audit purpose) from a narrowed delta:
// a full run advances the row's audit clock (last_audit_at) to this run,
// while a delta preserves the existing clock under the same claimed_at
// fence, so hourly deltas never defer the daily audit (#11018 P1).
type AWSDriftReopenFingerprintRecorder interface {
	RecordAWSDriftReopenFingerprint(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		snapshot AWSDriftReopenSnapshot,
		fullRun bool,
	) error
}

// ContainerIdentityReopenEpoch is the identity epoch a
// container_image_identity run read (#10878, first domain): the count, max
// observed_at, and ordered-set SHA-256 the probe query already returns for
// the active identity set. MaxObservedAt is nil on an empty set; the probe
// scans NULL to the zero time so the empty-set epoch stays stable and
// cacheable (#8607).
type ContainerIdentityReopenEpoch struct {
	EpochCount         int64
	EpochMaxObservedAt *time.Time
	EpochFingerprint   string
}

// ContainerIdentityReopenFingerprintRecorder stores the
// ContainerIdentityReopenEpoch of a container_image_identity run that is
// about to succeed, so the deferred-maintenance reopen can leave the item
// succeeded while the fleet-wide identity epoch is unchanged (#10878). The
// write is fenced on the exact claim (workItemID plus claimedAt, the
// claim's last_attempt_at) and must return an error wrapping
// ErrExecutionClaimRejected when that claim no longer holds the item. An
// unclaimed run records nothing.
type ContainerIdentityReopenFingerprintRecorder interface {
	RecordContainerIdentityReopenEpoch(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		epoch ContainerIdentityReopenEpoch,
	) error
}

// KubernetesCorrelationMaterializationLogicVersion is the version of the
// kubernetes_correlation_materialization handler logic a recorded OCI epoch
// was taken under (#12231). Bump it when the RUNS_IMAGE derivation changes so
// every recorded item re-opens once under the new logic.
const KubernetesCorrelationMaterializationLogicVersion = 1

// KubernetesCorrelationReopenEpoch is the OCI-only epoch (count, max
// observed_at, ordered-set fingerprint of the active OCI tag, manifest, and
// index facts) a kubernetes_correlation_materialization run read, probed in
// the same snapshot as its source rows (#12231). It has the identity epoch's
// shape and shares its table, keyed by work_item_id.
type KubernetesCorrelationReopenEpoch = ContainerIdentityReopenEpoch

// KubernetesCorrelationReopenEpochRecorder stores the
// KubernetesCorrelationReopenEpoch of a kubernetes_correlation_materialization
// run that is about to succeed, so the deferred-maintenance reopen leaves the
// item succeeded while no OCI evidence moved (#12231). The write is fenced on
// the exact claim and must return an error wrapping ErrExecutionClaimRejected
// when that claim no longer holds the item.
type KubernetesCorrelationReopenEpochRecorder interface {
	RecordKubernetesCorrelationReopenEpoch(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		epoch KubernetesCorrelationReopenEpoch,
	) error
}

// WorkloadMaterializationLogicVersion is declared in change_signal.go
// (#10878, same value and bump contract); it is not redeclared here.

// ServiceCatalogCorrelationLogicVersion is the version of the
// service_catalog_correlation handler logic a recorded fingerprint was taken
// under (#10877). Same bump rule as WorkloadMaterializationLogicVersion.
const ServiceCatalogCorrelationLogicVersion = 1

// WorkloadMaterializationReopenFingerprintRecorder stores the
// ResolvedReadFingerprint of a workload_materialization run that is about to
// succeed, so the deferred-maintenance reopen can restart the item when a
// late-arriving foreign scope changes its resolved input (#10877). Same
// claim-fenced write contract as
// DeployableUnitReopenFingerprintRecorder.
type WorkloadMaterializationReopenFingerprintRecorder interface {
	RecordWorkloadMaterializationReopenFingerprint(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		fingerprint ResolvedReadFingerprint,
	) error
}

// ServiceCatalogCorrelationReopenFingerprintRecorder stores the
// ResolvedReadFingerprint of a service_catalog_correlation run that is about
// to succeed (#10877). Same claim-fenced write contract as
// DeployableUnitReopenFingerprintRecorder.
type ServiceCatalogCorrelationReopenFingerprintRecorder interface {
	RecordServiceCatalogCorrelationReopenFingerprint(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		fingerprint ResolvedReadFingerprint,
	) error
}

// KubernetesTopologyMaterializationLogicVersion is the version of the
// kubernetes_topology_materialization bridge logic a recorded epoch was taken
// under (#12231). Bump it when a bridge match rule changes so every recorded
// item re-opens once under the new logic.
//
// Version history:
//   - 1: initial live Kubernetes topology bridge epoch contract (#12231).
//   - 2: unified cross-cluster hub-and-spoke Argo CD SYNCS_RESOURCE bridge and
//     multi-source GitOps repository/workload binding (#13458).
//   - 3: reducer-derived live-object ownership rows
//     (kubernetes_live_object_ownership_current) from the same bridge
//     evidence (#13488), so every recorded item re-opens once on deploy
//     and backfills ownership. The epoch probe already covers the
//     repository, kubernetes_topology_materialization, and
//     workload_materialization arms the derivation reads.
//   - 4: split-hub Argo CD cluster-affinity matching, ApplicationSet/template
//     exclusion with per-label absent-node retraction, and cluster_id-backed
//     BINDS_LIVE_WORKLOAD environment disambiguation (#13586), so existing
//     clusters re-open once on deploy to prune excluded ApplicationSets and
//     reconcile spoke SYNCS_RESOURCE and BINDS_LIVE_WORKLOAD edges.
//   - 5: warning-gated partial-snapshot absent-node retraction for
//     KubernetesGitOpsApplication when non-GitOps collector warnings mark a
//     cluster generation partial (#13622), so existing partial-snapshot clusters
//     re-open once on deploy to prune excluded ApplicationSets and deleted apps.
//   - 6: live-object ownership propagation into
//     kubernetes_live_objects_current.owning_repo_id, hardened spoke Argo CD
//     affinity (cloud-region destination names, compound cluster-env labels,
//     affirmatively cluster-pinned instance labels), and split-hub spoke
//     BINDS_LIVE_WORKLOAD environment fallback (#13679), so existing clusters
//     re-open once on deploy to backfill live-object ownership and reconcile
//     spoke bindings.
const KubernetesTopologyMaterializationLogicVersion = 6

// KubernetesTopologyReopenEpoch is the bridge-target epoch a
// kubernetes_topology_materialization run read (#12231, #13458): the count and
// ordered-set fingerprint of the succeeded producer work items (AWS resource,
// EC2 instance node, DNS record, and workload materialization) on active
// generations, committed kubernetes_topology_materialization generations (for
// hub-and-spoke KubernetesGitOpsApplication nodes, keyed so same-generation
// reopens stay stable), plus the active git scope generations that commit
// Repository nodes. It moves when a bridge target first lands or its
// generation changes. It has the identity epoch's shape and shares its table,
// keyed by work_item_id.
type KubernetesTopologyReopenEpoch = ContainerIdentityReopenEpoch

// KubernetesTopologyReopenEpochProber reads the current
// KubernetesTopologyReopenEpoch. The handler probes it before its
// cross-scope lookups, so a target that lands after the probe moves the
// epoch past the recorded value and re-opens the item.
type KubernetesTopologyReopenEpochProber interface {
	ProbeKubernetesTopologyReopenEpoch(ctx context.Context) (KubernetesTopologyReopenEpoch, error)
}

// KubernetesTopologyReopenEpochRecorder stores the
// KubernetesTopologyReopenEpoch of a kubernetes_topology_materialization run
// that is about to succeed, so the deferred-maintenance reopen leaves the item
// succeeded while no bridge target moved (#12231). The write is fenced on the
// exact claim and must return an error wrapping ErrExecutionClaimRejected
// when that claim no longer holds the item.
type KubernetesTopologyReopenEpochRecorder interface {
	RecordKubernetesTopologyReopenEpoch(
		ctx context.Context,
		workItemID string,
		claimedAt time.Time,
		epoch KubernetesTopologyReopenEpoch,
	) error
}
