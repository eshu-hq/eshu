// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package routing builds the incident-routing materialization reducer
// intent from one immutable scope generation: when PagerDuty incident.record
// or a registered incident-routing source fact is present, it asks the reducer
// to compare declared, applied, and live routing and write
// IncidentRoutingEvidence graph truth. Root projector assembly owns lookup
// construction and lifetime, invocation order, queue writes, retries, and
// telemetry.
//
// When no candidate fact is present in a complete, non-first pagerduty or
// terraform_state generation that carries none of the zero-refresh blocker
// kinds (candidate kinds plus incident-context kinds), BuildReducerIntent
// falls back internally to a zero-refresh intent (#12436) with the same domain
// and entity key, an empty FactID, and a zero_refresh payload marker so the
// reducer can prune prior pagerduty_entities_current and incidents_current
// rows and retract graph evidence.
package routing
