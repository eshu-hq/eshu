// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TriggerReasonStage2B1Backfill defines a supply-chain domain constant in the fanout package.
const

// TriggerReasonStage2B1Backfill identifies coalesced dirty triggers and
// reopened reducer work items scheduled by Stage 2B-1 convergence backfill.
TriggerReasonStage2B1Backfill = "stage2b1_backfill"

// PayloadKeyStage2B1Backfill defines a supply-chain domain constant in the fanout package.
const

// PayloadKeyStage2B1Backfill marks fact_work_items reopened or enqueued by
// a Stage 2B-1 backfill dirty trigger until that evaluation completes.
PayloadKeyStage2B1Backfill = "stage2b1_backfill"

// FanOutOriginOf returns the stamp map the intent carries, or nil.
func FanOutOriginOf(intent reducercontract.Intent) map[string]any {
	stamp, _ := intent.Payload[evidence.PayloadKeyFanOutOrigin].(map[string]any)
	return stamp
}

// OwedRecorder returns the recorder the writer runs inside its transaction,
// or nil when there is no port. A one-hop re-derivation records too: it fans
// out nothing of its own rewrite, but since #10411 it owes the advisory-group
// enqueue that runs after the commit, and the marker is the only durable
// record that the commit happened if the enqueue (or the process) fails
// first. The fan-out's clear conditions mirror the writer's set condition,
// so a completed one-hop pass leaves no marker behind.
func (h FanoutRunner) OwedRecorder(intent reducercontract.Intent) writer.FanOutOwedRecorder {
	if h.FanOut == nil {
		return nil
	}
	return h.FanOut.OwedRecorder(intent)
}

// ScopedPassCVEIDs returns the sorted CVE ids the findings pass for intent
// re-derives when it runs scoped (#9779), or nil when it runs full. It is the
// Go rule the Postgres queued-holder prefilter mirrors in SQL (#10972): a
// holder may be dropped for a change only when the pass its queued item runs
// is full or scoped on a superset of that change. The storage lockstep proof
// reads it through a real claim, so the SQL and Go rules cannot drift apart
// unnoticed.
func ScopedPassCVEIDs(intent reducercontract.Intent) []string {
	return ScopedPassCVEIDsExported(intent)
}

// WithFanOutSkipVulnIntelHolders executes supply-chain reducer logic in the fanout package.
func WithFanOutSkipVulnIntelHolders(write writer.SupplyChainImpactWriteResult, skip bool) writer.SupplyChainImpactWriteResult {
	write.SkipVulnIntelHolders = skip
	return write
}

// IsSBOMScopeID reports whether scopeID names an SBOM component scope
// (sbom://) or an SBOM-attestation document scope (sbom_attestation: or
// sbom-attestation:). SBOM passes keep the legacy holder fan-out under
// cutover so an attached oci_registry: holder still reopens on a later
// component retraction.
func IsSBOMScopeID(scopeID string) bool {
	s := strings.TrimSpace(scopeID)
	return strings.HasPrefix(s, evidence.SbomScopePrefix) ||
		strings.HasPrefix(s, evidence.SbomAttestationScopePrefix) ||
		strings.HasPrefix(s, evidence.SbomAttestationDashPrefix)
}

func dropVulnIntelHolders(scopes []string) []string {
	if len(scopes) == 0 {
		return scopes
	}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if strings.HasPrefix(strings.TrimSpace(s), evidence.VulnIntelScopePrefix) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// TriggerReasonSuppression marks dirty triggers emitted when an operator
// suppression pass mutates suppression state for one or more CVEs.
const TriggerReasonSuppression = "suppression"

// IsSuppressionInvalidationScope reports whether scopeID may be reopened by an
// operator suppression pass. Every owned asset scope qualifies, along with
// non-asset non-catalog scopes (such as legacy or fixture
// vulnerability_intelligence:* scopes) that hold finding supports; shared
// vuln-intel:// feeds, derived images, and operator scopes remain excluded.
func IsSuppressionInvalidationScope(scopeID string) bool {
	if evidence.IsAssetDirtyTriggerScope(scopeID) {
		return true
	}
	s := strings.TrimSpace(scopeID)
	if s == "" ||
		strings.HasPrefix(s, evidence.VulnIntelScopePrefix) ||
		strings.HasPrefix(s, evidence.DerivedImageScopePrefix) ||
		strings.HasPrefix(s, "operator:") {
		return false
	}
	return true
}
