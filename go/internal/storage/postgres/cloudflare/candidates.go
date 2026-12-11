// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"iter"
	"slices"
	"time"
)

// OriginCandidateFact represents one active-generation AWS or GCP origin,
// listener/rule, or security-group rule fact row loaded for Cloudflare origin
// correlation and origin-bypass evaluation. Every field is a value or an
// immutable string, so a copy of the struct shares no memory a caller can write.
type OriginCandidateFact struct {
	FactID       string
	ScopeID      string
	GenerationID string
	FactKind     string
	// Payload is the fact's JSON document text.
	Payload    string
	ObservedAt time.Time
}

// OriginCandidateFacts is an immutable list of OriginCandidateFact in load
// order. The store's cache hands one backing array to every caller, so no
// method exposes it: Len and All are the only reads, and All yields copies.
type OriginCandidateFacts struct {
	items []OriginCandidateFact
}

// NewOriginCandidateFacts returns a list holding its own copy of facts.
func NewOriginCandidateFacts(facts ...OriginCandidateFact) OriginCandidateFacts {
	return OriginCandidateFacts{items: slices.Clone(facts)}
}

// Len reports how many facts the list holds.
func (f OriginCandidateFacts) Len() int {
	return len(f.items)
}

// All yields every fact by value, in load order.
func (f OriginCandidateFacts) All() iter.Seq[OriginCandidateFact] {
	return slices.Values(f.items)
}

// OriginCandidateSet holds bounded active-generation origin candidate and
// attached security/listener facts plus truncation indicators distinguishing
// Step 1 origin-candidate overflow from Step 2 security-evidence overflow. It
// is an immutable snapshot, so copying it is cheap and safe.
type OriginCandidateSet struct {
	Facts                     OriginCandidateFacts
	Truncated                 bool
	CandidatesTruncated       bool
	SecurityEvidenceTruncated bool
}
