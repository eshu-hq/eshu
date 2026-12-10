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
// network_timeout, and has no own fact in that region or in aws-global.
// access_denied, permission_denied, not_found, and loader_error never carry,
// so retraction still happens for them.
//
// Carrier.Carry asks a Store for the scope's newest pending-or-active
// generation other than the claim's own, and for that generation's rows whose
// payload service key and region match a slice. Selectors names the service
// key per kind: service_kind, or source_service for the security-finding and
// vulnerability-posture kinds. Each row is rebound to the new generation
// through factenvelope.InternalFromSDKFact, so its fact_id follows the host
// formula. Payload, stable key, schema version, source reference,
// observed_at, and tombstone flag stay byte-identical. A row whose (kind,
// stable key) the claim already emitted is skipped. The host passes an Admit
// check backed by the live producer grants, so a row whose kind the
// component may no longer emit is not carried. With no predecessor nothing
// carries.
//
// The kind map in kinds.go is explicit and pinned against the fact-kind
// registry. Every kind collector-aws-cloud produces is either carried, with a
// schema-declared service key and region, or excluded with a reason.
// aws_warning is never carried. Kinds without a schema-declared service key
// (aws_relationship, the ssm_host kinds, aws_tag_observation) are excluded,
// and so are the account-global Trusted Advisor kinds, whose region is
// optional and nullable. A carried kind's schema must require a non-null
// region.
//
// Result.StateWriter re-verifies the source inside the commit transaction,
// under the scope row lock. If the newest pending-or-active predecessor is no
// longer the generation the rows came from, the writer returns
// *SourceChangedError: errors.Is ErrSourceChanged, FailureClass
// aws_carry_forward_source_changed, not terminal. The whole commit rolls back
// and ClaimedService retries the claim, which re-plans against the new
// predecessor. A read failure returns *SourceReadError, also retryable.
//
// Operators see eshu_dp_aws_carry_forward_slices_total and
// eshu_dp_aws_carry_forward_facts_total by failure_class and outcome, the
// collector.aws_carry_forward span, and one "aws carry-forward slice decided"
// log record per slice that includes the oldest carried observed_at.
package awscarry
