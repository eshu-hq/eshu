// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codedivergence

// TokenFloor is the minimum token count a function needs to join a finding.
const TokenFloor = 50

// WrapperFamilyMinMembers is the smallest same-name, multi-package group
// that counts as an intentional parallel family.
const WrapperFamilyMinMembers = 5

// LargeBodyTokens marks bodies worth a zero-weight large_body signal reason.
const LargeBodyTokens = 200

// MaxMembersPerFinding caps the members serialized on a single finding.
const MaxMembersPerFinding = 50

// Kind is a divergence finding kind.
type Kind string

const (
	// KindExact groups members sharing one fp_exact hash.
	KindExact Kind = "parallel_implementation.exact"
	// KindRenamed groups members sharing one fp_renamed hash.
	KindRenamed Kind = "parallel_implementation.renamed"
	// KindDrifted groups pairs admitted by the reducer via Jaccard shingle similarity.
	KindDrifted Kind = "parallel_implementation.drifted"
)

// Suppression rule names, reported per rule so a quiet result stays
// distinguishable from a filtered one.
const (
	RuleBelowFloor      = "below_floor"
	RuleGenerated       = "generated_file"
	RuleVendored        = "vendored_path"
	RuleTestFile        = "test_file"
	RuleTrivialAccessor = "trivial_accessor"
	RuleWrapperFamily   = "wrapper_family"
)

// Member is one function in a divergence group or drifted pair.
type Member struct {
	EntityID     string
	EntityName   string
	EntityType   string
	RelativePath string
	Language     string
	StartLine    int
	EndLine      int
	TokenCount   int
}

// GroupStat is one phase-one grouping row: the fingerprint, its member
// count, and the max token count.
type GroupStat struct {
	Kind        Kind
	Fingerprint string
	Members     int
	Tokens      int
}

// DriftedRow is one active reducer_code_drifted_finding fact row.
type DriftedRow struct {
	FindingID   string
	Similarity  float64
	Threshold   float64
	SharedBands int
	Members     []Member
}
