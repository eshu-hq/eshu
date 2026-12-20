// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements DomainCloudSecurityFindingMaterialization, binding
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, security
// control-plane aws_resource, aws_warning, and aws_service_attempt facts into
// normalized :CloudSecurityFinding, :ResourceVulnerabilityPosture, and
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
// or holds no evidence and no quarantined facts at all. A scope dedicated to
// a finding service likewise retracts that service, except when the
// generation has quarantined facts and no decoded security or control-plane
// evidence. The finding store write prunes the same source services the graph
// retraction covers: the whole scope on a multi-service scope, and on a
// dedicated scope only the services the generation observed plus the slice's
// own finding service (with the legacy inspector token), so neither store
// drops a finding the other keeps (eshu-hq/eshu#12543). A first-generation
// pass skips graph retraction, so its finding, posture, and Trusted Advisor
// writes are not complete and prune nothing. Decoded evidence means decoded
// finding, posture, or Trusted Advisor facts, account metadata, a
// control-plane resource, or a covering warning; unrelated non-security facts
// (a valid non-control-plane aws_resource, a tombstone) and an inspector2
// posture-truncated warning do not count. Every undecodable fact (including
// undecodable aws_resource payloads) is quarantined as input_invalid
// (eshu-hq/eshu#12524), while an unsupported schema major fails the work item.
// A control-plane aws_resource whose account_id is not the AWS scope's account
// is quarantined the same way. An undecodable aws_resource missing
// resource_type is quarantined as input_invalid, and when valid sibling
// findings are present it cannot be attributed to Inspector2 specifically.
// When a generation has quarantined facts and no decoded security or
// control-plane evidence, even if unrelated non-security facts or an
// inspector2 posture-truncated warning sit beside them, it does not count as
// empty, so finding retraction is skipped in the graph and the Postgres
// read-model stores on either multi-service or dedicated sliced scopes (a cut
// posture read is the posture exception below). A warning covers its service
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
// quarantined (a posture fact, an aws_inspector2_account control-plane resource,
// or a warning or finding naming inspector2), so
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
// When [Handler.IncidentCorrelation] is wired, the handler re-resolves
// TRIGGERED_BY_FINDING for the GuardDuty and Security Hub findings it just
// wrote (#12857), so a finding that lands after its PagerDuty incident
// still links. A correlation failure fails the work item.
//
// An inspector2 warning with attributes.effect posture-truncated
// (eshu-hq/eshu#12540) reports a cut Inspector2 posture read. The same effect
// on another service's warning is an ordinary loader failure that covers that
// service. The inspector2 warning covers no finding service and so changes no
// finding retraction: a generation holding only that warning (with no
// quarantined facts) retracts findings like an empty one, on any slice too; if
// quarantined facts sit beside it with no decoded security or control-plane
// evidence, finding retraction is skipped. The pass still replaces the
// posture set with the rows in the generation — the rows the cut read emitted
// and the rows the collector host carried forward — unless no decoded
// Inspector2 posture, control-plane resource, or non-truncation warning sits
// beside quarantined Inspector2 posture or control-plane evidence, in which
// case postures stay untouched.
//
// Live aws_service_attempt facts (eshu-hq/eshu#12522) provide additive
// positive coverage evidence without disabling absent-service retraction
// (#12526/#12531) or changing dedicated-slice vs whole-scope Postgres prune
// parity (#12543). Only outcome "succeeded" for a finding service (guardduty,
// securityhub, or inspector2; legacy "inspector" counts as inspector2; config
// and health are excluded from positive attempt coverage) matching the scope's
// account and slice adds that service to observed finding coverage (and covers
// Inspector2 postures), letting zero-finding, zero-detector generations
// retract cleanly. Failed, degraded, malformed/quarantined, tombstoned, or
// foreign-account attempts add no coverage of their own and alone neither
// trigger the projector nor retract prior findings or postures. Conflicting
// attempts (succeeded plus failed/degraded for the same service) still
// schedule a pass through the succeeded envelope (the projector evaluates one
// envelope at a time), while the reducer cancels the conflict fail-closed so
// it adds no coverage and retracts neither prior findings nor postures.
// Existing #12520 covering warnings, control-plane resources, and
// finding/posture facts in the same generation still apply their normal
// coverage rules. Non-finding
// attempts (such as ec2, s3, or trustedadvisor) and attempts for another
// dedicated slice are skipped before strict decode.
//
// Delegated-admin cloud_security_finding admission (eshu-hq/eshu#13074):
// on AWS-shaped scopes, cloud_security_finding payloads whose account_id
// differs from the scope's account are admitted only when all three hold:
// the scope account is present in [Handler.DelegatedAdminAccounts] (default-deny
// when nil or empty, wired in cmd/reducer from ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS),
// provider is "aws" (case-insensitive), and account_id is a canonical 12-digit
// non-zero decimal AWS account ID. Any other foreign finding quarantines as
// input_invalid on account_id with zero writes, and posture, Trusted Advisor,
// control-plane aws_resource, aws_warning, and aws_service_attempt
// foreign-account quarantines remain strict. ComputeUID partitions AWS findings
// by payload account and region so admin-emitted and member-emitted copies
// coalesce onto one :CloudSecurityFinding node with per-(scope_id,
// source_service) contributions in source_contributions_json and contributing
// scopes in scope_ids.
//
// Trust boundary for delegated-admin findings: admission is gated by the
// operator-configured default-deny allowlist [Handler.DelegatedAdminAccounts]
// (populated at reducer startup from ESHU_AWS_DELEGATED_ADMIN_ACCOUNTS) in
// addition to canonical 12-digit account validation and provider=aws matching.
// Unlisted AWS scopes retain strict foreign-account quarantine; revoking a
// delegated-admin account is an environment edit plus reducer restart. The
// recorded residual risk is that a compromised collector operating in an
// operator-listed admin account can still fabricate member findings, bounded
// to that scope's Postgres rows and graph contributions and never resolving
// edges into another account's resources.
//
// Tenant and correlation invariant: a :CloudResource AFFECTS edge forms only
// when resource.account_id == finding.account_id and the resource sits in that
// account's AWS scope partition (empty scope, the intent scope, or an
// AWS-shaped scope whose account equals finding.account_id; non-AWS intent
// scopes retain strict scope equality). A third account's resource never
// matches, and a retracting scope removes only its own contributions without
// deleting another scope's contribution or a node that retains one. Member
// accounts without their own activation have no :CloudResource nodes; their
// findings materialize edge-less with unresolved anchors counted, and no
// placeholder resource node is ever fabricated.
//
// Postgres FindingStore scope semantics: cloud_vulnerability_findings keys on
// (scope_id, provider, source_service, dedup_key) with account_id as a plain
// column and prunes strictly by scope_id. Delegated findings persist under the
// emitting admin scope_id with the member's true account_id: admin-scope
// grantees see member findings under their true account_id, member-scope
// grantees do not (accepted v1 semantics; a member without activation has no
// scope to grant), and an admin prune cannot reach member-scope rows.
package finding
