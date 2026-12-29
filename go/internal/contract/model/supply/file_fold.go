// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// FileFoldSnapshot is the LSN-retryable snapshot seam of the parser-file
// reachability fold. A retryable read attempt (such as an LSN-fenced standby
// read falling back to primary on SQLSTATE 40001) clones the caller's fold,
// folds files into the clone, and replaces the caller's fold from the clone
// only when the attempt commits, so a retried attempt never double-folds.
//
// The fold's concrete type stays in the reach package: folding one file
// decodes its typed payload, which names fact envelopes that Layer 0 must
// not import. Storage threads the snapshot through this interface and
// appends files through its own storage-local adder seam; the reach package
// is the only implementation.
type FileFoldSnapshot interface {
	// Clone returns a deep copy of the fold that an attempt folds into
	// without mutating the caller's fold until the attempt commits.
	Clone() FileFoldSnapshot
	// ReplaceFrom overwrites the fold with other's state after a retryable
	// attempt commits. It is a no-op on a nil receiver, a nil other, or a
	// snapshot from another implementation.
	ReplaceFrom(other FileFoldSnapshot)
}
