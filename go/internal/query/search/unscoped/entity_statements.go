// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

// EntityStatementSet is the shipped text of the four bounded entity
// statements (the content_entities shape, entities.go), exported so the live plan-shape and differential proofs derive
// their statements from the constants production runs instead of copying them.
type EntityStatementSet struct {
	// StepFirst and StepAfter are the key-ordered window statements for the
	// first window and for a window after a cursor.
	StepFirst, StepAfter string
	// TailFirst and TailAfter are the trigram tail statements.
	TailFirst, TailAfter string
	// UnorderedFirst is the trigram-first unordered statement (#12975).
	UnorderedFirst string
	// DisableIndexScan is the SET LOCAL the tail runs under.
	DisableIndexScan string
}

// EntityStatements returns the default shipped entity statement text, which
// excludes lockfile rows through the migration 526 partial-index predicate.
func EntityStatements() EntityStatementSet {
	return EntityStatementSet{
		StepFirst:        entityStepFirstSQL,
		StepAfter:        entityStepAfterSQL,
		TailFirst:        entityTailFirstSQL,
		TailAfter:        entityTailAfterSQL,
		UnorderedFirst:   entityUnorderedSQL,
		DisableIndexScan: disableIndexScanSQL,
	}
}

// EntityStatementsFull returns the full-index entity statement text used for
// include_lockfiles=true (#12975).
func EntityStatementsFull() EntityStatementSet {
	return EntityStatementSet{
		StepFirst:        entityStepFirstFullSQL,
		StepAfter:        entityStepAfterFullSQL,
		TailFirst:        entityTailFirstFullSQL,
		TailAfter:        entityTailAfterFullSQL,
		UnorderedFirst:   entityUnorderedFullSQL,
		DisableIndexScan: disableIndexScanSQL,
	}
}
