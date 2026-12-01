// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"strings"
)

// MaxCrossScopeTargetingKeys caps each key dimension (digests, image_refs,
// repository_ids) stored on cross_scope_completion_events and fact_work_items
// (#11920). Any set or union exceeding this cap fails open to unbounded rather
// than growing Postgres arrays unboundedly.
const MaxCrossScopeTargetingKeys = 1024

const crossScopeTargetingKeyCapSQL = "1024"

var _ = [1]struct{}{}[MaxCrossScopeTargetingKeys-1024]

const crossScopeCompletionMergeOverflowExpr = `(
        cross_scope_completion_events.changed_keys_unbounded
        OR EXCLUDED.changed_keys_unbounded
        OR (SELECT count(DISTINCT k) FROM unnest(cross_scope_completion_events.changed_digests || EXCLUDED.changed_digests) AS k) > ` + crossScopeTargetingKeyCapSQL + `
        OR (SELECT count(DISTINCT k) FROM unnest(cross_scope_completion_events.changed_image_refs || EXCLUDED.changed_image_refs) AS k) > ` + crossScopeTargetingKeyCapSQL + `
        OR (SELECT count(DISTINCT k) FROM unnest(cross_scope_completion_events.changed_repository_ids || EXCLUDED.changed_repository_ids) AS k) > ` + crossScopeTargetingKeyCapSQL + `
    )`

// CrossScopeCompletionMergeKeysSQL is the shared Postgres ON CONFLICT DO UPDATE
// SET fragment that deduplicates and unions changed key arrays across coalesced
// cross_scope_completion_events rows, failing open to changed_keys_unbounded
// with empty arrays whenever either side is unbounded or any merged dimension
// exceeds MaxCrossScopeTargetingKeys (#11920).
const CrossScopeCompletionMergeKeysSQL = `targeting_merge_epoch = cross_scope_completion_events.targeting_merge_epoch + 1,
    changed_keys_unbounded = ` + crossScopeCompletionMergeOverflowExpr + `,
    changed_digests = CASE
        WHEN ` + crossScopeCompletionMergeOverflowExpr + ` THEN '{}'::text[]
        ELSE ARRAY(SELECT DISTINCT k FROM unnest(cross_scope_completion_events.changed_digests || EXCLUDED.changed_digests) AS k ORDER BY k)
    END,
    changed_image_refs = CASE
        WHEN ` + crossScopeCompletionMergeOverflowExpr + ` THEN '{}'::text[]
        ELSE ARRAY(SELECT DISTINCT k FROM unnest(cross_scope_completion_events.changed_image_refs || EXCLUDED.changed_image_refs) AS k ORDER BY k)
    END,
    changed_repository_ids = CASE
        WHEN ` + crossScopeCompletionMergeOverflowExpr + ` THEN '{}'::text[]
        ELSE ARRAY(SELECT DISTINCT k FROM unnest(cross_scope_completion_events.changed_repository_ids || EXCLUDED.changed_repository_ids) AS k ORDER BY k)
    END`

const gitRepositoryScopePrefixLower = "repository:"

// CrossScopeChangedKeys carries the normalized keys a producer pass changed
// for targeted cross-scope completion fanout (#11920). A nil pointer on Result
// fails open to unbounded.
type CrossScopeChangedKeys struct {
	Digests       []string
	ImageRefs     []string
	RepositoryIDs []string
	Unbounded     bool
}

// CrossScopeInterestMode controls how ReducerQueue.Ack persists consumer
// interest onto fact_work_items (#11920).
type CrossScopeInterestMode string

const (
	// CrossScopeInterestModeReplace replaces stored interest keys after a full
	// complete supply_chain_impact pass.
	CrossScopeInterestModeReplace CrossScopeInterestMode = "replace"
	// CrossScopeInterestModeUnion atomically unions new keys into existing
	// stored interest keys after a #9779 scoped complete pass.
	CrossScopeInterestModeUnion CrossScopeInterestMode = "union"
)

// CrossScopeInterest carries the normalized producer-join keys a consumer pass
// observed so FanoutCrossScopeCompletionQuery can skip unaffected consumers
// (#11920).
type CrossScopeInterest struct {
	Mode             CrossScopeInterestMode
	Unbounded        bool
	ProducerRelevant bool
	Digests          []string
	ImageRefs        []string
	RepositoryIDs    []string
}

// NormalizeCrossScopeKeys trims, lowercases, deduplicates, and sorts targeting
// keys. It always returns a non-nil slice so Postgres TEXT[] NOT NULL binds
// cleanly as '{}'.
func NormalizeCrossScopeKeys(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		normalized := strings.ToLower(strings.TrimSpace(raw))
		if normalized == "" {
			continue
		}
		out = append(out, normalized)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		return []string{}
	}
	return out
}

// NormalizeCrossScopeRepositoryIDs trims, lowercases, strips any leading
// "repository:" scope prefix (when followed by a non-empty repository id),
// deduplicates, and sorts repository targeting keys so producer repository_ids,
// producer scope_ids, and consumer repository filters always intersect.
func NormalizeCrossScopeRepositoryIDs(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		normalized := strings.ToLower(strings.TrimSpace(raw))
		if normalized == "" {
			continue
		}
		if strings.HasPrefix(normalized, gitRepositoryScopePrefixLower) {
			if bare := strings.TrimSpace(strings.TrimPrefix(normalized, gitRepositoryScopePrefixLower)); bare != "" {
				normalized = bare
			}
		}
		out = append(out, normalized)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		return []string{}
	}
	return out
}

// BuildCrossScopeChangedKeys normalizes and caps one producer's changed keys,
// failing open to unbounded with empty arrays if unbounded is set or any
// dimension exceeds MaxCrossScopeTargetingKeys.
func BuildCrossScopeChangedKeys(
	digests []string,
	imageRefs []string,
	repositoryIDs []string,
	unbounded bool,
) *CrossScopeChangedKeys {
	if unbounded {
		return &CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     true,
		}
	}
	normDigests := NormalizeCrossScopeKeys(digests)
	normImageRefs := NormalizeCrossScopeKeys(imageRefs)
	normRepos := NormalizeCrossScopeRepositoryIDs(repositoryIDs)
	if len(normDigests) > MaxCrossScopeTargetingKeys ||
		len(normImageRefs) > MaxCrossScopeTargetingKeys ||
		len(normRepos) > MaxCrossScopeTargetingKeys {
		return &CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     true,
		}
	}
	return &CrossScopeChangedKeys{
		Digests:       normDigests,
		ImageRefs:     normImageRefs,
		RepositoryIDs: normRepos,
		Unbounded:     false,
	}
}

// MergeCrossScopeChangedKeys unions changed keys across a batch of emitting
// producer items. Any nil or unbounded entry (or any merged dimension above
// MaxCrossScopeTargetingKeys) fails open to unbounded with empty arrays.
func MergeCrossScopeChangedKeys(items []*CrossScopeChangedKeys) CrossScopeChangedKeys {
	if len(items) == 0 {
		return CrossScopeChangedKeys{
			Digests:       []string{},
			ImageRefs:     []string{},
			RepositoryIDs: []string{},
			Unbounded:     false,
		}
	}
	var digests, imageRefs, repos []string
	for _, item := range items {
		if item == nil || item.Unbounded {
			return CrossScopeChangedKeys{
				Digests:       []string{},
				ImageRefs:     []string{},
				RepositoryIDs: []string{},
				Unbounded:     true,
			}
		}
		digests = append(digests, item.Digests...)
		imageRefs = append(imageRefs, item.ImageRefs...)
		repos = append(repos, item.RepositoryIDs...)
	}
	return *BuildCrossScopeChangedKeys(digests, imageRefs, repos, false)
}

// BuildCrossScopeInterest normalizes and caps one consumer pass's interest
// keys, failing open to unbounded when unbounded is set or any dimension
// exceeds MaxCrossScopeTargetingKeys.
func BuildCrossScopeInterest(
	mode CrossScopeInterestMode,
	digests []string,
	imageRefs []string,
	repositoryIDs []string,
	unbounded bool,
) *CrossScopeInterest {
	if mode != CrossScopeInterestModeUnion {
		mode = CrossScopeInterestModeReplace
	}
	if unbounded {
		return &CrossScopeInterest{
			Mode:             mode,
			Unbounded:        true,
			ProducerRelevant: true,
			Digests:          []string{},
			ImageRefs:        []string{},
			RepositoryIDs:    []string{},
		}
	}
	normDigests := NormalizeCrossScopeKeys(digests)
	normImageRefs := NormalizeCrossScopeKeys(imageRefs)
	normRepos := NormalizeCrossScopeRepositoryIDs(repositoryIDs)
	if len(normDigests) > MaxCrossScopeTargetingKeys ||
		len(normImageRefs) > MaxCrossScopeTargetingKeys ||
		len(normRepos) > MaxCrossScopeTargetingKeys {
		return &CrossScopeInterest{
			Mode:             mode,
			Unbounded:        true,
			ProducerRelevant: true,
			Digests:          []string{},
			ImageRefs:        []string{},
			RepositoryIDs:    []string{},
		}
	}
	return &CrossScopeInterest{
		Mode:             mode,
		Unbounded:        false,
		ProducerRelevant: len(normDigests)+len(normImageRefs)+len(normRepos) > 0,
		Digests:          normDigests,
		ImageRefs:        normImageRefs,
		RepositoryIDs:    normRepos,
	}
}
