// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

const (
	canonicalNamingCVE     = "CVE-2026-33750"
	canonicalNamingGHSA    = "GHSA-f886-m6hf-6m8v"
	canonicalNamingPkgID   = "npm://registry.npmjs.org/example-pkg"
	canonicalNamingRepoID  = "repository:supply-chain-demo/canonical-naming"
	canonicalNamingVersion = "1.2.3"
	canonicalNamingFixed   = "1.3.0"
)

func canonicalNamingWinnersKey(f SupplyChainImpactFinding) string {
	cve := strings.TrimSpace(f.CVEID)
	if cve == "" {
		cve = strings.TrimSpace(f.AdvisoryID)
	}
	return strings.Join([]string{
		cve,
		strings.TrimSpace(f.AdvisoryID),
		strings.TrimSpace(f.PackageID),
		strings.TrimSpace(f.PURL),
		strings.TrimSpace(f.ProductCriteria),
		strings.TrimSpace(f.MatchCriteriaID),
		strings.TrimSpace(f.ObservedVersion),
		strings.TrimSpace(f.RequestedRange),
		strings.TrimSpace(string(f.Status)),
		strings.TrimSpace(f.RepositoryID),
		strings.TrimSpace(f.SubjectDigest),
	}, "|")
}

func canonicalNamingNVDFacts(scopeID string) []facts.Envelope {
	cve := facts.Envelope{
		FactID:   "nvd-cve-" + scopeID,
		ScopeID:  scopeID,
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload: map[string]any{
			"cve_id":      canonicalNamingCVE,
			"advisory_id": canonicalNamingCVE,
			"source":      "nvd",
			"cvss_score":  7.5,
			"aliases":     []any{canonicalNamingCVE},
		},
	}
	pkg := testutil.VulnerabilityAffectedPackageFact("nvd-pkg-"+scopeID, canonicalNamingCVE, canonicalNamingPkgID, "npm", "example-pkg", canonicalNamingVersion, canonicalNamingFixed)
	pkg.ScopeID = scopeID
	pkg.Payload["advisory_id"] = canonicalNamingCVE
	pkg.Payload["source"] = "nvd"
	return []facts.Envelope{cve, pkg}
}

func canonicalNamingGHSAFacts(scopeID, cveIDField string, aliases ...string) []facts.Envelope {
	rawAliases := make([]any, 0, len(aliases))
	for _, alias := range aliases {
		rawAliases = append(rawAliases, alias)
	}
	cve := facts.Envelope{
		FactID:   "ghsa-cve-" + scopeID,
		ScopeID:  scopeID,
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload: map[string]any{
			"cve_id":      cveIDField,
			"advisory_id": canonicalNamingGHSA,
			"source":      "osv",
			"cvss_score":  7.5,
			"aliases":     rawAliases,
		},
	}
	pkg := testutil.VulnerabilityAffectedPackageFact("ghsa-pkg-"+scopeID, cveIDField, canonicalNamingPkgID, "npm", "example-pkg", canonicalNamingVersion, canonicalNamingFixed)
	pkg.ScopeID = scopeID
	pkg.Payload["advisory_id"] = canonicalNamingGHSA
	pkg.Payload["source"] = "osv"
	return []facts.Envelope{cve, pkg}
}

func canonicalNamingConsumption(scopeID string) facts.Envelope {
	env := testutil.PackageConsumptionFactWithRange("consume-"+scopeID, canonicalNamingPkgID, canonicalNamingRepoID, canonicalNamingVersion)
	env.ScopeID = scopeID
	return env
}

// TestCanonicalAdvisoryNamingTwoScopesCompleteAndTruncated is the #11103 AC2
// failing-first regression: one CVE record and one GHSA record for the same
// vulnerability and package across two scopes and one consuming repository
// must produce exactly ONE canonical CVE winners key in both scope execution
// orders under both complete and truncated loads, while preserving the source
// GHSA id in provenance.advisory_group_members.
func TestCanonicalAdvisoryNamingTwoScopesCompleteAndTruncated(t *testing.T) {
	t.Parallel()

	shapes := []struct {
		name      string
		ghsaField string
		aliases   []string
	}{
		{
			name:      "ghsa_keyed_with_single_cve_alias",
			ghsaField: canonicalNamingGHSA,
			aliases:   []string{canonicalNamingGHSA, canonicalNamingCVE},
		},
		{
			name:      "ghsa_already_keyed_to_cve",
			ghsaField: canonicalNamingCVE,
			aliases:   []string{canonicalNamingCVE},
		},
	}
	orders := [][2]string{{"nvd", "ghsa"}, {"ghsa", "nvd"}}
	modes := []struct {
		name      string
		truncated bool
	}{
		{name: "complete", truncated: false},
		{name: "truncated", truncated: true},
	}

	for _, shape := range shapes {
		for _, mode := range modes {
			for _, order := range orders {
				name := shape.name + "/" + mode.name + "/" + order[0] + "_then_" + order[1]
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					scopeEnvelopes := map[string][]facts.Envelope{
						"nvd":  append(canonicalNamingNVDFacts("scope:nvd"), canonicalNamingConsumption("scope:nvd")),
						"ghsa": append(canonicalNamingGHSAFacts("scope:ghsa", shape.ghsaField, shape.aliases...), canonicalNamingConsumption("scope:ghsa")),
					}
					cfg := advisory.SupplyChainAliasGroupConfig{Disabled: mode.truncated}
					keys := map[string]struct{}{}
					findingIDs := map[string]struct{}{}
					var ghsaFinding SupplyChainImpactFinding

					for _, scopeName := range order {
						findings, quarantined, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(scopeEnvelopes[scopeName], cfg)
						if err != nil {
							t.Fatalf("%s: build error = %v", scopeName, err)
						}
						if len(quarantined) != 0 {
							t.Fatalf("%s: quarantined = %#v, want none", scopeName, quarantined)
						}
						if len(findings) != 1 {
							t.Fatalf("%s: findings = %d, want 1: %#v", scopeName, len(findings), findings)
						}
						got := findings[0]
						if got.CVEID != canonicalNamingCVE {
							t.Fatalf("%s: CVEID = %q, want %q", scopeName, got.CVEID, canonicalNamingCVE)
						}
						if got.AdvisoryID != canonicalNamingCVE {
							t.Fatalf("%s: AdvisoryID = %q, want canonical %q", scopeName, got.AdvisoryID, canonicalNamingCVE)
						}
						keys[canonicalNamingWinnersKey(got)] = struct{}{}
						findingIDs[scwriter.SupplyChainImpactFindingID(got)] = struct{}{}
						if scopeName == "ghsa" {
							ghsaFinding = got
						}
					}

					if len(keys) != 1 {
						t.Fatalf("distinct winners keys across two scopes = %d (%v), want exactly 1 canonical CVE key", len(keys), keys)
					}
					if len(findingIDs) != 1 {
						t.Fatalf("distinct finding_ids across two scopes = %d (%v), want exactly 1", len(findingIDs), findingIDs)
					}
					wantMembers := []string{canonicalNamingCVE, canonicalNamingGHSA}
					if !slices.Equal(ghsaFinding.AdvisoryGroupMembers, wantMembers) {
						t.Fatalf("GHSA scope AdvisoryGroupMembers = %#v, want %#v", ghsaFinding.AdvisoryGroupMembers, wantMembers)
					}
					payload := scwriter.SupplyChainImpactTypedPayload(SupplyChainImpactWrite{
						IntentID: "intent-11103", ScopeID: "scope:ghsa", GenerationID: "gen-1",
					}, ghsaFinding)
					rawMembers, ok := payload.Provenance["advisory_group_members"].([]string)
					if !ok || !slices.Equal(rawMembers, wantMembers) {
						t.Fatalf("serialized provenance.advisory_group_members = %#v, want %#v", payload.Provenance["advisory_group_members"], wantMembers)
					}
					// An advisory-scoped suppression naming the native GHSA id must still match.
					decision := EvaluateSupplyChainSuppression(ghsaFinding, []suppress.VulnerabilitySuppression{{
						SuppressionID: "supp-ghsa",
						Source:        chain.VulnerabilitySuppressionSourcePolicy,
						Justification: chain.VulnerabilitySuppressionJustificationAcceptedRisk,
						AuthoredAt:    time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
						Scope:         suppress.VulnerabilitySuppressionScope{AdvisoryID: canonicalNamingGHSA, PackageID: canonicalNamingPkgID},
					}}, time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC))
					if decision.State != SupplyChainSuppressionStateAcceptedRisk {
						t.Fatalf("GHSA-scoped suppression state = %q, want accepted_risk", decision.State)
					}
				})
			}
		}
	}
}

// TestCanonicalAdvisoryNamingHandlerTruncatedAndCompleteAgree drives the real
// SupplyChainImpactHandler under a budget-truncated pass (PartialEvidence=true)
// and a complete pass, verifying both emit the exact same canonical CVE
// winners key without retracting valid findings.
func TestCanonicalAdvisoryNamingHandlerTruncatedAndCompleteAgree(t *testing.T) {
	t.Parallel()

	runScope := func(scopeID string, scopeFacts []facts.Envelope, truncated bool) SupplyChainImpactWrite {
		calls := 0
		loader := &stubSupplyChainImpactFactLoader{
			scopeFacts: scopeFacts,
			activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
				if !truncated || len(filter.PackageIDs) == 0 {
					return nil
				}
				calls++
				return []facts.Envelope{
					packageRegistryPackageImpactFact("exp-"+scopeID+"-"+string(rune('a'+calls)), "pkg:npm/exp-"+string(rune('a'+calls))), // #nosec G115 -- bounded by max rounds
				}
			},
		}
		budget := 0
		if truncated {
			budget = 1
		}
		writer := &recordingSupplyChainImpactWriter{}
		handler := SupplyChainImpactHandler{
			FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
			FactLoader:         loader,
			Writer:             writer,
			EvidenceBudget:     budget,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-" + scopeID,
			ScopeID:      scopeID,
			GenerationID: "gen-1",
			SourceSystem: "vulnerability_intelligence",
			Domain:       reducercontract.DomainSupplyChainImpact,
			Cause:        "vulnerability evidence observed",
		})
		if err != nil {
			t.Fatalf("Handle(%s, truncated=%v) error = %v", scopeID, truncated, err)
		}
		return writer.write
	}

	nvdFacts := append(canonicalNamingNVDFacts("scope:nvd"), canonicalNamingConsumption("scope:nvd"))
	ghsaFacts := append(canonicalNamingGHSAFacts("scope:ghsa", canonicalNamingGHSA, canonicalNamingGHSA, canonicalNamingCVE), canonicalNamingConsumption("scope:ghsa"))

	completeNVD := runScope("scope:nvd", nvdFacts, false)
	truncatedGHSA := runScope("scope:ghsa", ghsaFacts, true)

	if !truncatedGHSA.PartialEvidence {
		t.Fatal("expected truncated GHSA pass to set PartialEvidence=true (no retraction)")
	}
	if len(completeNVD.Findings) != 1 || len(truncatedGHSA.Findings) != 1 {
		t.Fatalf("findings counts = (%d, %d), want (1, 1)", len(completeNVD.Findings), len(truncatedGHSA.Findings))
	}
	nvdKey := canonicalNamingWinnersKey(completeNVD.Findings[0])
	ghsaKey := canonicalNamingWinnersKey(truncatedGHSA.Findings[0])
	if nvdKey != ghsaKey {
		t.Fatalf("winners key mismatch between complete NVD (%q) and truncated GHSA (%q)", nvdKey, ghsaKey)
	}
	if !slices.Contains(truncatedGHSA.Findings[0].AdvisoryGroupMembers, canonicalNamingGHSA) {
		t.Fatalf("truncated GHSA AdvisoryGroupMembers = %#v, want %q preserved", truncatedGHSA.Findings[0].AdvisoryGroupMembers, canonicalNamingGHSA)
	}
}

// TestCanonicalAdvisoryNamingNegativeAndAmbiguousCases pins negative and
// ambiguous cases (multi-CVE, zero-CVE, record cap, withdrawn, product path,
// and replay idempotency) under complete and truncated loads.
func TestCanonicalAdvisoryNamingNegativeAndAmbiguousCases(t *testing.T) {
	t.Parallel()

	t.Run("multi_cve_ambiguous_truncated_keeps_per_record_key", func(t *testing.T) {
		t.Parallel()
		envelopes := append(
			canonicalNamingGHSAFacts("scope:ambig", "GHSA-ambig-0001", "GHSA-ambig-0001", "CVE-2026-1001", "CVE-2026-1002"),
			canonicalNamingConsumption("scope:ambig"),
		)
		envelopes[0].Payload["advisory_id"] = "GHSA-ambig-0001"
		envelopes[1].Payload["advisory_id"] = "GHSA-ambig-0001"

		findings, quarantined, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes, advisory.SupplyChainAliasGroupConfig{Disabled: true})
		if err != nil || len(quarantined) != 0 || len(findings) != 1 {
			t.Fatalf("err=%v quarantined=%d findings=%d, want 1 finding", err, len(quarantined), len(findings))
		}
		got := findings[0]
		if got.CVEID != "GHSA-ambig-0001" || got.AdvisoryID != "GHSA-ambig-0001" {
			t.Fatalf("multi-CVE truncated finding = (%q, %q), want per-record GHSA-ambig-0001", got.CVEID, got.AdvisoryID)
		}
		if len(got.AdvisoryGroupMembers) != 0 {
			t.Fatalf("multi-CVE truncated AdvisoryGroupMembers = %#v, want none", got.AdvisoryGroupMembers)
		}
	})

	t.Run("zero_cve_pure_ghsa_keeps_own_id", func(t *testing.T) {
		t.Parallel()
		envelopes := append(
			canonicalNamingGHSAFacts("scope:pure", "GHSA-pure-0001", "GHSA-pure-0001"),
			canonicalNamingConsumption("scope:pure"),
		)
		envelopes[0].Payload["advisory_id"] = "GHSA-pure-0001"
		envelopes[1].Payload["advisory_id"] = "GHSA-pure-0001"

		for _, truncated := range []bool{false, true} {
			findings, quarantined, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes, advisory.SupplyChainAliasGroupConfig{Disabled: truncated})
			if err != nil || len(quarantined) != 0 || len(findings) != 1 {
				t.Fatalf("truncated=%v: err=%v quarantined=%d findings=%d, want 1 finding", truncated, err, len(quarantined), len(findings))
			}
			got := findings[0]
			if got.CVEID != "GHSA-pure-0001" || got.AdvisoryID != "GHSA-pure-0001" {
				t.Fatalf("truncated=%v: pure GHSA = (%q, %q), want GHSA-pure-0001", truncated, got.CVEID, got.AdvisoryID)
			}
			if len(got.AdvisoryGroupMembers) != 0 {
				t.Fatalf("truncated=%v: pure GHSA AdvisoryGroupMembers = %#v, want none", truncated, got.AdvisoryGroupMembers)
			}
		}
	})

	t.Run("record_cap_and_allow_list_on_truncated_load", func(t *testing.T) {
		t.Parallel()
		aliases := []string{"GHSA-cap-0001", canonicalNamingCVE, "OSV-1", "OSV-2", "OSV-3", "OSV-4"}
		envelopes := append(
			canonicalNamingGHSAFacts("scope:cap", "GHSA-cap-0001", aliases...),
			canonicalNamingConsumption("scope:cap"),
		)
		envelopes[0].Payload["advisory_id"] = "GHSA-cap-0001"
		envelopes[1].Payload["advisory_id"] = "GHSA-cap-0001"

		capped, _, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes, advisory.SupplyChainAliasGroupConfig{Disabled: true})
		if err != nil || len(capped) != 1 {
			t.Fatalf("capped build err=%v len=%d", err, len(capped))
		}
		if capped[0].CVEID != "GHSA-cap-0001" || capped[0].AdvisoryID != "GHSA-cap-0001" {
			t.Fatalf("capped truncated finding = (%q, %q), want per-record GHSA-cap-0001", capped[0].CVEID, capped[0].AdvisoryID)
		}

		allowCfg := evaluate.SupplyChainAliasGroupConfigFromLists([]string{"GHSA-cap-0001"}, nil)
		allowCfg.Disabled = true
		allowed, _, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes, allowCfg)
		if err != nil || len(allowed) != 1 {
			t.Fatalf("allowed build err=%v len=%d", err, len(allowed))
		}
		if allowed[0].CVEID != canonicalNamingCVE || allowed[0].AdvisoryID != canonicalNamingCVE {
			t.Fatalf("allow-listed truncated finding = (%q, %q), want canonical %q", allowed[0].CVEID, allowed[0].AdvisoryID, canonicalNamingCVE)
		}
	})

	t.Run("withdrawn_single_cve_record_does_not_rekey_on_truncated_load", func(t *testing.T) {
		t.Parallel()
		envelopes := append(
			canonicalNamingGHSAFacts("scope:withdrawn", canonicalNamingGHSA, canonicalNamingGHSA, canonicalNamingCVE),
			canonicalNamingConsumption("scope:withdrawn"),
		)
		envelopes[0].Payload["withdrawn_at"] = "2026-06-01T00:00:00Z"

		findings, _, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(envelopes, advisory.SupplyChainAliasGroupConfig{Disabled: true})
		if err != nil || len(findings) != 1 {
			t.Fatalf("withdrawn build err=%v len=%d", err, len(findings))
		}
		if findings[0].CVEID != canonicalNamingGHSA || findings[0].AdvisoryID != canonicalNamingGHSA {
			t.Fatalf("withdrawn truncated finding = (%q, %q), want per-record %q", findings[0].CVEID, findings[0].AdvisoryID, canonicalNamingGHSA)
		}
	})

	t.Run("product_finding_with_grouped_ghsa_and_nvd_uses_canonical_cve", func(t *testing.T) {
		t.Parallel()
		ghsa := testutil.AliasCVEFact("ghsa-prod-cve", canonicalNamingGHSA, "osv", canonicalNamingGHSA, canonicalNamingGHSA, canonicalNamingCVE)
		nvd := testutil.AliasCVEFact("nvd-prod-cve", canonicalNamingCVE, "nvd", canonicalNamingCVE, canonicalNamingCVE)
		envelopes := []facts.Envelope{
			ghsa,
			nvd,
			testutil.VulnerabilityAffectedProductFact("prod-1", canonicalNamingCVE, testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, true),
			testutil.SBOMComponentCPEImpactFact("comp-1", "doc-1", testutil.ImpactProductCriteria),
			testutil.SBOMAttachmentImpactFact("att-1", "doc-1", testutil.ImpactSubjectDigest),
			testutil.ContainerImageIdentityImpactFact("img-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
		}
		for _, truncated := range []bool{false, true} {
			for orderName, ordered := range testutil.Orderings(envelopes) {
				findings, _, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(ordered, advisory.SupplyChainAliasGroupConfig{Disabled: truncated})
				if err != nil || len(findings) != 1 {
					t.Fatalf("truncated=%v %s: err=%v len=%d", truncated, orderName, err, len(findings))
				}
				if findings[0].CVEID != canonicalNamingCVE || findings[0].AdvisoryID != canonicalNamingCVE {
					t.Fatalf("truncated=%v %s: product finding = (%q, %q), want canonical %q",
						truncated, orderName, findings[0].CVEID, findings[0].AdvisoryID, canonicalNamingCVE)
				}
				if !slices.Contains(findings[0].AdvisoryGroupMembers, canonicalNamingGHSA) {
					t.Fatalf("truncated=%v %s: product AdvisoryGroupMembers = %#v, want %q",
						truncated, orderName, findings[0].AdvisoryGroupMembers, canonicalNamingGHSA)
				}
			}
		}
	})

	t.Run("replay_idempotency_across_fact_orders", func(t *testing.T) {
		t.Parallel()
		envelopes := append(
			append(canonicalNamingNVDFacts("scope:replay"), canonicalNamingGHSAFacts("scope:replay", canonicalNamingGHSA, canonicalNamingGHSA, canonicalNamingCVE)...),
			canonicalNamingConsumption("scope:replay"),
		)
		for _, truncated := range []bool{false, true} {
			cfg := advisory.SupplyChainAliasGroupConfig{Disabled: truncated}
			var firstKey, firstID string
			var firstMembers []string
			for orderName, ordered := range testutil.Orderings(envelopes) {
				findings, _, err := evaluate.BuildSupplyChainImpactFindingsWithQuarantine(ordered, cfg)
				if err != nil || len(findings) != 1 {
					t.Fatalf("truncated=%v %s: err=%v len=%d", truncated, orderName, err, len(findings))
				}
				key := canonicalNamingWinnersKey(findings[0])
				id := scwriter.SupplyChainImpactFindingID(findings[0])
				if firstKey == "" {
					firstKey, firstID, firstMembers = key, id, findings[0].AdvisoryGroupMembers
					continue
				}
				if key != firstKey || id != firstID || !slices.Equal(findings[0].AdvisoryGroupMembers, firstMembers) {
					t.Fatalf("truncated=%v %s: replay drifted key=%q/%q id=%q/%q members=%v/%v",
						truncated, orderName, key, firstKey, id, firstID, findings[0].AdvisoryGroupMembers, firstMembers)
				}
			}
		}
	})
}

func TestCanonicalAdvisoryNamingEdgeGuards(t *testing.T) {
	t.Parallel()

	// Empty AdvisorySources falls back to group representative.
	gotFallback := evaluate.ProvenanceAdvisoryID(advisory.AdvisoryProvenanceSelection{}, advisory.SupplyChainCVEGroup{
		CveID: "GHSA-fallback-1", Observations: []supplychainmodel.ImpactCVE{{AdvisoryID: "GHSA-fallback-1"}},
	})
	if gotFallback != "GHSA-fallback-1" {
		t.Fatalf("empty AdvisorySources fallback = %q, want GHSA-fallback-1", gotFallback)
	}

	// Quarantined findings, blank advisory ids, and upstream copy packages stay excluded.
	quarantined := SupplyChainImpactFinding{CVEID: canonicalNamingCVE, AdvisoryID: canonicalNamingCVE}
	evaluate.PreserveCanonicalSourceAdvisoryMembers(&quarantined,
		[]supplychainmodel.ImpactCVE{{CVEID: canonicalNamingCVE, AdvisoryID: canonicalNamingGHSA}}, nil,
		evaluate.SupplyChainImpactIndex{AliasGroups: map[string]evaluate.SupplyChainAliasGroup{
			canonicalNamingCVE: {Id: canonicalNamingCVE, MissingEvidence: evaluate.SupplyChainMissingAdvisoryGroupSizeCap},
		}})
	if len(quarantined.AdvisoryGroupMembers) != 0 {
		t.Fatalf("quarantined members = %#v, want none", quarantined.AdvisoryGroupMembers)
	}

	blankAndUpstream := SupplyChainImpactFinding{CVEID: canonicalNamingCVE, AdvisoryID: canonicalNamingCVE}
	evaluate.PreserveCanonicalSourceAdvisoryMembers(&blankAndUpstream,
		[]supplychainmodel.ImpactCVE{{CVEID: canonicalNamingCVE, AdvisoryID: ""}},
		[]supplychainmodel.AffectedPackage{
			{CVEID: canonicalNamingCVE, AdvisoryID: ""},
			{CVEID: canonicalNamingCVE, AdvisoryID: "DSA-copy-1", UpstreamCopy: true},
		}, evaluate.SupplyChainImpactIndex{})
	if len(blankAndUpstream.AdvisoryGroupMembers) != 0 {
		t.Fatalf("blank/upstream-only members = %#v, want none", blankAndUpstream.AdvisoryGroupMembers)
	}

	// Cut-load rekey preserves recordless observations and moves GHSA-keyed products.
	idx := &evaluate.SupplyChainImpactIndex{
		Cves: []supplychainmodel.ImpactCVE{
			{FactID: "bare", CVEID: "CVE-2026-9999", AdvisoryID: ""},
			{FactID: "ghsa", CVEID: canonicalNamingGHSA, AdvisoryID: canonicalNamingGHSA, Aliases: []string{canonicalNamingCVE}},
		},
		AffectedPackages: map[string][]supplychainmodel.AffectedPackage{},
		AffectedProducts: map[string][]supplychainmodel.AffectedProduct{
			canonicalNamingGHSA: {{FactID: "p1", CVEID: canonicalNamingGHSA, Criteria: testutil.ImpactProductCriteria, Vulnerable: true}},
		},
	}
	evaluate.GroupOSAdvisoriesByAlias(idx, advisory.SupplyChainAliasGroupConfig{Disabled: true})
	if idx.Cves[0].CVEID != "CVE-2026-9999" || len(idx.AffectedProducts[canonicalNamingCVE]) != 1 {
		t.Fatalf("cut-load recordless/product state = cves:%+v products:%+v", idx.Cves, idx.AffectedProducts)
	}

	// Scoped seeding links package-before-CVE GHSA envelopes via aliases without adding blank advisory ids.
	ghsaFacts := canonicalNamingGHSAFacts("scope:scoped", canonicalNamingGHSA, canonicalNamingGHSA, canonicalNamingCVE)
	blankCVE := facts.Envelope{FactID: "blank-adv", FactKind: chain.VulnerabilityCVEFactKind, Payload: map[string]any{"cve_id": canonicalNamingCVE}}
	scope, ok := evidence.SeedScopedSupplyChainImpactScope([]facts.Envelope{ghsaFacts[1], ghsaFacts[0], blankCVE}, nil, []string{canonicalNamingCVE})
	if !ok {
		t.Fatal("seedScopedSupplyChainImpactScope returned ok=false, want true")
	}
	if _, hasGHSA := scope.AdvisoryIDs[canonicalNamingGHSA]; !hasGHSA {
		t.Fatalf("scope.advisoryIDs = %v, want %q", scope.AdvisoryIDs, canonicalNamingGHSA)
	}
	if _, hasBlank := scope.AdvisoryIDs[""]; hasBlank {
		t.Fatalf("scope.advisoryIDs unexpectedly contains empty string: %v", scope.AdvisoryIDs)
	}
	if _, hasPkg := scope.Packages[canonicalNamingPkgID]; !hasPkg {
		t.Fatalf("scope.packages = %v, want %q", scope.Packages, canonicalNamingPkgID)
	}
}
