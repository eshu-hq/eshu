// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// SupplyChainImpactFactFilter bounds active evidence loading for one impact
// reducer intent.
type SupplyChainImpactFactFilter struct {
	PackageIDs []string
	// SeedPackageIDs carries the affected_package package_ids of seed
	// vulnerabilities only (#11097). The storage reader binds it to consumer,
	// anchor, and suppression probes alongside PackageIDs, while
	// affected_package_package_id and foreign_key_guard bind PackageIDs alone,
	// so a seeded vulnerability discovers its consumers without pulling
	// unrelated vulnerabilities sharing the package. Nil/empty keeps the prior
	// semantics.
	SeedPackageIDs []string
	PURLs          []string
	// SeedPURLs is the PURL twin of SeedPackageIDs (#11097): bound alongside
	// PURLs for consumer, SBOM, version, and suppression probes, excluded from
	// affected_package_purl and foreign_key_guard.
	SeedPURLs []string
	CVEIDs    []string
	// UpstreamCVEIDs is the CVE ids loaded distro records name in their upstream
	// lists (#9914). They load only the KEV and EPSS facts and the suppressions for
	// those CVEs, never their cve, affected_package or affected_product facts, so
	// an OS finding takes severity only from the record that decided it until the
	// full widening is measured. The arm a CVE takes depends on the loaded set, not
	// on arrival order or the fact that triggered the pass: a CVE with any loaded
	// CVE-keyed fact is in CVEIDs, and one named only by an upstream list is here.
	UpstreamCVEIDs []string
	// AliasIDs is the advisory ids loaded vulnerability.cve records name in
	// their typed aliases lists (#10407). Unlike the upstream arm, alias ids
	// load the full vulnerability.cve facts (identity, status, and edges)
	// for those ids: the until-stable loop iterates them to a fixed point so
	// the grouping pass computes over a closed alias graph. The aliased
	// record's affected_package facts load through the existing package and
	// CVE arms when its CVE key enters the filter on the next round,
	// mirroring the upstream signal arm's discipline (#9994).
	AliasIDs []string
	// AdvisoryIDs binds both the top-level exact-match predicate and the
	// normalized suppression-scope predicate. It is populated alongside
	// CVEIDs because supplyChainCVEID prefers cve_id over advisory_id when
	// both are present.
	AdvisoryIDs     []string
	SubjectDigests  []string
	DocumentIDs     []string
	ProductCriteria []string
	// SeedProductCriteria carries the affected_product criteria of seed-CVE
	// rows only (#11087). The storage reader binds it to the
	// sbom_component_cpe probe alongside ProductCriteria, while the
	// affected_product_criteria probe binds ProductCriteria alone, so a
	// seeded CVE's criteria still discover in-scope components (hop B)
	// without letting a transitive row's criteria pull another CVE's
	// product rows (hop >= 2). Nil/empty keeps the production semantic:
	// ProductCriteria drives both probes, exactly as derived.
	SeedProductCriteria []string
	RepositoryIDs       []string
	FileRepositoryIDs   []string
	ImageRefs           []string
	// FileFold, when set, asks the loader to fold the parser file envelopes it
	// resolves into the fold instead of returning them, so their decoded
	// payloads are not retained for the pass (#9781). A loader that ignores it
	// returns the envelopes and the pass reads them as before. The fold is
	// pass-local state, set per load by the handler and never part of the
	// filter's identity.
	FileFold *reach.FileReachabilityFold
	// PayloadBytesLimit, when positive, is how many raw payload bytes this call
	// may keep decoded before the loader stops fetching more payload pages. The
	// handler sets it to what is left of the pass's byte budget, so the first
	// round, which carries the heaviest branches, is bounded page by page rather
	// than after the load returns (#9781). The page that crosses the limit is
	// kept and the loader returns what it has; the pass is then partial under
	// the evidence_budget cause. Zero means unlimited.
	PayloadBytesLimit int64
	// AssetOwnedOnly restricts active evidence loading to own/attached asset
	// evidence so fleet-wide foreign consumer branches do not consume budget
	// during asset-owned evaluation (#11943 Stage 2B-1).
	AssetOwnedOnly bool
	// OwnerScopeID identifies the owning asset scope when AssetOwnedOnly is set.
	OwnerScopeID string
}

// FanOutStampSentinelExported executes supply-chain reducer logic in the evidence package.
// fanOutStampSentinel reports whether the stamped set is the unbounded marker.
func FanOutStampSentinelExported(cveIDs []string) bool {
	for _, id := range cveIDs {
		if id == FanOutStampSentinel {
			return true
		}
	}
	return false
}

// CountSupplyChainImpactCrossScopeProducerFacts counts the envelopes written by
// each declared cross-scope producer, keyed by that producer's domain. The floor
// reads the DELTA across the active-evidence stages rather than these absolute
// numbers, so a producer fact that happened to live in the consumer's own
// vulnerability scope cannot stand in for one the cross-scope read actually
// resolved.
//
// Keyed by domain rather than summed, because an envelope carries the identity
// of the producer that wrote it and a total does not. The floor compares each
// producer's count against that producer's own readiness answer.
func CountSupplyChainImpactCrossScopeProducerFacts(envelopes []facts.Envelope) map[reducercontract.Domain]int {
	producerByKind := make(map[string]reducercontract.Domain, len(SupplyChainImpactProducerFactKindByDomain))
	for _, dependency := range crossscope.DependenciesForRegistration(reducercontract.DomainSupplyChainImpact) {
		for _, producer := range dependency.ProducerDomains {
			if kind, ok := SupplyChainImpactProducerFactKindByDomain[producer]; ok {
				producerByKind[kind] = producer
			}
		}
	}
	resolved := make(map[reducercontract.Domain]int, len(producerByKind))
	for _, envelope := range envelopes {
		if producer, ok := producerByKind[envelope.FactKind]; ok {
			resolved[producer]++
		}
	}
	return resolved
}

// IsGitRepositoryScopeID executes supply-chain reducer logic in the evidence package.
func IsGitRepositoryScopeID(scopeID string) bool {
	return strings.HasPrefix(strings.TrimSpace(scopeID), scope.GitRepositoryScopePrefix)
}

// SetKeys returns the sorted keys of a set.
func SetKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// FanOutStampCVEIDs parses the stamped CVE set out of an intent's payload.
// The queue stores the stamp as map[string]any with a []any id list; a stamp
// without the key, or with any other shape, parses as no set, never an error,
// so a corrupt stamp fails closed to a full pass and a rerun.
func FanOutStampCVEIDs(intent reducercontract.Intent) []string {
	stamp, ok := intent.Payload[PayloadKeyFanOutOrigin].(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := stamp[FanOutStampCVEKey].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		if s, ok := id.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// AuthorizedSupplyChainImpactLoad is one loader-authorized impact snapshot.
// StaticEnvelopes are classified source facts; each target has its own scan
// generation and advisory set. The loader checks protected authority before
// applying any limit and owns immutable copies until classification returns.
// ProtectionEngaged reports whether role policy is installed: when no policy
// state exists the protected publication path is not onboarded and the
// handler keeps the plain static load (Complete stays true, asAuthorized
// stays nil), so stores that never installed policy keep draining exactly
// as before protection existed. A registered-but-broken authority still
// fail-closes through the coverage-reason path, never through this flag.
type AuthorizedSupplyChainImpactLoad struct {
	ProtectionEngaged                bool
	StaticEnvelopes                  []facts.Envelope
	Targets                          []evaluate.AuthorizedScanImpactEvidence
	ScanPublications                 []writer.ScanImpactPublicationWitness
	StaticAdvisoryEvidence           []writer.ProtectedStaticImpactPublicAdvisoryEvidence
	StaticNonAdvisoryEvidenceFactIDs []string
	SuppressionEnvelopes             []facts.Envelope
	Complete                         bool
	CoverageReason                   string
}

// restrictManifestFilterToScope unions the finding-row seeds into a manifest
// filter derived from scope envelopes while preserving each seed's normalized
// ecosystem pairing (#11904): finding rows name packages whose advisories may
// live cross-scope, so envelope derivation alone would miss their manifest
// names. Any seed with no ecosystem folds into each present ecosystem as a
// fallback for parity.
func restrictManifestFilterToScope(
	byEcosystem map[string]map[string]struct{},
	scope *ScopedSupplyChainImpactScope,
) map[string]map[string]struct{} {
	if byEcosystem == nil {
		byEcosystem = map[string]map[string]struct{}{}
	}
	if scope == nil {
		return byEcosystem
	}
	ensureBucket := func(eco string) map[string]struct{} {
		names := byEcosystem[eco]
		if names == nil {
			names = map[string]struct{}{}
			byEcosystem[eco] = names
		}
		return names
	}
	for eco := range scope.ecosystems {
		if eco != "" {
			ensureBucket(eco)
		}
	}
	for eco, names := range scope.namesByEcosystem {
		if eco == "" {
			continue
		}
		bucket := ensureBucket(eco)
		for name := range names {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				bucket[trimmed] = struct{}{}
			}
		}
	}
	if len(scope.fallbackNames) > 0 {
		for eco := range byEcosystem {
			bucket := byEcosystem[eco]
			for name := range scope.fallbackNames {
				if trimmed := strings.TrimSpace(name); trimmed != "" {
					bucket[trimmed] = struct{}{}
				}
			}
		}
	}
	return byEcosystem
}

// FanOutOneHop reports whether this pass is the single re-derivation a fan-out
// asked for, which re-derives its copy and stops. That is the attempt the replay
// created: a reopen of a succeeded item and the replay of a flagged one both
// leave attempt_count at 0, so the claim is attempt 1. A stamp that reaches a
// later attempt was written while a genuine pass was running and that pass then
// failed or crashed, so the retry is a genuine pass again. An owed marker means
// this item committed changes it has not finished fanning out, so it is genuine
// too, whatever stamp it carries.
func FanOutOneHop(intent reducercontract.Intent) bool {
	return FanOutOriginStamped(intent) && intent.AttemptCount <= 1 && !FanOutOwed(intent)
}

// SupplyChainImpactBoundsOutcome bundles the per-pass outcomes of both
// provenance bounds (#11087 criteria and #11097 package) from the until-stable
// loop. Each field stays zero when its own switch is nil.
type SupplyChainImpactBoundsOutcome struct {
	Criteria     SupplyChainImpactCriteriaBoundOutcome
	Pkg          SupplyChainImpactPackageBoundOutcome
	ProductRange SupplyChainImpactProductRangeOutcome
}

// IsSecurityAlertScopeID executes supply-chain reducer logic in the evidence package.
func IsSecurityAlertScopeID(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, securityAlertScopePrefix) ||
		strings.HasPrefix(s, securityAlertDashPrefix)
}

// FanOutOwed reports whether the intent's item carries the owed marker: a
// commit of this item changed rows and its fan-out has not finished.
func FanOutOwed(intent reducercontract.Intent) bool {
	owed, _ := intent.Payload[PayloadKeyFanOutOwed].(bool)
	return owed
}

// FanOutStampSentinel stands in for the whole changed set when it exceeds
// FanOutOriginCVEIDCap. A sentinel stamp always reruns: no pass may prove
// itself disjoint from an unbounded change.
const FanOutStampSentinel = "*"

// PayloadKeyFanOutOrigin defines a supply-chain domain constant in the evidence package.
const

// PayloadKeyFanOutOrigin is the work-item payload key a fan-out reopen
// stamps. A pass that finds it is one hop from the pass that changed the
// write and does not fan out again; it consumes the stamp.
PayloadKeyFanOutOrigin = "fanout_origin"

// FanOutStampCVEKey is the fanout_origin stamp key carrying the sorted,
// de-duplicated CVE ids the committing pass changed (#9740). A stamped pass
// compares the CVEs it derived with this set after its writer commit and
// before its acknowledgement: disjoint means the flagged change cannot affect
// what it wrote, so it clears its replay flag instead of rerunning.
const FanOutStampCVEKey = "cves"

// The accessors the fan-out reads off the claiming item's payload: its origin
// stamp, its owed marker, and the one-hop decision they imply. Split out of
// fanout.go to keep that file under the repo's 500-line cap.

// FanOutOriginStamped reports whether the intent's item carries a fan-out
// origin stamp.
func FanOutOriginStamped(intent reducercontract.Intent) bool {
	value, ok := intent.Payload[PayloadKeyFanOutOrigin]
	return ok && value != nil
}

// SupplyChainImpactProducerFactKindByDomain maps each producer domain
// crossscope.dependencyCatalog declares for supply_chain_impact to the fact kind
// that producer writes.
//
// The floor needs this because supply_chain_impact's cross-scope read is the
// SHARED active-evidence reader (listActiveSupplyChainImpactFactsQuery), which
// returns twenty-odd fact kinds — sbom.component, vulnerability.*,
// package_registry.*, file. The CI/CD consumer does not need an equivalent: its
// cross-scope load asks a dedicated reader that returns container-image-identity
// support facts and nothing else, so for it any returned envelope is producer
// output and a plain envelope count is the right signal.
//
// Counting every envelope here instead would let a pass that resolved a pile of
// SBOM components and zero producer facts disarm the floor, which is the exact
// case the floor exists for.
//
// The two entries are the two writer constants, not restatements of them:
// container_image_identity_writer.go and ci_cd_run_correlation_writer.go define
// the kinds these producers publish under.
// TestSupplyChainImpactProducerFactKindsCoverEveryDeclaredProducer fails if a
// third producer joins the catalog without an entry here, because that
// producer's output would silently never disarm the floor.
var SupplyChainImpactProducerFactKindByDomain = map[reducercontract.Domain]string{
	reducercontract.DomainContainerImageIdentity: reducercontract.ContainerImageIdentityFactKind,
	reducercontract.DomainCICDRunCorrelation:     cicdrun.CICDRunCorrelationFactKind,
}

// PayloadKeyFanOutOwed defines a supply-chain domain constant in the evidence package.
const

// PayloadKeyFanOutOwed is the work-item payload key the writer sets, inside
// its own transaction, when a pass's commit changed finding rows. It says the
// commit happened and the fan-out it owes has not finished, so a retry knows
// whether an earlier attempt committed. The fan-out clears it when the last
// holder is reopened.
PayloadKeyFanOutOwed = "fanout_owed"
