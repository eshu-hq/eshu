// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package divergence

import "context"

// MemberRow is one fingerprinted function nominated for drift verification,
// with its decoded shingle set and the member fields the suppression rules
// read. TokenCount below querycodedivergence.TokenFloor drops the pair.
type MemberRow struct {
	EntityID     string
	EntityName   string
	EntityType   string
	RelativePath string
	Language     string
	StartLine    int
	EndLine      int
	TokenCount   int
	Shingles     []uint64
	FPExact      string
	FPRenamed    string
}

// CandidatePair is one LSH-nominated pair: two members sharing SharedBands
// LSH bands, nominated for exact-Jaccard verification.
type CandidatePair struct {
	A           MemberRow
	B           MemberRow
	SharedBands int
}

// CandidateStats carries the loader-side pipeline filter counts for one
// repo: rows that never became candidate pairs. They merge into the
// generation suppression totals so no filtering is silent.
type CandidateStats struct {
	// BudgetExhausted lists entity IDs with more partners than
	// MaxCandidatesPerEntity: only their top-K pairs verified.
	BudgetExhausted []string
	// BelowFloor counts fingerprinted rows under the token floor.
	BelowFloor int
	// NoShingles counts full-tier rows with no persisted shingle set
	// (pre-#6837 payloads).
	NoShingles int
	// EqualityDuplicates counts band pairs excluded as equality findings
	// (shared fp_exact or fp_renamed): the #6836 read surface owns them.
	EqualityDuplicates int
	// SkippedBuckets counts band buckets the nomination skipped for
	// exceeding MaxBandBucketSize (#7228).
	SkippedBuckets int
	// MaxBucketSize is the largest band bucket seen for the repo,
	// skipped or not: the 3AM signal for how close the repo came to
	// the quadratic cliff.
	MaxBucketSize int
	// PairsConsidered counts nominated pairs before per-entity budget
	// ranking: the denominator the kept pairs were cut from.
	PairsConsidered int
}

// CandidatePage is one loader result for a repo: the within-budget pairs
// plus the pipeline filter stats.
type CandidatePage struct {
	Pairs []CandidatePair
	Stats CandidateStats
}

// CandidateLoader supplies the LSH-nominated candidate pairs for one repo.
// The loader enforces the token floor, the shingle presence, the equality
// ownership exclusion, and the per-entity candidate budget in SQL; the
// handler verifies, suppresses, and publishes what the loader returns.
type CandidateLoader interface {
	LoadCandidates(ctx context.Context, repoID string) (CandidatePage, error)
}
