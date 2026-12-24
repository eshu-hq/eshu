// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package secrets implements the secrets/IAM and Vault inventory read routes
// behind /api/v0/secrets-iam/* and /api/v0/vault/inventory (#6642, #12264):
// Handler, its Mount method, the six list/summary route handlers, the
// Postgres-backed identity-trust-chain, privilege-posture-observation,
// secret-access-path, posture-gap, and vault-inventory stores, the
// Postgres-backed posture summary rollup, and the graph-backed S3
// external-principal grant-posture store.
//
// Handler gates every read on its own per-route capability
// (querycontract.CapabilityUnsupported) before touching a store, requires a
// scope or entity anchor on /api/v0/secrets-iam/* before issuing any query,
// and enforces the caller's scoped-token grant
// (querycontract.RepositoryAccessFilterFromContext) before dispatching to a
// store. Every list route over-fetches its bounded limit by one to report
// truncation, next_cursor, and canonical pagination.Metadata deterministically.
// Trust-chain and secret-access-path rows carry fingerprints, join keys,
// states, evidence IDs, and optional additive structural Vault names
// (cluster ID, namespace, mount path, role name, policy names, KV metadata
// path) resolved via a scope-bound join to vault_inventory_current. Raw IAM
// ARNs, ServiceAccount names, secret values, tokens, leases, and credentials
// never cross the wire. posture-summary stays counts-only.
//
// A failed store read answers a fixed message per route step and records the
// backend error on the handler span; the error text never reaches the
// response body (#7674). A stale or timed-out PostgreSQL reader answers the
// retryable 503 through querycontract.WriteGraphReadError, and a client
// cancel answers 499 with no span error.
//
// This package imports querycontract (profiles, envelopes, capability
// registration, HTTP helpers, read ports, and repository-access filtering),
// tracing (the shared handler-span seam), and
// storage/postgres/facts/payload (exact-int64 fact payload decoding); it
// MUST NOT import the query
// root, or root would cycle back through its own compatibility aliases in
// secrets_alias.go, which import this package for the Handler type alias and
// the six Postgres/Graph store constructor forwarders cmd/api and
// the MCP satellite wiring still use. See README.md for the file layout
// and move evidence.
package secrets
