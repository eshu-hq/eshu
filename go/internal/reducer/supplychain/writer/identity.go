// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainImpactFactID executes supply-chain reducer logic in the writer package.
func SupplyChainImpactFactID(write SupplyChainImpactWrite, finding scfinding.SupplyChainImpactFinding) string {
	return SupplyChainImpactFactKind + ":" + facts.StableID(
		SupplyChainImpactFactKind,
		supplyChainImpactFactRowIdentity(write, finding),
	)
}

// SupplyChainImpactStableFactKey executes supply-chain reducer logic in the writer package.
func SupplyChainImpactStableFactKey(_ SupplyChainImpactWrite, finding scfinding.SupplyChainImpactFinding) string {
	identity := evaluate.SupplyChainImpactLogicalIdentity(finding)
	parts := []string{
		"supply_chain_impact",
		strings.TrimSpace(fmt.Sprint(identity["cve_id"])),
		strings.TrimSpace(fmt.Sprint(identity["advisory_id"])),
		strings.TrimSpace(fmt.Sprint(identity["package_id"])),
		strings.TrimSpace(fmt.Sprint(identity["purl"])),
		strings.TrimSpace(fmt.Sprint(identity["product_criteria"])),
		strings.TrimSpace(fmt.Sprint(identity["match_criteria_id"])),
		strings.TrimSpace(fmt.Sprint(identity["observed_version"])),
		strings.TrimSpace(fmt.Sprint(identity["requested_range"])),
		strings.TrimSpace(fmt.Sprint(identity["impact_status"])),
		strings.TrimSpace(fmt.Sprint(identity["repository_id"])),
		strings.TrimSpace(fmt.Sprint(identity["subject_digest"])),
	}
	if strings.TrimSpace(finding.SubjectDigest) == "" {
		subID := strings.TrimSpace(finding.SubjectID)
		hostID := strings.TrimSpace(finding.HostInstanceID)
		if subID != "" || hostID != "" {
			parts = append(parts, subID+":"+hostID)
		}
	}
	if finding.ScanTargetID != "" {
		// Stable keys can reach generic fact comparison surfaces. Preserve a
		// distinct, deterministic target key without exposing the protected
		// scan scope identifier outside its association table.
		parts = append(parts, facts.StableID("supply_chain_impact_target", map[string]any{
			"scan_target_id": strings.TrimSpace(finding.ScanTargetID),
		}))
	}
	return strings.Join(parts, ":")
}

func supplyChainImpactFactRowIdentity(write SupplyChainImpactWrite, finding scfinding.SupplyChainImpactFinding) map[string]any {
	identity := evaluate.SupplyChainImpactLogicalIdentity(finding)
	identity["scope_id"] = strings.TrimSpace(write.ScopeID)
	identity["generation_id"] = strings.TrimSpace(write.GenerationID)
	// A derived row belongs to one admitted impact publication revision. Keep
	// the logical finding identity stable across passes while retaining the old
	// row and its protected authority association for audit and revocation.
	if finding.ScanTargetID != "" {
		identity["impact_fencing_token"] = write.FencingToken
	}
	return identity
}

// SupplyChainImpactFindingID executes supply-chain reducer logic in the writer package.
func SupplyChainImpactFindingID(finding scfinding.SupplyChainImpactFinding) string {
	return SupplyChainImpactFactKind + ":" + facts.StableID(
		SupplyChainImpactFactKind,
		evaluate.SupplyChainImpactLogicalIdentity(finding),
	)
}

// FirstSeenClaimsForWrite builds the writer-path claims: the cassette
// builder's rows plus #13212 alias fallbacks for canonicalized findings.
// Rows align with write.Findings by index on this path; a row past the
// findings (or a skipped empty-key row) simply carries no fallbacks.
func FirstSeenClaimsForWrite(write SupplyChainImpactWrite, rows []factwrite.VersionedRow) []SupplyChainImpactFirstSeenClaim {
	claims := FirstSeenClaimsForRows(rows, PublishSourcesForWrite(write.Findings))
	claimIndex := 0
	for i := range rows {
		if rows[i].StableFactKey == "" {
			continue
		}
		if i < len(write.Findings) {
			claims[claimIndex].FallbackKeys = firstSeenFallbackKeys(write, write.Findings[i], claims[claimIndex].StableKey)
		}
		claimIndex++
	}
	return claims
}

// firstSeenFallbackKeys derives the prior alias stable keys a canonicalized
// CVE finding (upstreamCVEKey(CVEID) with AdvisoryID == CVEID) may inherit a
// stamp from. Aliases are the distinct non-CVE advisory ids across group
// members and source observations, sorted; each yields the pre-#13106 key
// (cve_id kept, advisory_id = alias), the delayed-assignment key produced by
// BuildSupplyChainImpactFindings (cve_id = alias, advisory_id = alias), and
// the empty-cve fallback (cve_id empty, advisory_id = alias), all through the
// production stable key builder because key segments may contain colons.
func firstSeenFallbackKeys(write SupplyChainImpactWrite, finding scfinding.SupplyChainImpactFinding, stableKey string) []string {
	cveID := strings.TrimSpace(finding.CVEID)
	if _, isCVE := advisory.UpstreamCVEKey(cveID); !isCVE || strings.TrimSpace(finding.AdvisoryID) != cveID {
		return nil
	}
	seenAlias := map[string]struct{}{}
	var aliases []string
	addAlias := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" || id == cveID || strings.HasPrefix(strings.ToUpper(id), "CVE-") {
			return
		}
		if _, ok := seenAlias[id]; ok {
			return
		}
		seenAlias[id] = struct{}{}
		aliases = append(aliases, id)
	}
	for _, member := range finding.AdvisoryGroupMembers {
		addAlias(member)
	}
	for _, source := range finding.AdvisorySources {
		addAlias(source.AdvisoryID)
	}
	slices.Sort(aliases)

	seenKey := map[string]struct{}{}
	var keys []string
	for _, alias := range aliases {
		withCVE := finding
		withCVE.AdvisoryID = alias
		aliasAsCVE := finding
		aliasAsCVE.CVEID = alias
		aliasAsCVE.AdvisoryID = alias
		noCVE := finding
		noCVE.CVEID = ""
		noCVE.AdvisoryID = alias
		for _, clone := range []scfinding.SupplyChainImpactFinding{withCVE, aliasAsCVE, noCVE} {
			key := SupplyChainImpactStableFactKey(write, clone)
			if key == stableKey {
				continue
			}
			if _, ok := seenKey[key]; ok {
				continue
			}
			seenKey[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	return keys
}
