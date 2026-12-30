// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package incident builds the incident-to-repository correlation reducer
// intent for one committed scope generation.
//
// When a scope generation carries Terraform state evidence or PagerDuty
// incident-routing evidence, [BuildIncidentCorrelationReducerIntent] emits one scope-keyed
// [projectorintent.ReducerIntent] for [reducer.DomainIncidentRepositoryCorrelation]
// anchored to the earliest candidate fact in original input order. The builder
// inspects fact kinds only and never decodes payloads or resolves repositories;
// the incident reducer owns durable backend-locator correlation.
//
// Incident routing: when PagerDuty incident.record
// or a registered incident-routing source fact is present, it asks the reducer
// to compare declared, applied, and live routing and write
// IncidentRoutingEvidence graph truth. Root projector assembly owns lookup
// construction and lifetime, invocation order, queue writes, retries, and
// telemetry.
//
// When no candidate fact is present in a complete, non-first pagerduty or
// terraform_state generation that carries none of the zero-refresh blocker
// kinds (candidate kinds plus incident-context kinds),
// BuildIncidentRoutingReducerIntent falls back internally to a zero-refresh intent (#12436) with the same domain
// and entity key, an empty FactID, and a zero_refresh payload marker so the
// reducer can prune prior pagerduty_entities_current and incidents_current
// rows and retract graph evidence.
package incident
