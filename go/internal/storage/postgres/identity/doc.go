// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package identity owns the Postgres identity-subject store: the
// user-management schema for users, provider subjects, local credentials,
// MFA factors, invitations, break-glass windows, memberships, roles,
// sessions, service principals, and token metadata.
//
// IdentitySubjectStore applies the additive identity schema, bootstraps the
// hash-only first local owner, generates/selects/resets the sealed one-time
// bootstrap credential envelope, reopens first-run setup, and re-enrolls the
// bootstrap recovery-code MFA factor inside the caller's transaction. Writes
// take transaction-scoped advisory locks (fixed keys 3455/3456 and per-entity
// FNV-64a keys for role upserts and MFA resets) so concurrent bootstrap or
// reset attempts serialize instead of double-inserting.
//
// The package is a storage leaf: it imports only Postgres leaf helpers
// (db, scalars, tenant), the conformance capability catalog, and the
// standard library, and never imports storage/postgres root or upward
// reducer/projector/query packages. Root storage/postgres re-exports the
// public surface through aliases for existing callers.
package identity
