// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sbomattest decides which SBOM and attestation documents attach to a
// container image or an AMI/EC2 host, and publishes those decisions as
// durable reducer facts.
//
// Container image subjects ([SubjectKindContainerImage]) attach through OCI
// referrers and reducer image identity anchors. AMI/EC2 host subjects
// ([IsHostSubjectKind], [SubjectKindAMI], [SubjectKindEC2Instance],
// [SubjectKindVMHost], [SubjectKindHost], and "ec2") resolve either through
// subject_kind/subject_id/subject_references/correlation_anchors or through
// digest-carried host subjects anchored against SSM host platform facts loaded
// cross-scope by instance; digest-carried host subjects without a platform
// anchor fail closed as unknown_subject, and an unrecognized subject_kind
// never attaches as an image. PostgresSBOMAttestationAttachmentWriter
// persists the admitted decisions including subject_kind, subject_id, and
// host_instance_ids.
//
// The family owns one handler, SBOMAttestationAttachmentHandler, and the
// pipeline behind it: BuildSBOMAttestationAttachmentDecisions turns a batch of
// fact envelopes into per-document decisions, the classifier normalizes
// verification status, the index and SLSA index resolve which components and
// provenance statements an attachment covers, and
// PostgresSBOMAttestationAttachmentWriter persists the admitted decisions.
//
// Decisions carry an SBOMAttachmentStatus rather than a boolean, because
// "attached", "unverified" and "rejected" are different answers a caller acts
// on differently. Callers that only need the durable fact name should use
// SBOMAttestationAttachmentFactKind, which aliases the exported constant in
// [reducercontract] so the reducer root's supply_chain_impact family and this
// package can both name it without either importing the other.
//
// # Package boundary
//
// Imports point strictly downward: this package reaches
// [reducercontract], [factdecode], [factload], [factwrite], [payloadcore],
// [schemadecode], internal/boundedset, internal/facts, internal/telemetry, and
// internal/truth, and never the parent internal/reducer package. The reducer
// root keeps compatibility aliases so its own callers compile unchanged; that
// direction is root importing this family, never the reverse. See README.md in
// this directory before adding an import.
//
// # Observability
//
// Handle emits eshu_dp_sbom_attestation_attachments_total (labeled by domain
// and outcome) once per non-empty attachment status after building a batch of
// decisions. Documents rejected for malformed payloads increment the shared
// eshu_dp_reducer_input_invalid_facts_total counter instead, and the reducer
// executions that run this handler stay covered by
// eshu_dp_reducer_executions_total and eshu_dp_reducer_run_duration_seconds.
//
// An optional SBOMComponentProjector hook (ComponentProjector) runs after the
// attachment write and projects the generation's own sbom.component facts
// into sbom_components_current, with document context taken only from
// attached decisions (#12257). Its error fails the intent; its quarantine is
// recorded once with the handler's own.
//
// An optional SBOMGraphProjector hook (GraphProjector) runs after it and
// projects the generation's documents and statements into the Neo4j
// supply-chain graph (#12258), with one graphmodel.SBOMAttachment per
// decision. A cross-scope document or statement this pass re-decided is
// projected too, once per owning scope generation and with only that
// owner's facts, so a downgrade such as subject_mismatch retracts the
// node's stale image and component edges under the node's own fence. Its
// error fails the intent.
package sbomattest
