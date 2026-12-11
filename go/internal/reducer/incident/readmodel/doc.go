// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel projects committed PagerDuty incident_routing.* and
// incident.* scope generations into the indexed Postgres
// pagerduty_entities_current and incidents_current read models (migration 474,
// #12235).
//
// [Projector.Project] decodes every fact through the typed [schemadecode]
// seams, quarantines malformed payloads as input_invalid without dropping valid
// rows, joins incident.alert summaries onto their parent incident rows,
// materializes referenced teams, and delegates transactional batched upsert,
// tombstone delete, and complete-generation stale-row pruning to
// [pagerdutyentities.Store]. [Projector.ProbeScope] passes the #12436
// zero-refresh probe (prior rows and superseded generation) through to the
// store.
//
// Security invariant: no row carries integration_key, routing_key, webhook
// secrets, or responder phone/SMS/private email addresses.
package readmodel
