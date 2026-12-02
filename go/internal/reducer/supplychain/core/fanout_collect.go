// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fanOutSBOMProductKeyChunk bounds how many CPE 2.3 (part:vendor:product) keys
// one FindSBOMProductHolderCandidates statement binds (#11743).
const fanOutSBOMProductKeyChunk = 100

// SBOMProductHolderCandidate is one active sbom.component identity outside the
// committing scope returned for NVD-to-SBOM arrival-order convergence (#11743).
type SBOMProductHolderCandidate struct {
	ScopeID string
	CPE     string
	Version string
	PURL    string
}

// SBOMProductHolderReader is the optional fan-out port that discovers active
// SBOM scopes holding sbom.component rows for canonical CPE 2.3
// (part:vendor:product) keys (#11743 Candidate 2b). The Postgres
// SupplyChainImpactFanOutStore implements it alongside SupplyChainImpactFanOut;
// a port without it keeps pre-#11743 finding-only fan-out behavior.
type SBOMProductHolderReader interface {
	FindSBOMProductHolderCandidates(ctx context.Context, ownScopeID string, productKeys []string) ([]SBOMProductHolderCandidate, error)
}

// withFanOutAffectedProducts attaches the committing pass's own-scope
// vulnerable, non-negated, non-unbounded-wildcard CPE 2.3 affected_product rows
// so fanOutHolders can discover previously converged SBOM scopes (#11743).
func withFanOutAffectedProducts(
	write SupplyChainImpactWriteResult,
	ownScopeID string,
	envelopes []facts.Envelope,
) SupplyChainImpactWriteResult {
	var eligible []supplychainmodel.AffectedProduct
	for _, env := range envelopes {
		if env.FactKind != chain.VulnerabilityAffectedProductFactKind {
			continue
		}
		if ownScopeID != "" && env.ScopeID != ownScopeID {
			continue
		}
		product, err := supplyChainAffectedProductFromEnvelope(env)
		if err != nil || !product.Vulnerable || product.Negated() {
			continue
		}
		parsed, ok := parseCPE23(product.Criteria)
		if !ok {
			continue
		}
		// Unbounded wildcards fail closed against versioned components
		// (#11098), so querying SBOM scopes for them would only waste work.
		if isCPEWildcard(parsed.version) && !affectedProductHasVersionBounds(product) {
			continue
		}
		eligible = append(eligible, product)
	}
	write.fanOutAffectedProducts = eligible
	return write
}

func cpe23ProductKey(p parsedCPE23) string {
	return strings.ToLower(p.part) + ":" + strings.ToLower(p.vendor) + ":" + strings.ToLower(p.product)
}

func sbomComponentFromProductHolderCandidate(c SBOMProductHolderCandidate) supplychainmodel.SBOMComponent {
	payloadVer := strings.TrimSpace(c.Version)
	purlVer := strings.TrimSpace(versionFromPURL(c.PURL))
	return supplychainmodel.SBOMComponent{
		CPE:            strings.TrimSpace(c.CPE),
		PURL:           strings.TrimSpace(c.PURL),
		Version:        payloadcore.FirstNonBlank(payloadVer, purlVer),
		PayloadVersion: payloadVer,
		PURLVersion:    purlVer,
	}
}

// componentProbesReachAffectedProduct reports whether an SBOM scope owning comp
// emits a ProductCriteria probe that loads product on its own pass (#11098,
// #11743). Keeping NVD-to-SBOM reopen aligned with SBOM-to-NVD probe coverage
// guarantees arrival-order symmetry and prevents spurious reopens for the two
// <= 4 probe-cap edge cases tracked on #11743.
func componentProbesReachAffectedProduct(comp supplychainmodel.SBOMComponent, product supplychainmodel.AffectedProduct) bool {
	criteria := strings.ToLower(strings.TrimSpace(product.Criteria))
	if criteria == "" {
		return false
	}
	if strings.ToLower(strings.TrimSpace(comp.CPE)) == criteria {
		return true
	}
	if ver, ok := sbomComponentEffectiveVersion(comp); !ok || ver == "" {
		return false
	}
	for _, probe := range cpe23WildcardProbes(comp.CPE) {
		if strings.ToLower(probe) == criteria {
			return true
		}
	}
	return false
}

// resolveSBOMProductHolders returns the SBOM-product holders owed by this
// claim: on a continuation drain it carries forward sbomRemaining so overflow
// scopes keep sentinel prefiltering and reopen semantics (#11743); on an
// initial claim it discovers matching SBOM scopes from the committing pass's
// own affected_product rows.
func (h SupplyChainImpactHandler) resolveSBOMProductHolders(
	ctx context.Context,
	span trace.Span,
	cause string,
	ownScopeID string,
	oneHop bool,
	lookupIDs []string,
	remaining []string,
	sbomRemaining []string,
	write SupplyChainImpactWriteResult,
	times *fanOutSiteTimes,
) ([]string, int, error) {
	if len(remaining) > 0 {
		return sbomRemaining, 0, nil
	}
	if oneHop && len(write.AffectedProductCVEIDs) == 0 {
		return nil, 0, nil
	}
	return h.collectSBOMProductHolders(ctx, span, cause, ownScopeID, lookupIDs, write.fanOutAffectedProducts, times)
}

// collectSBOMProductHolders discovers active SBOM scopes outside ownScopeID
// that carry an in-range, probe-reachable sbom.component for any affected
// product row belonging to lookupIDs (#11743 Candidate 2b). It returns the
// sorted matching scope IDs and the count of distinct product keys queried.
func (h SupplyChainImpactHandler) collectSBOMProductHolders(
	ctx context.Context,
	span trace.Span,
	cause string,
	ownScopeID string,
	lookupIDs []string,
	products []supplychainmodel.AffectedProduct,
	times *fanOutSiteTimes,
) ([]string, int, error) {
	if len(lookupIDs) == 0 || len(products) == 0 {
		return nil, 0, nil
	}
	reader, ok := h.FanOut.(SBOMProductHolderReader)
	if !ok || reader == nil {
		return nil, 0, nil
	}
	inLookup := make(map[string]struct{}, len(lookupIDs))
	for _, id := range lookupIDs {
		if id != "" {
			inLookup[id] = struct{}{}
		}
	}
	byKey := map[string][]supplychainmodel.AffectedProduct{}
	for _, prod := range products {
		if _, cveHit := inLookup[prod.CVEID]; !cveHit {
			continue
		}
		parsed, ok := parseCPE23(prod.Criteria)
		if !ok {
			continue
		}
		key := cpe23ProductKey(parsed)
		byKey[key] = append(byKey[key], prod)
	}
	if len(byKey) == 0 {
		return nil, 0, nil
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	matchedScopes := map[string]struct{}{}
	for _, chunk := range chunkStrings(keys, fanOutSBOMProductKeyChunk) {
		done := times.begin(telemetry.SupplyChainImpactFanOutSiteHolderReads)
		started := time.Now()
		candidates, err := reader.FindSBOMProductHolderCandidates(ctx, ownScopeID, chunk)
		h.observeFanOutRead(ctx, telemetry.FanOutReadKindHolders, time.Since(started), err)
		done()
		if err != nil {
			h.countFanOutRead(ctx, cause, err, telemetry.FanOutReadSiteHolders)
			span.RecordError(err)
			return nil, len(keys), fanOutError{fmt.Errorf("find sbom product holders: %w", err)}
		}
		for _, cand := range candidates {
			if cand.ScopeID == "" || cand.ScopeID == ownScopeID {
				continue
			}
			if _, already := matchedScopes[cand.ScopeID]; already {
				continue
			}
			parsed, ok := parseCPE23(cand.CPE)
			if !ok {
				continue
			}
			prods := byKey[cpe23ProductKey(parsed)]
			if len(prods) == 0 {
				continue
			}
			comp := sbomComponentFromProductHolderCandidate(cand)
			for _, prod := range prods {
				if componentMatchesAffectedProduct(comp, prod) && componentProbesReachAffectedProduct(comp, prod) {
					matchedScopes[cand.ScopeID] = struct{}{}
					break
				}
			}
		}
	}
	out := make([]string, 0, len(matchedScopes))
	for scopeID := range matchedScopes {
		out = append(out, scopeID)
	}
	sort.Strings(out)
	return out, len(keys), nil
}

// prefilterFanOutHolders splits finding-only holders from SBOM-product holders
// before the queued-holder prefilter so an SBOM-product holder queued only for
// a bounded scoped pass is never dropped (it must widen to a full pass, #11743).
func (h SupplyChainImpactHandler) prefilterFanOutHolders(
	ctx context.Context,
	cause string,
	findingHolders []string,
	sbomHolders []string,
	stampOut []string,
) ([]string, map[string]struct{}, int, error) {
	if len(sbomHolders) == 0 {
		kept, dropped, err := h.dropQueuedHolders(ctx, cause, findingHolders, stampOut)
		return kept, nil, dropped, err
	}
	sbomSet := make(map[string]struct{}, len(sbomHolders))
	for _, id := range sbomHolders {
		sbomSet[id] = struct{}{}
	}
	findingOnly := make([]string, 0, len(findingHolders))
	for _, id := range findingHolders {
		if _, isSBOM := sbomSet[id]; !isSBOM {
			findingOnly = append(findingOnly, id)
		}
	}
	keptFinding, droppedFinding, err := h.dropQueuedHolders(ctx, cause, findingOnly, stampOut)
	if err != nil {
		return nil, nil, 0, err
	}
	keptSBOM, droppedSBOM, err := h.dropQueuedHolders(ctx, cause, sbomHolders, []string{FanOutStampSentinel})
	if err != nil {
		return nil, nil, 0, err
	}
	merged := unionSortedStrings(keptFinding, keptSBOM)
	return merged, sbomSet, droppedFinding + droppedSBOM, nil
}

// collectFanOutHolders gathers the holders one fan-out claim owes: the stored
// continuation list, the in-flight claims set A does not prove new
// (addInFlightHolders, #10972 D4b), and the row-read holders of the lookup ids,
// minus the asking scope, sorted. It also returns what the in-flight arm did and
// the per-holder narrowed stamps (#11974): for a holder the row read returned,
// the sorted union of the fanOutHolderReadChunk lookup chunks that returned it.
// The chunk reads cover every lookup id sequentially, so that union is a
// superset of the holder's held changed ids and a scoped pass under it
// re-derives every copy this change made stale; ids outside it derive nothing
// for that holder. Holders seeded before the row reads — the continuation list
// and the in-flight adds — have no entry: chunk evidence cannot prove what an
// in-flight pass is about to derive or what an earlier claim owed, so they keep
// the fan-out's full stamp. Split out of fanOutHolders to keep that function
// under the repo's length limit. A failed read is recorded on the span and
// returned as a retryable fan-out error.
func (h SupplyChainImpactHandler) collectFanOutHolders(
	ctx context.Context,
	span trace.Span,
	cause string,
	intent reducercontract.Intent,
	early inFlightAtLoadEnd,
	lookupIDs, remaining []string,
	times *fanOutSiteTimes,
) ([]string, map[string][]string, fanOutSplitStats, inFlightNarrowing, error) {
	var split fanOutSplitStats
	inFlight := newInFlightNarrowing(early)
	holders := make(map[string]struct{}, len(remaining))
	for _, id := range remaining {
		holders[id] = struct{}{}
	}
	// The in-flight read comes FIRST, then the row read; addInFlightHolders says
	// why, and which in-flight claims it flags (#10972 D4b).
	if len(lookupIDs) > 0 {
		var err error
		done := times.begin(telemetry.SupplyChainImpactFanOutSiteInFlightRead)
		inFlight, err = h.addInFlightHolders(ctx, intent, cause, early, holders, span)
		done()
		if err != nil {
			return nil, nil, split, inFlight, err
		}
	}
	// Every holder known before the row reads keeps the full stamp (#11974).
	fullStamp := make(map[string]struct{}, len(holders))
	for id := range holders {
		fullStamp[id] = struct{}{}
	}
	chunkEvidence := map[string]map[string]struct{}{}
	for _, chunk := range chunkStrings(lookupIDs, fanOutHolderReadChunk) {
		done := times.begin(telemetry.SupplyChainImpactFanOutSiteHolderReads)
		found, stats, err := h.readHolderScopesSplit(ctx, cause, intent.ScopeID, chunk)
		done()
		split.add(stats)
		if err != nil {
			span.RecordError(err)
			return nil, nil, split, inFlight, err
		}
		for id := range found {
			holders[id] = struct{}{}
			if _, full := fullStamp[id]; full {
				continue
			}
			set := chunkEvidence[id]
			if set == nil {
				set = make(map[string]struct{}, len(chunk))
				chunkEvidence[id] = set
			}
			for _, lookupID := range chunk {
				set[lookupID] = struct{}{}
			}
		}
	}
	delete(holders, intent.ScopeID)
	delete(chunkEvidence, intent.ScopeID)
	ordered := make([]string, 0, len(holders))
	for id := range holders {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	return ordered, capHolderChunkStamps(chunkEvidence), split, inFlight, nil
}

// capHolderChunkStamps turns each holder's chunk-evidence set into its stamp:
// the sorted, de-duplicated, capped id list every other stamp carries, so a
// holder returned by chunks naming more than FanOutOriginCVEIDCap ids still
// takes the sentinel.
func capHolderChunkStamps(chunkEvidence map[string]map[string]struct{}) map[string][]string {
	if len(chunkEvidence) == 0 {
		return nil
	}
	narrowed := make(map[string][]string, len(chunkEvidence))
	for holder, set := range chunkEvidence {
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		narrowed[holder] = CapFanOutStampCVEIDs(ids)
	}
	return narrowed
}
