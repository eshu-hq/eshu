// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package incidentfinding persists the incident_finding_keys side table
// (migration 507) behind the incident–security-finding bridge (#12857).
//
// [Store] implements the bridge's KeyStore port. The incident-side caller
// replaces one scope's current rows in one transaction: acquire a
// transaction-scoped advisory lock for the scope, fence against
// ingestion_scopes.active_generation_id, delete by scope_id, then upsert the
// fresh extracted keys. The finding-side caller probes by finding_key using a
// Postgres text[] array parameter, which the primary key serves. Rows carry
// the incident evidence (title, alert_key, summary, created_at) the
// finding-side re-match needs, so that path reads no fact payloads.
package incidentfinding
