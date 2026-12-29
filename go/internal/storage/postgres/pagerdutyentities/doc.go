// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pagerdutyentities persists current-state PagerDuty entities
// (services, business services, integrations, escalation policies, on-call
// schedules, team references, and service dependencies) into
// pagerduty_entities_current and operational incidents with triggering alert
// summaries into incidents_current (migration 474).
//
// [Store.ReplaceScopeGeneration] applies one committed scope generation across
// both tables in a single transaction under a per-scope advisory lock keyed
// via hashtextextended: it checks that the generation has not been superseded,
// upserts entities and incidents in 500-row UNNEST batches guarded
// by the generation-aware fence (within one generation: fencing_token,
// then observed_at; across generations: observed_at, then fencing_token,
// then generation_id bytewise), removes tombstoned rows under the same
// fence, and prunes absent rows only for complete generations.
//
// [Store.ProbeScope] is the #12436 zero-refresh probe: one statement with an
// EXISTS on each table's scope_id-leading index plus the scope's
// active_generation_id, which the reducer runs under the scope's conflict
// lease to decide whether an empty complete generation is superseded or has
// prior rows to prune.
//
// Security invariant: no column carries integration_key, routing_key, webhook
// secrets, phone numbers, SMS endpoints, or private email addresses.
package pagerdutyentities
