// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
)

// scopedSupplyChainImpactFilter derives the cross-scope evidence filter for
// one pass. A scoped pass derives it from the stamped envelopes and
// restricts its CVE and package arms to the stamp and its seeds; the
// until-stable loop then expands only along what the stamp reaches.
// Finding-row seeds join the package arms because their advisories may live
// cross-scope, so envelope derivation alone would miss them on the first
// round; the follow-up path never re-adds them (it only intersects), so the
// loop still terminates.
func (h SupplyChainImpactHandler) scopedSupplyChainImpactFilter(envelopes []facts.Envelope, scoped *evidence.ScopedSupplyChainImpactScope) evidence.SupplyChainImpactFactFilter {
	if scoped == nil {
		return evidence.SupplyChainImpactFilter(envelopes)
	}
	filter := restrictSupplyChainImpactFilter(
		evidence.SupplyChainImpactFilter(scopeSupplyChainImpactEnvelopes(envelopes, scoped)), scoped)
	filter.PackageIDs = finding.UnionSortedStrings(filter.PackageIDs, evidence.SetKeys(scoped.Packages))
	filter.PURLs = finding.UnionSortedStrings(filter.PURLs, evidence.SetKeys(scoped.Purls))
	return filter
}

// outOfStampActiveRowsSource reports whether one (scope, generation) holds
// active finding rows outside a stamped CVE set (#10415). The handler
// asserts it at runtime; a loader without it keeps the pre-fallback scoping
// behavior, so test doubles and legacy seams never fall back by accident.
type outOfStampActiveRowsSource interface {
	HasOutOfStampActiveSupplyChainImpactRows(ctx context.Context, scopeID, generationID string, cveIDs []string) (bool, error)
}

// scopedSupplyChainImpactFilterEnvelopes resolves one pass's re-derivation
// scope and the envelope subset its cross-scope filters derive from. A
// one-hop pass whose stamp names a bounded CVE set re-derives that set only
// (#9779). The scope carries the stamp and the package seeds; the subset is
// the stamped envelopes. The protected and static-only paths never scope:
// their authorization witnesses cover the whole static input set.
//
// The boolean reports the #10415 bounded full-pass fallback: the pass
// qualified for a scoped re-derivation but must reap rows outside the stamp
// (outOfStampReapRequired: a reap is due under the full-pass marker, or a row
// is re-keyed by the stamp's group change), so the pass runs full instead of
// leaving them to linger.
func (h SupplyChainImpactHandler) scopedSupplyChainImpactFilterEnvelopes(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
) (*evidence.ScopedSupplyChainImpactScope, []facts.Envelope, bool) {
	if cves := fanout.ScopedPassCVEIDsExported(intent); len(cves) > 0 && h.AuthorizedEvidenceLoader == nil && !h.authorizedStaticOnly {
		if scoped := h.scopeSupplyChainImpactPass(ctx, intent, envelopes, cves); scoped != nil {
			if h.outOfStampReapRequired(ctx, intent, cves) {
				return nil, envelopes, true
			}
			return scoped, scopeSupplyChainImpactEnvelopes(envelopes, scoped), false
		}
	}
	return nil, envelopes, false
}

// hasOutOfStampActiveSupplyChainImpactRows reports whether the bounded
// full-pass fallback must fire: the store holds an active finding row the
// stamp does not name. A loader without the seam keeps scoping (the
// production fact store implements it). A check error fails closed to full:
// an unreadable store must not pin a scoped pass that leaves out-of-stamp
// rows behind.
func (h SupplyChainImpactHandler) hasOutOfStampActiveSupplyChainImpactRows(ctx context.Context, intent reducercontract.Intent, cves []string) bool {
	source, ok := h.FactLoader.(outOfStampActiveRowsSource)
	if !ok || source == nil {
		return false
	}
	has, err := source.HasOutOfStampActiveSupplyChainImpactRows(ctx, intent.ScopeID, intent.GenerationID, cves)
	if err != nil {
		// Log the probe failure: the mode counter cannot tell an
		// error-fallback from a drift-fallback, so without this line a
		// fallback spike during a store incident reads as drift reap.
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "supply chain impact out-of-stamp probe failed; falling back to full",
				slog.String("scope_id", intent.ScopeID),
				slog.String("generation_id", intent.GenerationID),
				slog.String("error", err.Error()),
			)
		}
		return true
	}
	return has
}

// scopeSupplyChainImpactPass resolves one pass's re-derivation scope: the
// stamp plus the finding-row seeds. A loader without the seed seam, a failed
// seed read, or an empty seed set all run the pass full: scoping is an
// optimization, and it must never fail a pass or starve it of evidence.
func (h SupplyChainImpactHandler) scopeSupplyChainImpactPass(
	ctx context.Context,
	intent reducercontract.Intent,
	scopeEnvelopes []facts.Envelope,
	stamp []string,
) *evidence.ScopedSupplyChainImpactScope {
	var seeds []evidence.ScopedFindingPackage
	if source, ok := h.FactLoader.(evidence.ScopedFindingPackageSource); ok && source != nil {
		rows, err := source.ListScopedSupplyChainImpactFindingPackages(ctx, intent.ScopeID, intent.GenerationID, stamp)
		if err != nil {
			// The pass runs full, which is correct but loses the scoping, so
			// the failure is logged: a supports table that is not ready
			// (#11197) would otherwise read as a quiet drop in scoped passes.
			if h.Logger != nil {
				h.Logger.WarnContext(ctx, "supply chain impact scoped seed read failed; running the pass full",
					slog.String("scope_id", intent.ScopeID),
					slog.String("generation_id", intent.GenerationID),
					slog.Bool("supports_not_ready", errors.As(err, new(*finding.SupplyChainImpactSupportsNotReadyError))),
					slog.String("error", err.Error()),
				)
			}
			return nil
		}
		seeds = rows
	}
	scope, ok := evidence.SeedScopedSupplyChainImpactScope(scopeEnvelopes, seeds, stamp)
	if !ok {
		return nil
	}
	return scope
}

// scopeSupplyChainImpactEnvelopes selects the envelopes a scoped pass derives
// its evidence filters from: stamped advisories and signals, advisories an
// upstream key joins to the stamp, envelopes naming a seeded package,
// manifest content for seeded names, and envelopes with no CVE or package
// linkage, which cannot be attributed to a change and stay. Everything else
// belongs to findings this pass does not re-derive.
func scopeSupplyChainImpactEnvelopes(envelopes []facts.Envelope, scope *evidence.ScopedSupplyChainImpactScope) []facts.Envelope {
	stampSet := make(map[string]struct{}, len(scope.Cves))
	for _, id := range scope.Cves {
		stampSet[id] = struct{}{}
	}
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		if scopedEnvelopeIncluded(envelope, scope, stampSet) {
			out = append(out, envelope)
		}
	}
	return out
}

// scopedEnvelopeIncluded is the per-envelope rule behind
// scopeSupplyChainImpactEnvelopes.
func scopedEnvelopeIncluded(envelope facts.Envelope, scope *evidence.ScopedSupplyChainImpactScope, stampSet map[string]struct{}) bool {
	switch envelope.FactKind {
	case chain.VulnerabilityCVEFactKind,
		chain.VulnerabilityAffectedPackageFactKind,
		chain.VulnerabilityAffectedProductFactKind:
		return evidence.StampReachesAdvisory(envelope.Payload, stampSet) ||
			evidence.ScopedAdvisoryLinked(scope, envelope.Payload)
	case chain.VulnerabilityGoCallReachabilityFactKind:
		_, ok := stampSet[payloadcore.PayloadStr(envelope.Payload, "osv_id")]
		return ok
	case facts.SecurityAlertRepositoryAlertFactKind:
		for _, id := range payloadcore.PayloadStrings(envelope.Payload, "cve_id", "cve_ids") {
			if _, ok := stampSet[id]; ok {
				return true
			}
		}
		return scopedEnvelopePackageLinked(envelope, scope)
	case chain.VulnerabilityEPSSScoreFactKind,
		chain.VulnerabilityKnownExploitedFactKind:
		_, ok := stampSet[suppress.SupplyChainCVEID(envelope.Payload)]
		return ok
	case chain.VulnerabilitySuppressionFactKind:
		if scopeMap := payloadcore.PayloadMap(envelope.Payload, "scope"); scopeMap != nil {
			if _, ok := stampSet[payloadcore.PayloadStr(scopeMap, "cve_id")]; ok {
				return true
			}
		}
		return scopedEnvelopePackageLinked(envelope, scope)
	case factload.FactKindContentEntity:
		// The scope's own manifest evidence stays: the manifest-load filter
		// derivation ignores this kind (it reads affected-package and
		// security-alert envelopes only), so keeping these rows cannot widen
		// the name list, and the consumption joins need them.
		return true
	default:
		if len(scopedEnvelopePackageKeys(envelope)) == 0 && len(scopedEnvelopePURLs(envelope)) == 0 {
			return true
		}
		return scopedEnvelopePackageLinked(envelope, scope)
	}
}

// scopedEnvelopePackageLinked reports whether an envelope names a seeded package.
func scopedEnvelopePackageLinked(envelope facts.Envelope, scope *evidence.ScopedSupplyChainImpactScope) bool {
	for _, key := range scopedEnvelopePackageKeys(envelope) {
		if _, ok := scope.Packages[key]; ok {
			return true
		}
	}
	for _, purl := range scopedEnvelopePURLs(envelope) {
		if _, ok := scope.Purls[purl]; ok {
			return true
		}
	}
	return false
}

// scopedEnvelopePackageKeys mirrors the active filter's package arms, so the
// subset keeps exactly the envelopes the full filter would attribute to the
// seeded packages.
func scopedEnvelopePackageKeys(envelope facts.Envelope) []string {
	var out []string
	switch envelope.FactKind {
	case chain.VulnerabilityAffectedPackageFactKind:
		out = append(out, advisory.CanonicalSupplyChainAffectedPackageID(
			payloadcore.PayloadStr(envelope.Payload, "package_id"),
			payloadcore.PayloadStr(envelope.Payload, "purl")))
	case chain.PackageRegistryPackageFactKind,
		correlation.PackageConsumptionFactKind,
		chain.VulnerabilityGoModuleEvidenceFactKind:
		out = append(out, payloadcore.PayloadStr(envelope.Payload, "package_id"))
	case chain.SBOMComponentFactKind:
		out = append(out, advisory.CanonicalSupplyChainAffectedPackageID(
			payloadcore.PayloadStr(envelope.Payload, "package_id"),
			payloadcore.PayloadStr(envelope.Payload, "purl")))
	case chain.VulnerabilitySuppressionFactKind:
		if scopeMap := payloadcore.PayloadMap(envelope.Payload, "scope"); scopeMap != nil {
			out = append(out, payloadcore.PayloadStr(scopeMap, "package_id"))
		}
	case facts.SecurityAlertRepositoryAlertFactKind:
		out = append(out, payloadcore.PayloadStr(envelope.Payload, "package_id"))
	}
	kept := out[:0]
	for _, id := range out {
		if id != "" {
			kept = append(kept, id)
		}
	}
	return kept
}

// scopedEnvelopePURLs mirrors the active filter's purl arm.
func scopedEnvelopePURLs(envelope facts.Envelope) []string {
	var out []string
	switch envelope.FactKind {
	case chain.VulnerabilityAffectedPackageFactKind,
		chain.SBOMComponentFactKind:
		out = append(out, payloadcore.PayloadStr(envelope.Payload, "purl"))
	case chain.VulnerabilitySuppressionFactKind:
		if scopeMap := payloadcore.PayloadMap(envelope.Payload, "scope"); scopeMap != nil {
			out = append(out, payloadcore.PayloadStr(scopeMap, "purl"))
		}
	}
	kept := out[:0]
	for _, purl := range out {
		if purl != "" {
			kept = append(kept, purl)
		}
	}
	return kept
}

// restrictSupplyChainImpactFilter narrows a derived evidence filter to a
// scoped pass: CVE-bearing arms intersect the stamp, package-bearing arms
// intersect the seeds, and the upstream arm keeps only seeded group keys.
// It intersects in place: every caller hands it a freshly derived filter,
// so no retained backing array is ever shared.
// Arms without CVE or package linkage stay, because they cannot be
// attributed to a change; the differential proves the attribution complete.
// It never adds values, so a follow-up it empties ends the until-stable loop
// instead of spinning on re-requested seeds: callers union the finding-row
// seeds into the initial filter only.
func restrictSupplyChainImpactFilter(filter evidence.SupplyChainImpactFactFilter, scope *evidence.ScopedSupplyChainImpactScope) evidence.SupplyChainImpactFactFilter {
	stampSet := make(map[string]struct{}, len(scope.Cves))
	for _, id := range scope.Cves {
		stampSet[id] = struct{}{}
	}
	intersect := func(values []string, set map[string]struct{}) []string {
		kept := values[:0]
		for _, value := range values {
			if _, ok := set[value]; ok {
				kept = append(kept, value)
			}
		}
		return kept
	}
	filter.CVEIDs = intersect(filter.CVEIDs, stampSet)
	filter.UpstreamCVEIDs = intersect(filter.UpstreamCVEIDs, scope.Upstream)
	filter.PackageIDs = intersect(filter.PackageIDs, scope.Packages)
	filter.SeedPackageIDs = intersect(filter.SeedPackageIDs, scope.Packages)
	filter.PURLs = intersect(filter.PURLs, scope.Purls)
	filter.SeedPURLs = intersect(filter.SeedPURLs, scope.Purls)
	filter.AdvisoryIDs = intersect(filter.AdvisoryIDs, scope.AdvisoryIDs)
	return filter
}

// emitScopedPassSignals records how one findings pass ran (#9779): one
// pass-total count by mode, once per pass that completes its evidence load,
// whatever the downstream stages do, so scoped and full stay comparable.
func (h SupplyChainImpactHandler) emitScopedPassSignals(ctx context.Context, intent reducercontract.Intent, loaded evidence.SupplyChainImpactLoadedEvidence) {
	h.countSupplyChainImpactPass(ctx, evidence.SupplyChainImpactPassMode(intent, loaded))
}

// mergeScopedPassSubSignals adds the #9779 re-derivation signals to a
// result's sub-signals: the stamped set size and the evidence envelopes a
// scoped pass loaded (zero on a full pass, so the series stays comparable).
func mergeScopedPassSubSignals(subSignals map[string]float64, loaded evidence.SupplyChainImpactLoadedEvidence) {
	subSignals["scoped_cve_count"] = float64(len(evidence.ScopedWriteCVEIDs(loaded)))
	if loaded.Scoped != nil {
		subSignals["scoped_evidence_envelopes"] = float64(loaded.EvidenceEnvelopeCount())
	} else {
		subSignals["scoped_evidence_envelopes"] = 0
	}
}
