// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// The reducer fact owner probe (#11213) needs a plain db.Queryer. Transaction
// wrappers that reach reducer fact writers carry QueryFactOwners (implementing
// factwrite.OwnerProbeQueryer) in their owning packages: aws/drift,
// containerimage, serviceevidence, and supply/winners.
// TestEveryTransactionWrapperIsAFactOwnerWriteHandle in
// fact_owner_probe_handles_test.go continues to fail if a new root
// db.Transaction wrapper is added without being listed.
