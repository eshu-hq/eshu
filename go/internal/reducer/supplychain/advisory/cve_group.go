// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// SeverityObservation returns the observation whose severity the product path
// reports, given the representative that names the finding. The product path
// reads one row, and the representative is chosen by source rank alone; the CVE
// List ranks above NVD, so an unscored cve_list row would otherwise hide NVD's
// score (eshu-hq/eshu#10717). This mirrors the package path's severity
// fallback: a source-reported score beats a vector-derived score, which beats a
// label, and source rank orders observations within one tier. A withdrawn or
// rejected record lends no severity, so a group whose every record is retracted
// returns its representative with the score, vector, and label blanked (a
// record's superseded copies are reduced away first, so a stale live copy never
// outvotes a newer retracted one, #10764): the
// finding keeps its identity and evidence ids but reports no severity, the same
// outcome the package path reaches. Identity never reads this row: the
// finding's advisory id, dates, and key stay the representative's. With no
// better-tiered observation the representative itself is returned, so a group
// whose ranked row already carries the best severity is unchanged.
func (g SupplyChainCVEGroup) SeverityObservation(representative supplychainmodel.ImpactCVE) supplychainmodel.ImpactCVE {
	// Newest copy first, as baseSupplyChainImpactFinding does for the package
	// path and the retraction read does for this group: a superseded live copy
	// of a record whose newest copy is withdrawn or Rejected must not lend its
	// severity. The reduction is idempotent and allocation-free when no record
	// has two copies and the group holds four records or fewer, which is
	// every typical group (one record per source); a larger group pays one
	// key set to find out.
	observations, _ := NewestCopyAdvisoryInputs(g.Observations, nil)
	best := representative
	bestTier := observationSeverityTier(representative)
	bestRank := observationSourceRank(representative)
	if !slices.ContainsFunc(observations, func(o supplychainmodel.ImpactCVE) bool {
		return o.FactID == representative.FactID
	}) {
		// The ranked representative is a superseded copy: it still names the
		// finding, but it earns no severity or tier of its own, exactly as a
		// retracted representative earns none.
		best.CVSSScore, best.CVSSVector, best.SeverityLabel = 0, "", ""
		bestTier = 4
	}
	for _, observation := range observations {
		if advisoryRetractionCode(observation.Status, observation.WithdrawnAt) != "" {
			continue
		}
		tier := observationSeverityTier(observation)
		if tier > bestTier {
			continue
		}
		rank := observationSourceRank(observation)
		if tier < bestTier || rank < bestRank || (rank == bestRank && observation.FactID < best.FactID) {
			best, bestTier, bestRank = observation, tier, rank
		}
	}
	if advisoryRetractionCode(best.Status, best.WithdrawnAt) != "" {
		// Every observation is retracted, so the representative still names
		// the finding but lends no severity: a rejected record's CVSS must not
		// score (eshu-hq/eshu#10764). FactID and every identity field stay, so
		// the finding id and evidence fact ids do not move.
		best.CVSSScore, best.CVSSVector, best.SeverityLabel = 0, "", ""
	}
	return best
}

// NativeObservations returns the group without its upstream copies. It returns
// the group unchanged, without allocating, when it holds no copy.
func (g SupplyChainCVEGroup) NativeObservations() SupplyChainCVEGroup {
	isCopy := func(cve supplychainmodel.ImpactCVE) bool { return cve.UpstreamCopy }
	if !slices.ContainsFunc(g.Observations, isCopy) {
		return g
	}
	g.Observations = slices.DeleteFunc(slices.Clone(g.Observations), isCopy)
	return g
}

// PublishObservation returns the observation that supplies the finding's
// publish triple (AdvisoryPublishedAt, AdvisoryUpdatedAt,
// AdvisoryPublishSource) for eshu-hq/eshu#13187. It walks the same
// source-priority ranking representative() uses
// (advisorySourcePriority("", classifyAdvisorySource(...))) with the same
// FactID tiebreak, but it skips withdrawn observations AND observations
// whose PublishedAt is empty or unparseable, so a higher-ranked row without
// a publish instant never blanks the finding's publish dates. When no
// non-withdrawn observation carries a parseable PublishedAt it falls back to
// the representative, so all-empty groups stay unparseable exactly as the
// current behavior reads them. It never moves finding identity, severity,
// fixed-version, or range selection: callers keep representative() for those.
func (g SupplyChainCVEGroup) PublishObservation() supplychainmodel.ImpactCVE {
	best := -1
	bestRank := 0
	for i, observation := range g.Observations {
		if strings.TrimSpace(observation.WithdrawnAt) != "" {
			continue
		}
		if _, ok := ParsePublishInstant(observation.PublishedAt); !ok {
			continue
		}
		rank := AdvisorySourcePriority("", version.ClassifyAdvisorySource(observation.Source, observation.AdvisoryID))
		if best < 0 || rank < bestRank ||
			(rank == bestRank && observation.FactID < g.Observations[best].FactID) {
			best = i
			bestRank = rank
		}
	}
	if best < 0 {
		return g.Representative()
	}
	return g.Observations[best]
}

// PublishObservationForScope returns the publish observation for one product's
// admitted origin on the CPE path: the highest-priority non-withdrawn
// observation with a parseable PublishedAt sharing the product's (ScopeID,
// GenerationID). The scope match is by origin, never by hardcoded source
// string, so whatever source emitted the admitted copy supplies the dates.
// It reports false when no origin observation carries a parseable instant, so
// the caller falls back to the group-wide publishObservation().
func (g SupplyChainCVEGroup) PublishObservationForScope(scope AdvisoryCopyScope) (supplychainmodel.ImpactCVE, bool) {
	best := -1
	bestRank := 0
	for i, observation := range g.Observations {
		if strings.TrimSpace(observation.WithdrawnAt) != "" {
			continue
		}
		if observation.ScopeID != scope.Scope || observation.GenerationID != scope.Generation {
			continue
		}
		if _, ok := ParsePublishInstant(observation.PublishedAt); !ok {
			continue
		}
		rank := AdvisorySourcePriority("", version.ClassifyAdvisorySource(observation.Source, observation.AdvisoryID))
		if best < 0 || rank < bestRank ||
			(rank == bestRank && observation.FactID < g.Observations[best].FactID) {
			best = i
			bestRank = rank
		}
	}
	if best < 0 {
		return supplychainmodel.ImpactCVE{}, false
	}
	return g.Observations[best], true
}
