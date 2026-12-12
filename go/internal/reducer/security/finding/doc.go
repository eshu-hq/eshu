// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements DomainCloudSecurityFindingMaterialization, binding
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, security
// control-plane aws_resource, and aws_warning facts into normalized
// :CloudSecurityFinding, :ResourceVulnerabilityPosture, and
// :TrustedAdvisorCheck graph nodes, verified :CloudResource and :ContainerImage
// AFFECTS edges, GuardDuty detector archived count metadata, and cloudposture
// Postgres read models.
//
// A scope is dedicated when the 4th part of its ID names one service
// (security/finding.DedicatedServiceSlice); a 3-part scope, and a 4-part scope
// with any other label such as core, is multi-service. On a multi-service scope
// each committed generation is a complete snapshot, so a pass that retracts
// findings retracts every source service the graph lists for the scope and marks
// the finding store write complete; a listed service the generation names
// nothing for is absent and keeps no findings. The reducer reads no activation
// config: graph listing, graph retraction, and store prunes are limited to the
// intent's scope ID, so a multi-service slice never retracts a sibling slice's
// records (eshu-hq/eshu#12530). The pass retracts when the
// generation names a finding service (finding or posture facts, a control-plane
// resource, or a live aws_warning naming guardduty, securityhub, or inspector2)
// or holds no evidence at all, and a scope dedicated to a finding service
// retracts that service whenever the pass runs. The finding store write prunes
// the same source services the graph retraction covers: the whole scope on a
// multi-service scope, and on a dedicated scope only the services the
// generation observed plus the slice's own finding service (with the legacy
// inspector token), so neither store drops a finding the other keeps
// (eshu-hq/eshu#12543). A first-generation pass skips graph retraction, so its
// finding, posture, and Trusted Advisor writes are not complete and prune
// nothing. A warning covers its service
// whatever its kind or error class, because the collector attempted the service
// in this generation, so the service's records in the generation are its whole
// answer: whatever it did commit, including rows carried forward after a
// transient failure, stays active, and the rest retracts. An inspector2 warning
// also covers vulnerability postures. A multi-service pass that retracts
// findings while the generation names nothing for inspector2 (no finding or
// posture fact, control-plane resource, or warning) replaces the posture set
// with an empty one in the graph and the store. That does not depend on the
// sources the graph lists, because postures exist without findings. A
// generation that names inspector2 through findings only leaves postures
// alone, and so does one whose inspector2 evidence for the scope's account was
// quarantined (a posture fact, or a warning or finding naming inspector2), so
// malformed input never turns into absence. On a dedicated scope only that
// service's warning counts. A finding-service warning whose account_id is not
// the scope's account is
// quarantined as input_invalid and covers nothing. A warning that
// names no finding service, or on a dedicated scope another service, is skipped
// before the strict decode, so it can neither fail the work item nor count as
// input_invalid. A live trustedadvisor warning (eshu-hq/eshu#12523) covers
// Trusted Advisor checks the same way, unless its error class is transient
// (throttled or network_timeout, per
// security/finding.IsTransientTrustedAdvisorErrorClass): a covering
// warning-only Trusted Advisor generation retracts prior checks, checks
// present in the generation stay active, and no finding retracts on it,
// because it is not finding evidence. A transient TA warning covers
// nothing: prior checks and resources stay, even on a trustedadvisor
// slice, until a later pass answers. On a dedicated scope only the
// trustedadvisor slice's warning counts for checks, and a finding-service
// warning never covers checks.
//
// Posture rows carry exposure_tier "" because posture facts hold no exposure
// evidence, and the cloudposture upsert never rewrites exposure columns on
// conflict. When [Handler.PostureExposureProjector] is wired, the handler
// reconciles canonical graph exposure into every (account_id, region) its
// committed posture write touched (#12549), so exposure the graph derived
// before the posture arrived still reaches the new rows. A projection failure
// fails the work item; the posture upsert and the reconcile are both
// idempotent under that retry.
//
// An inspector2 warning with attributes.effect posture-truncated
// (eshu-hq/eshu#12540) reports a cut Inspector2 posture read. The same effect
// on another service's warning is an ordinary loader failure that covers that
// service. The inspector2 warning covers no finding service and so changes no
// finding retraction: a generation holding only that warning
// retracts findings like an empty one, on any slice too. The pass
// still replaces the posture set with the rows in the generation: the rows the
// cut read emitted and the rows the collector host carried forward.
package finding
