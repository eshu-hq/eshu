// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"sort"
	"strings"

	supplyimpact "github.com/eshu-hq/eshu/go/internal/facts/supply/impact"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// SupplyChainImpactFactFilter bounds active evidence loading for one impact
// reducer intent.
type SupplyChainImpactFactFilter = contractsupply.SupplyChainImpactFactFilter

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
type AuthorizedSupplyChainImpactLoad = supplyimpact.AuthorizedSupplyChainImpactLoad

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
	return strings.HasPrefix(s, SecurityAlertScopePrefix) ||
		strings.HasPrefix(s, SecurityAlertDashPrefix)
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
const FanOutStampSentinel = contractsupply.FanOutStampSentinel

// PayloadKeyFanOutOrigin defines a supply-chain domain constant in the evidence package.
const

// PayloadKeyFanOutOrigin is the work-item payload key a fan-out reopen
// stamps. A pass that finds it is one hop from the pass that changed the
// write and does not fan out again; it consumes the stamp.
PayloadKeyFanOutOrigin = contractsupply.PayloadKeyFanOutOrigin

// FanOutStampCVEKey is the fanout_origin stamp key carrying the sorted,
// de-duplicated CVE ids the committing pass changed (#9740). A stamped pass
// compares the CVEs it derived with this set after its writer commit and
// before its acknowledgement: disjoint means the flagged change cannot affect
// what it wrote, so it clears its replay flag instead of rerunning.
const FanOutStampCVEKey = contractsupply.FanOutStampCVEKey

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
PayloadKeyFanOutOwed = contractsupply.PayloadKeyFanOutOwed
