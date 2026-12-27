// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package projector owns source-local projection stages that turn committed
// facts into canonical graph writes, repository-scoped content rows,
// source-backed repository ref metadata, and readiness for shared,
// reducer-owned domains.
//
// Stages in this package read fact envelopes, build canonical node and edge
// payloads, classify durable failure metadata, and hand writes to the Cypher
// writers. Projection must be idempotent: queue retries, duplicate claims, and
// partial graph writes must converge on the same graph truth instead of
// creating hidden second paths. A claimed generation can stop without ack or
// fail when its heartbeat returns ErrWorkSuperseded, which means a newer
// same-scope generation replaced stale local polling work. Ack returns the same
// error when the generation is already superseded and was not re-activated
// (#7130); the work item is then superseded. Every projection loop runs
// PreflightDeltaBaseline before it loads facts, and Ack re-checks it (#7319):
// a delta generation activates only while the scope's active commit equals
// the commit the delta was diffed from; a refused delta is marked superseded
// with its own failure class. LoadProjectionFacts classifies each delta load
// through DeltaUnionOutcome: pending deltas over a live active prior
// generation take DeltaUnionFastPath (zero base fact rows loaded) when
// RequiresDeltaUnionForCrossFileCanonical returns false, fall back to
// DeltaUnionCrossFileFallback when changed or deleted paths or entities touch
// cross-file canonical Helm or Flux rules, and use DeltaUnionRebuild for
// active/rebuild or refinalize projections. ProjectionFacts.ProjectionGeneration
// accepts DeltaUnionFastPath with an empty DeltaUnionBaseGenerationID while
// still refusing DeltaUnionScopeMismatch before any write. When configured, Service also checks
// SourcePacer (#10882) and AdmissionPrechecker (#11435) before starting a
// heartbeat or calling LoadProjectionFacts, failing fast on global admission
// deferral so retries never re-read multi-GB generations from page one. After LoadProjectionFacts and before its first graph or
// content write, every loop runs MarkProjectionWriteStarted through its
// required ProjectionWriteMarker (#7389): the heartbeat never abandons a
// started projection write to a newer generation, so a writer runs to Ack and
// a stale delta is refused at preflight instead of activating over its
// overlay. Every other retirement of a started write is healed by a forced
// full snapshot (the git collector's graph_dirty reconcile reason). When that
// snapshot equals the active generation, the ingestion store re-opens the
// active generation's work instead of storing a duplicate (#7978); the
// re-projection retracts state stamped with any other generation id but not
// state stamped with the active generation id itself, which only a projector
// defect or a manual graph edit can create (ruling a9-117 Q1). A routine
// heartbeat supersede is not logged as a heartbeat failure. Workers drop the item when a
// Heartbeat, Ack, or Fail returns ErrWorkClaimLost because another attempt
// owns the item. Projector code does
// not make cross-source admission decisions; those belong to internal/reducer.
// Content materialization only runs for scopes whose metadata carries an
// explicit repo_id; cloud, registry, and provider scopes without repository
// ownership still project canonical and reducer-owned evidence but do not write
// repository content rows or source ref metadata.
// The neutral internal/projector/intent contract is the boundary for extracted
// reducer-intent family packages. Azure, EC2, GCP, Kubernetes, RDS, S3,
// security, workload-cloud-relationship, incident-routing, AWS-relationship,
// AWS-cloud-image, IAM CAN_ASSUME, IAM instance-profile-role,
// package-source-correlation, cloud-inventory-admission, code-taint-evidence,
// code-interproc-evidence, code-function-summary, SBOM-attestation-attachment,
// service-catalog-correlation, secrets-IAM-trust-chain, CI/CD
// run-correlation, container-image-identity, supply-chain-impact,
// AWS-cloud-runtime-drift, and AWS-resource-materialization builders live in
// their internal/projector child packages; this root package owns lookup
// construction and lifetime, family assembly, and enqueue.
// OCI registry projection keeps digest-addressed manifests, indexes, and
// descriptors as canonical identity while treating tags as mutable weak
// observations that can enrich queries but do not mint image identity.
// OCI, Git (including static workflow-image evidence), AWS, Azure, and GCP
// image-reference evidence emits one container_image_identity reducer
// intent per scope generation via
// identity.BuildContainerImageIdentityReducerIntent; the
// reducer owns the cross-source join.
// AWS resource observations stay source-local until
// awsdrift.BuildReducerIntent emits one
// aws_cloud_runtime_drift reducer intent for the AWS scope generation; the
// reducer owns ARN joins and unmanaged/orphan admission. That reducer-intent
// builder lives in the internal/projector/cloud/aws/runtime/drift child package.
// GCP and Azure cloud resource observations emit one multi_cloud_runtime_drift
// reducer intent via
// multidrift.BuildReducerIntent (issue
// #5759); AWS resource facts alone do not trigger it, since
// aws_cloud_runtime_drift exclusively owns AWS drift findings and the
// reducer filters any AWS-provider row its shared canonical-uid evidence
// loader also resolves before publication.
// Direct code_interproc_evidence facts emit direct interproc reducer intents;
// code_function_summary facts emit summary persistence intents via
// internal/projector/code/function/summary, and the reducer runs fixpoint
// TAINT_FLOWS_TO projection only after its durable summary/source/graph-id
// stores are updated.
// RDS posture observations emit one rds_posture_materialization reducer intent;
// the reducer waits for CloudResource readiness and owns posture property
// projection on existing RDS nodes. The RDS posture reducer-intent builder
// lives in the internal/projector/cloud/aws/rds child package.
// Azure cloud resource and relationship observations emit reducer intents for
// Azure CloudResource node readiness and relationship edge projection; the
// reducer owns exact ARM-id endpoint resolution.
// EC2 posture observations emit one ec2_internet_exposure_materialization
// reducer intent keyed to the EC2 instance-node readiness phase; the reducer
// owns exposure derivation from EC2, ENI, and security-group evidence. The
// EC2 instance-node, instance-identity, block-device KMS posture, internet
// exposure, and USES_PROFILE edge reducer-intent builders live in the
// internal/projector/cloud/aws/ec2 child package. S3 LOGS_TO, external-principal-grant,
// and internet-exposure reducer-intent builders live in the
// internal/projector/cloud/aws/s3 child package; the reducer owns edge and posture
// projection. The workload-cloud-relationship reducer-intent builder lives in
// the internal/projector/workload/cloud child package; the reducer owns
// workload-endpoint resolution and USES edge projection. The incident-routing
// reducer-intent builder lives in the internal/projector/incident/routing child
// package; the reducer owns routing comparison and IncidentRoutingEvidence
// projection. The AWS relationship reducer-intent builder lives in the
// internal/projector/cloud/aws/relationship child package; the reducer owns the
// bounded relationship join, the canonical-nodes readiness gate, and edge
// projection. The IAM CAN_ASSUME reducer-intent builder and its
// aws_iam_permission decode wrapper live in the internal/projector/cloud/aws/iam/trust
// child package; the reducer owns principal resolution, the canonical-nodes
// readiness gate, and trust-edge projection.
// Package-registry identity emits package source-correlation and
// supply_chain_impact reducer intents so manifest-backed consumption and
// vulnerability findings can catch up when package evidence arrives after
// source intelligence. The package-source-correlation reducer-intent builder
// lives in the internal/projector/package/source child package; the reducer
// owns hint classification and consumption admission. The
// supply-chain-impact reducer-intent builder lives in the
// internal/projector/supply/chain/impact child package via
// impact.BuildSupplyChainImpactReducerIntent; the reducer owns the
// cross-source vulnerability-to-package-to-deployment join.
// When a Postgres-backed runtime configures PackageRegistryIdentityLocker,
// package-registry canonical writes also take transaction-scoped package UID
// advisory locks before calling the graph writer. This coordinates ingester,
// standalone projector, and bootstrap-index processes without serializing
// unrelated package identities.
// SBOM and attestation documents emit sbom_attestation_attachment reducer
// intents; source-local components enrich the reducer decision but do not attach
// themselves to images in the projector. That reducer-intent builder lives in
// the internal/projector/sbom/attestation child package; the reducer owns
// subject-digest admission and attachment writes.
// PagerDuty incident and incident-routing facts emit one
// incident_routing_materialization reducer intent; declared/applied/live routing
// comparison and graph admission remain reducer-owned.
// EntityTypeLabel keeps parser/content entity labels, including Terraform
// backend/import/refactor/check and lockfile-provider labels, aligned with graph
// schema support.
//
// An idle process backs off its queue polls (1, 2, 4, then 5 s). While any worker
// has claimed within the last 5 s, every worker polls at the base interval
// instead (idle_wait.go, #11186), so a burst that arrives while one worker is
// busy is picked up by its siblings within a poll; the first claim after the whole
// process was idle also wakes the sleeping workers. The wake is a hint: the queue
// stays the source of truth and the claim SQL is unchanged.
//
// Under LISTEN/NOTIFY push-wake only (#11941) idle fallback-poll probing is
// deduplicated: at most one idle worker at a time holds the 2s–5s safety-net
// timer and records eshu_dp_work_wake_fallback_polls_total (fallbackProberGate),
// while the rest park until a handoff, a push-wake, or shutdown. The handoff keeps
// a dropped NOTIFY from stranding work behind a busy prober, and a fallback
// claim broadcasts unconditionally so a burst after a dropped NOTIFY runs
// concurrently. Workers-wide parallel projection is untouched.
package projector
