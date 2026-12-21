// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package security builds reducer intents for security-alert reconciliation,
// cloud security finding materialization, and AWS security-group node and
// reachability-edge materialization.
//
// Callers pass an immutable intent.FactLookup that root projector assembly owns
// for one already-validated scope generation. Root rejects stale or mismatched
// fact boundaries before constructing the lookup and retains ownership of
// dispatcher order, deterministic final sorting, queue writes, retries, and
// telemetry.
//
// Each single-intent builder emits at most one intent and anchors it to the
// earliest matching fact. BuildSecurityAlertReconciliationReducerIntents splits
// large multi-repository org-wide alert generations deterministically by sorted
// repository_id into bounded :part: intents so org-wide alert readback does not
// starve behind a monolithic scope pass (#12475), while single-repository,
// small multi-repository, and package-registry generations emit the single
// unpartitioned intent. Source-ref identity takes precedence over the collector
// fallback. Alert reconciliation accepts only provider-alert, provider code
// and secret scanning alert, and package-registry-package facts (scanning
// alerts ride partition 0 and never enter repository buckets, #12257), plus
// empty security_alert retirement generations carrying
// shard.RetirementFreshnessHint, which emit one unpartitioned intent marked
// with reducercontract.PayloadKeyScopeRetirement so the reducer purges retired
// scanning alert readmodels (#9071); finding materialization accepts finding,
// vulnerability posture, and Trusted Advisor facts, security and organization
// control-plane aws_resource facts, a live aws_warning that decodes, is for
// the scope's account, and names a covered service, a finding service or
// trustedadvisor (on a scope dedicated to one
// service, only that one), except a transient trustedadvisor warning,
// which covers nothing and schedules no pass, and a live succeeded
// aws_service_attempt that decodes, is for the scope's account, and names a
// finding service (guardduty, securityhub, or inspector2) covered by the
// scope's slice (#12522); the three security-group
// builders accept only
// AWS security-group-rule facts and share the
// aws_resource_materialization:<scope> readiness key. A missing accepted kind
// emits no intent. Payload admission remains reducer-owned, so a matching kind
// with malformed payload still schedules the existing downstream validation and
// retry path (and on partitioned generations is owned solely by partition 0).
// aws_warning and aws_service_attempt are the exceptions: an undecodable
// warning or attempt never triggers, because a pass scheduled on it would see
// no decoded coverage.
package security
