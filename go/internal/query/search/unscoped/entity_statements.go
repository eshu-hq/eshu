// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

// EntityStatementSet is the shipped text of the bounded entity statements
// (the content_entities shape, entities.go), exported so the live
// plan-shape and differential proofs derive their statements from the
// constants production runs instead of copying them. The plain fields are
// the default set, which excludes lockfile rows through the migration 526
// partial-index predicate; the Full fields are the full-index set used
// for include_lockfiles=true (#12975).
type EntityStatementSet struct {
	// StepFirst and StepAfter are the key-ordered window statements for the
	// first window and for a window after a cursor.
	StepFirst, StepAfter string
	// TailFirst and TailAfter are the trigram tail statements.
	TailFirst, TailAfter string
	// UnorderedFirst is the trigram-first unordered statement (#12975).
	UnorderedFirst string
	// StepFirstFull and StepAfterFull are the full-index window statements.
	StepFirstFull, StepAfterFull string
	// TailFirstFull and TailAfterFull are the full-index tail statements.
	TailFirstFull, TailAfterFull string
	// UnorderedFirstFull is the full-index unordered statement.
	UnorderedFirstFull string
	// DisableIndexScan is the SET LOCAL the tail runs under.
	DisableIndexScan string
}

// EntityStatements returns the shipped entity statement text: the default
// non-lockfile set and the full-index set in one value.
func EntityStatements() EntityStatementSet {
	return EntityStatementSet{
		StepFirst:          entityStepFirstSQL,
		StepAfter:          entityStepAfterSQL,
		TailFirst:          entityTailFirstSQL,
		TailAfter:          entityTailAfterSQL,
		UnorderedFirst:     entityUnorderedSQL,
		StepFirstFull:      entityStepFirstFullSQL,
		StepAfterFull:      entityStepAfterFullSQL,
		TailFirstFull:      entityTailFirstFullSQL,
		TailAfterFull:      entityTailAfterFullSQL,
		UnorderedFirstFull: entityUnorderedFullSQL,
		DisableIndexScan:   disableIndexScanSQL,
	}
}
