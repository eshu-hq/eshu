// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudflare implements the Cypher graph writer for
// DomainCloudflareResourceMaterialization, stamping Cloudflare resource and
// origin-bypass properties onto existing canonical :CloudResource nodes via
// MATCH-SET (guarded by graphowner.LockOnlyGate in cmd/reducer) and
// materializing or retracting closed-vocabulary FRONTED_BY and ROUTES_TO edges
// scoped by rel.scope_id and rel.evidence_source.
package cloudflare
