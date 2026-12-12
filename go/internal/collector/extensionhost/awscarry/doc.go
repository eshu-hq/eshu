// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package awscarry decides which predecessor AWS facts a component-extension
// claim carries into its new generation when an AWS service loader failed
// transiently (eshu-hq/eshu#12471).
//
// A multi-service AWS claim commits one generation for the whole scope. When
// one service's loader is throttled or times out, the satellite emits an
// aws_warning (warning_kind loader_failed, attributes.effect loader-failed)
// and no facts for that service. Without carry-forward the new generation
// supersedes the old one, and the reducer retracts that service's findings
// and resources as if they had vanished.
//
// DecideSlices reads the claim's own envelopes. It returns one Slice per
// (service_kind, region) whose warning decodes through
// factschema.DecodeAWSWarning, carries error_class throttled or
// network_timeout, and has no own fact in that region or in aws-global (or in
// any region when Slice.SoleLoader is true). Slice.SoleLoader is set when the
// warning's attributes.claim_regions is a non-empty JSON string array whose
// canonicalized distinct regions equal [warning.region] (eshu-hq/eshu#12482);
// missing, empty, malformed, multi-region, or mismatched claim_regions fail
// closed to false, and fixed-service kinds (trustedadvisor) intersect
// SoleLoader service-wide across regions so DecideSlices agrees with
// NonCarriedFailureObserver. Slice.ErrorCode keeps the warning's attributes.error_code
// for logs only. access_denied, permission_denied, not_found, and loader_error
// never carry, so retraction still happens for them.
//
// Carrier.Carry asks a Store for the scope's newest pending-or-active
// generation other than the claim's own, and for that generation's rows whose
// payload service key and region match a slice — or every predecessor row of
// that service regardless of payload region when Slice.SoleLoader is true
// (including cross-region Security Hub findings and Trusted Advisor checks and
// resources). Selectors names the service key per kind: service_kind,
// source_service for the security-finding and vulnerability-posture kinds, or
// a fixed service (trustedadvisor) for sole-loader-only kinds that carry no
// payload service key. Each row is rebound to the new generation
// through factenvelope.InternalFromSDKFact, so its fact_id follows the host
// formula. Payload, stable key, schema version, source reference,
// observed_at, and tombstone flag stay byte-identical. A row whose (kind,
// stable key) the claim already emitted is skipped. The host passes an Admit
// check backed by the live producer grants, so a row whose kind the
// component may no longer emit is not carried; a slice whose every row is
// denied is reported as OutcomeGrantDenied. An Admit error means the grants
// could not be read, and Carry returns *GrantReadError (FailureClass
// aws_carry_forward_grant_read, not terminal) rather than carrying nothing.
// With no predecessor nothing carries.
//
// Carry is bounded by age (CarrierConfig.MaxAge, default DefaultMaxAge 72h,
// operator range MinMaxAge through MaxMaxAge). After reading the source the
// Carrier takes the oldest observed_at among a slice's carryable rows, the
// rows that survive the own-fact and Admit checks, vulnerability posture rows
// aside. The slice expires when the host clock (CarrierConfig.Now) minus that
// time is strictly greater than MaxAge; exactly MaxAge still carries, and a
// zero observed_at expires because its age cannot be known. Those rows carry
// or expire together: an expired slice adds no facts, builds no marker, and
// arms no verification writer for itself, so its rows retract through the
// normal supersession path exactly as they do for access_denied, while its
// aws_warning stays. Posture rows are bounded one by one by their own
// observed_at, in a live slice as in a cut, so a row an earlier cut carried
// cannot expire a service that fails later. The bound applies to every
// carried class and never reads the provider error code. Carried rows keep
// their original observed_at, so a chain of failed claims is bounded by the
// first observation, not the latest carry. Expiry never sets TrustedDeletion
// and never refuses a claim. If expired slices
// hold more than half of the prior generation's collector rows, the #7926
// successor guard refuses the successor and the prior stays active; that is a
// known limit, pinned by a live test. NewCarrier rejects a non-positive
// MaxAge, so the bound cannot be disabled.
//
// The kind map in kinds.go is explicit and pinned against the fact-kind
// registry. Every kind collector-aws-cloud produces is either standard carried
// (with a payload service key and a schema-required non-null region),
// sole-loader-only carried (fixed service, carrying only when
// Slice.SoleLoader is true), or permanently excluded with a reason.
// aws_relationship is carried by its top-level service_kind, which its schema
// leaves to additionalProperties; it is the one named exception to the rule
// that the schema declares the service key. aws_warning is never carried.
// aws_tag_observation has no schema. The Trusted Advisor kinds
// (cloud_trusted_advisor_check, cloud_trusted_advisor_resource) carry the
// flagged resource's region or null and no loader service key, so they stay
// excluded on non-sole-loader claims and carry only when Slice.SoleLoader is
// true for trustedadvisor (eshu-hq/eshu#12482). The SSM host kinds
// (aws_ssm_host_application, aws_ssm_host_platform) are emitted by the live
// claim path under the opt-in ssm_host_inventory service and are excluded by
// design (eshu-hq/eshu#12586): reducer/ssmhost supersedes per host, so
// committed truth stands through a generation with no host rows and the host
// read model reports it unknown (stale once the committed capture ages past
// its bound), while a carried row would restate a host the claim did not
// admit. A throttled ssm_host_inventory discovery call still decides a slice,
// which reports no_source_rows or no_predecessor. NonCarriedServices and
// NonCarriedFailureObserver expose the non-carried service map
// (ssm_host_inventory regional, trustedadvisor account-global when not
// sole-loader) and stream observer sharing transientLoaderFailure so the
// destructive-successor guard can exclude only those failed slices' prior rows
// without weakening the guard for carried services (eshu-hq/eshu#12590). A
// sole-loader trustedadvisor warning is carried rather than non-carried, so
// NonCarriedFailureObserver skips it.
//
// A cut posture read (eshu-hq/eshu#12540) is a separate case. The collector
// keeps the vulnerability posture rows it read before a deadline, record
// budget, or error, and reports the cut as an aws_warning with warning_kind
// loader_failed and attributes.effect posture-truncated. DecidePostureCuts
// returns those (service_kind, region) pairs, except pairs a slice already
// covers. Only Inspector2 emits posture rows, so a cut names the canonical
// inspector2 service and a warning naming any other service makes none. A
// warning the finding reducer would not count for the claim's scope, one for
// another account or for a service the scope's dedicated slice does not cover,
// makes none either. DecideSlices has no such filter: it covers every
// service, not only finding services, and at worst carries rows the reducer
// would have retracted. For a cut only posture rows are read. A row the claim
// holds, by stable key or by the posture identity the finding reducer keys on,
// is skipped, and each row has its own age bound. The marker names the effect.
// The carry runs here rather than in the reducer so the graph and the Postgres
// posture store read one posture set.
//
// Result.StateWriter re-verifies the source inside the commit transaction,
// under the scope row lock. If the newest pending-or-active predecessor is no
// longer the generation the rows came from, the writer returns
// *SourceChangedError: errors.Is ErrSourceChanged, FailureClass
// aws_carry_forward_source_changed, not terminal. The whole commit rolls back
// and ClaimedService retries the claim, which re-plans against the new
// predecessor. A claim with both slices and cuts reads the source twice and
// returns the same error when the two reads name different predecessors. A
// read failure returns *SourceReadError, also retryable.
//
// Operators see eshu_dp_aws_carry_forward_slices_total and
// eshu_dp_aws_carry_forward_facts_total by failure_class and outcome
// (including expired), eshu_dp_aws_carry_forward_age_seconds, the
// collector.aws_carry_forward span, and one "aws carry-forward slice decided"
// log record per slice or cut with the outcome, error_code,
// carried_age_seconds, and max_age_seconds. A sole-loader slice adds
// sole_loader=true; a slice with rows past the bound adds expired_fact_count;
// a cut adds effect, expired_fact_count, and reemitted_fact_count. A carried
// or expired record whose age is unknown logs age_unknown=true in place of
// carried_age_seconds.
package awscarry
