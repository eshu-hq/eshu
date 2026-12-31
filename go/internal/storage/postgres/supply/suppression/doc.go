// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package suppression owns the Postgres persistence store for operator
// vulnerability suppressions.
//
// [VulnerabilitySuppressionStore] atomically merges one validated
// vulnerability.suppression payload into the latest pending, active, or failed
// operator generation under a FOR UPDATE lock on the singleton
// operator:vulnerability_suppressions scope, writes the complete immutable
// suppression set through facts/streaming, and enqueues projector work in the
// same transaction. Identical upserts against a non-failed generation commit as
// a no-op with Changed=false; retries after a failed latest generation create a
// recoverable successor generation.
//
// This package is a storage leaf: it imports only Postgres leaf packages
// (db, facts/payload, facts/streaming, queue/projector), facts, and
// sdk/go/factschema, and never imports the parent storage/postgres package.
package suppression
