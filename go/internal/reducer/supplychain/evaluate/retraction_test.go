// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func buildRetractionFinding(t *testing.T, envelopes ...facts.Envelope) scfinding.SupplyChainImpactFinding {
	t.Helper()
	findings := evaluate.BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want exactly 1: %#v", len(findings), findings)
	}
	return applyRetractionDecision(findings[0])
}

// applyRetractionDecision evaluates suppression the way Handle does, with no
// operator suppressions, so the decision a reader sees is the one asserted.
func applyRetractionDecision(finding scfinding.SupplyChainImpactFinding) scfinding.SupplyChainImpactFinding {
	finding.Suppression = suppress.EvaluateSupplyChainSuppression(finding, nil, time.Unix(0, 0).UTC())
	return finding
}

func TestRejectedAdvisoryWithReplacementRetractsItsFindingAndExplainsWhy(t *testing.T) {
	t.Parallel()

	envelopes := append(
		[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2001", "nvd", "CVE-2026-2001", "Rejected", "CVE-2026-2002")},
		testutil.RetractionPackageEvidence("CVE-2026-2001", "nvd", "CVE-2026-2001")...,
	)
	finding := buildRetractionFinding(t, envelopes...)

	if got, want := finding.Suppression.State, suppress.SupplyChainSuppressionStateAdvisoryRetracted; got != want {
		t.Fatalf("Suppression.State = %q, want %q", got, want)
	}
	if !suppress.SupplyChainSuppressionStateIsHidden(finding.Suppression.State) {
		t.Fatalf("state %q must hide the finding from the default view", finding.Suppression.State)
	}
	retraction := finding.AdvisoryRetraction
	if retraction == nil {
		t.Fatalf("AdvisoryRetraction = nil, want the retraction carried on the finding")
	}
	if got, want := retraction.ReasonCode, advisory.AdvisoryRetractionRejected; got != want {
		t.Fatalf("ReasonCode = %q, want %q", got, want)
	}
	if want := []string{"CVE-2026-2002"}; !reflect.DeepEqual(retraction.ReplacedBy, want) {
		t.Fatalf("ReplacedBy = %v, want %v", retraction.ReplacedBy, want)
	}
	for _, want := range []string{"rejected", "nvd", "CVE-2026-2002"} {
		if !strings.Contains(finding.Suppression.Reason, want) {
			t.Fatalf("Suppression.Reason = %q, want it to name %q", finding.Suppression.Reason, want)
		}
	}
	assertPriorityNamesRetraction(t, finding, advisory.AdvisoryRetractionRejected)
	assertNoCVSSContribution(t, finding)
}

// assertPriorityNamesRetraction pins the #10756 ruling: a retracted finding
// keeps the score and bucket it computed, and the priority output itself says
// the advisory was retracted through a zero-weight contribution row, the
// reason code it implies, and a priority_reason that leads with the retraction.
func assertPriorityNamesRetraction(t *testing.T, finding scfinding.SupplyChainImpactFinding, wantCode string) {
	t.Helper()

	if !slices.Contains(finding.PriorityReasonCodes, "advisory_retracted") {
		t.Fatalf("PriorityReasonCodes = %v, want advisory_retracted", finding.PriorityReasonCodes)
	}
	var rows []scfinding.SupplyChainImpactPriorityContribution
	sum := 0
	for _, contribution := range finding.PriorityContributions {
		sum += contribution.Contribution
		if contribution.ReasonCode == "advisory_retracted" {
			rows = append(rows, contribution)
		}
	}
	want := scfinding.SupplyChainImpactPriorityContribution{
		ReasonCode: "advisory_retracted",
		Input:      "advisory_retraction",
		Value:      wantCode,
	}
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("advisory_retracted contribution rows = %#v, want exactly %#v (zero weight)", rows, want)
	}
	if got := scfinding.ClampPriorityScore(sum); got != finding.PriorityScore {
		t.Fatalf("contributions sum to %d but PriorityScore = %d: the retraction row must weigh nothing", got, finding.PriorityScore)
	}
	reason := finding.PriorityReason
	retracted, bucket := strings.Index(reason, "advisory retracted"), strings.Index(reason, finding.PriorityBucket)
	if retracted != 0 || bucket < 0 || retracted > bucket {
		t.Fatalf("PriorityReason = %q, want it to lead with the retraction before the %q bucket", reason, finding.PriorityBucket)
	}
	// The text may claim only what the annotation does: it leaves the score
	// alone. It must not say the score comes from the remaining evidence: the
	// annotation does not change the score, and the text claims no more than
	// that.
	if strings.Contains(reason, "remaining evidence") || !strings.Contains(reason, "does not change") {
		t.Fatalf("PriorityReason = %q, want it to say the retraction does not change the score and not to claim the score comes from the remaining evidence", reason)
	}
}

// assertNoCVSSContribution pins the package path: a retracted record lends no
// severity, so a package-keyed retracted finding earns no CVSS contribution.
// The product (CPE) path shares this since #10764; its tests in
// retraction_product_test.go check the contribution directly.
func assertNoCVSSContribution(t *testing.T, finding scfinding.SupplyChainImpactFinding) {
	t.Helper()

	for _, contribution := range finding.PriorityContributions {
		if contribution.Input == "cvss" {
			t.Fatalf("retracted package finding scored CVSS %#v: a retracted record lends no severity", contribution)
		}
	}
}

func TestWithdrawnOSVAdvisoryRetractsThroughTheSamePath(t *testing.T) {
	t.Parallel()

	withdrawnByStatus := testutil.RetractionCVEFact("osv-cve", "CVE-2026-2010", "osv", "GHSA-wdrn-aaaa-bbbb", "withdrawn")
	withdrawnByStatus.Payload["withdrawn_at"] = "2026-05-22T08:00:00Z"
	// A fact written before the collector emitted status still carries the OSV
	// timestamp; it must retract the same way.
	withdrawnByTimestamp := testutil.VulnerabilityCVEFactWithdrawn(
		"osv-cve", "CVE-2026-2010", "osv", "GHSA-wdrn-aaaa-bbbb", 7.5, "HIGH",
		"2026-05-18T10:00:00Z", "2026-05-22T08:00:00Z",
	)

	for name, cve := range map[string]facts.Envelope{
		"status and timestamp": withdrawnByStatus,
		"timestamp only":       withdrawnByTimestamp,
	} {
		t.Run(name, func(t *testing.T) {
			finding := buildRetractionFinding(t, append(
				[]facts.Envelope{cve},
				testutil.RetractionPackageEvidence("CVE-2026-2010", "osv", "GHSA-wdrn-aaaa-bbbb")...,
			)...)
			if got, want := finding.Suppression.State, suppress.SupplyChainSuppressionStateAdvisoryRetracted; got != want {
				t.Fatalf("Suppression.State = %q, want %q", got, want)
			}
			if got, want := finding.AdvisoryRetraction.ReasonCode, advisory.AdvisoryRetractionWithdrawn; got != want {
				t.Fatalf("ReasonCode = %q, want %q", got, want)
			}
			if len(finding.AdvisoryRetraction.ReplacedBy) != 0 {
				t.Fatalf("ReplacedBy = %v, want none: OSV states no replacement", finding.AdvisoryRetraction.ReplacedBy)
			}
			assertPriorityNamesRetraction(t, finding, advisory.AdvisoryRetractionWithdrawn)
		})
	}
}

func TestWithdrawnStatusAloneRetractsWithoutATimestamp(t *testing.T) {
	t.Parallel()

	envelopes := append(
		[]facts.Envelope{testutil.RetractionCVEFact("osv-cve", "CVE-2026-2015", "osv", "GHSA-stat-aaaa-bbbb", " Withdrawn ")},
		testutil.RetractionPackageEvidence("CVE-2026-2015", "osv", "GHSA-stat-aaaa-bbbb")...,
	)
	finding := buildRetractionFinding(t, envelopes...)
	if got, want := finding.Suppression.State, suppress.SupplyChainSuppressionStateAdvisoryRetracted; got != want {
		t.Fatalf("Suppression.State = %q, want %q for a withdrawn status with no timestamp", got, want)
	}
}

func TestRejectedObservationIsSkippedWhenSelectingSeverity(t *testing.T) {
	t.Parallel()

	// A rejected NVD record scores 9.8 and a live GHSA record scores 4.0. The
	// rejected record must not supply the finding's severity, exactly as a
	// withdrawn record never has.
	rejected := testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2016", "nvd", "CVE-2026-2016", "Rejected")
	rejected.Payload["cvss_score"] = 9.8
	live := testutil.RetractionCVEFact("ghsa-cve", "CVE-2026-2016", "osv", "GHSA-live-cccc-dddd", "")
	live.Payload["cvss_score"] = 4.0
	finding := buildRetractionFinding(t, append(
		[]facts.Envelope{rejected, live},
		testutil.RetractionPackageEvidence("CVE-2026-2016", "osv", "GHSA-live-cccc-dddd")...,
	)...)
	if finding.CVSSScore != 4.0 {
		t.Fatalf("CVSSScore = %v, want 4.0 from the live record, not 9.8 from the rejected one", finding.CVSSScore)
	}
	if finding.Suppression.State != suppress.SupplyChainSuppressionStateActive {
		t.Fatalf("Suppression.State = %q, want active", finding.Suppression.State)
	}
}

func TestRejectedObservationIsSkippedByTheSeverityFallback(t *testing.T) {
	t.Parallel()

	// The live record reports only a label, so selection reaches the fallback
	// tiers. The rejected record's score must still not be used.
	rejected := testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2017", "nvd", "CVE-2026-2017", "Rejected")
	rejected.Payload["cvss_score"] = 9.8
	live := testutil.RetractionCVEFact("ghsa-cve", "CVE-2026-2017", "osv", "GHSA-live-eeee-ffff", "")
	delete(live.Payload, "cvss_score")
	live.Payload["severity_label"] = "MEDIUM"
	finding := buildRetractionFinding(t, append(
		[]facts.Envelope{rejected, live},
		testutil.RetractionPackageEvidence("CVE-2026-2017", "osv", "GHSA-live-eeee-ffff")...,
	)...)
	if finding.CVSSScore != 0 || finding.SeverityLabel != "MEDIUM" {
		t.Fatalf("severity = (%v, %q), want the live record's MEDIUM label and no score", finding.CVSSScore, finding.SeverityLabel)
	}
}

func TestRetractionNeedsEverySourceToRetract(t *testing.T) {
	t.Parallel()

	// NVD rejects the CVE but a GHSA record for the same CVE is still live. The
	// finding must stay active: hiding a real vulnerability because one source
	// retracted is the worse error. The rejection stays visible as provenance.
	envelopes := append([]facts.Envelope{
		testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2020", "nvd", "CVE-2026-2020", "Rejected", "CVE-2026-2021"),
		testutil.RetractionCVEFact("ghsa-cve", "CVE-2026-2020", "osv", "GHSA-live-aaaa-bbbb", ""),
	}, testutil.RetractionPackageEvidence("CVE-2026-2020", "osv", "GHSA-live-aaaa-bbbb")...)

	finding := buildRetractionFinding(t, envelopes...)
	if got := finding.Suppression.State; got != suppress.SupplyChainSuppressionStateActive {
		t.Fatalf("Suppression.State = %q, want active while one source still asserts the advisory", got)
	}
	if finding.AdvisoryRetraction != nil {
		t.Fatalf("AdvisoryRetraction = %#v, want nil for a partly retracted group", finding.AdvisoryRetraction)
	}
	var nvd *scfinding.AdvisorySourceObservation
	for i := range finding.AdvisorySources {
		if finding.AdvisorySources[i].Source == "nvd" {
			nvd = &finding.AdvisorySources[i]
		}
	}
	if nvd == nil || nvd.Status != "Rejected" || !reflect.DeepEqual(nvd.ReplacedBy, []string{"CVE-2026-2021"}) {
		t.Fatalf("nvd advisory source = %#v, want the rejection and its replacement kept as provenance", nvd)
	}
}

func TestEveryRetractedSourceRetractsTheGroupWithBothReasons(t *testing.T) {
	t.Parallel()

	withdrawn := testutil.VulnerabilityCVEFactWithdrawn(
		"osv-cve", "CVE-2026-2030", "osv", "GHSA-wdrn-cccc-dddd", 7.5, "HIGH",
		"2026-05-18T10:00:00Z", "2026-05-22T08:00:00Z",
	)
	envelopes := append([]facts.Envelope{
		testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2030", "nvd", "CVE-2026-2030", "REJECTED", " CVE-2026-2032 ", "CVE-2026-2031", "CVE-2026-2031"),
		withdrawn,
	}, testutil.RetractionPackageEvidence("CVE-2026-2030", "osv", "GHSA-wdrn-cccc-dddd")...)

	finding := buildRetractionFinding(t, envelopes...)
	if got, want := finding.Suppression.State, suppress.SupplyChainSuppressionStateAdvisoryRetracted; got != want {
		t.Fatalf("Suppression.State = %q, want %q", got, want)
	}
	if got, want := finding.AdvisoryRetraction.ReasonCode, advisory.AdvisoryRetractionRejectedAndWithdrawn; got != want {
		t.Fatalf("ReasonCode = %q, want %q", got, want)
	}
	assertPriorityNamesRetraction(t, finding, advisory.AdvisoryRetractionRejectedAndWithdrawn)
	if want := []string{"CVE-2026-2031", "CVE-2026-2032"}; !reflect.DeepEqual(finding.AdvisoryRetraction.ReplacedBy, want) {
		t.Fatalf("ReplacedBy = %v, want trimmed, de-duplicated and sorted %v", finding.AdvisoryRetraction.ReplacedBy, want)
	}
	for _, source := range finding.AdvisoryRetraction.Sources {
		if source.Source == "nvd" && !reflect.DeepEqual(source.ReplacedBy, []string{"CVE-2026-2032", "CVE-2026-2031"}) {
			t.Fatalf("nvd source ReplacedBy = %v, want trimmed and de-duplicated in source order", source.ReplacedBy)
		}
	}
}

func TestOnlyRejectedAndWithdrawnStatusesRetract(t *testing.T) {
	t.Parallel()

	for _, status := range []string{
		"", "Analyzed", "Modified", "Received", "Awaiting Analysis", "Undergoing Analysis",
		"Deferred", "Disputed", "rejected-pending", "Unknown New Status",
	} {
		t.Run("status="+status, func(t *testing.T) {
			envelopes := append(
				[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2040", "nvd", "CVE-2026-2040", status)},
				testutil.RetractionPackageEvidence("CVE-2026-2040", "nvd", "CVE-2026-2040")...,
			)
			finding := buildRetractionFinding(t, envelopes...)
			if got := finding.Suppression.State; got != suppress.SupplyChainSuppressionStateActive {
				t.Fatalf("status %q gave Suppression.State = %q, want active: only rejected and withdrawn retract", status, got)
			}
		})
	}
}

func TestRetractionIsCaseInsensitiveAndTrimmed(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"Rejected", "REJECTED", "rejected", "  Rejected\t"} {
		envelopes := append(
			[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2050", "nvd", "CVE-2026-2050", status)},
			testutil.RetractionPackageEvidence("CVE-2026-2050", "nvd", "CVE-2026-2050")...,
		)
		if got := buildRetractionFinding(t, envelopes...).Suppression.State; got != suppress.SupplyChainSuppressionStateAdvisoryRetracted {
			t.Fatalf("status %q gave state %q, want advisory_retracted", status, got)
		}
	}
}

func TestUnrejectedAdvisoryKeepsTheSameFindingIdentity(t *testing.T) {
	t.Parallel()

	build := func(status string) scfinding.SupplyChainImpactFinding {
		return buildRetractionFinding(t, append(
			[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2060", "nvd", "CVE-2026-2060", status, "CVE-2026-2061")},
			testutil.RetractionPackageEvidence("CVE-2026-2060", "nvd", "CVE-2026-2060")...,
		)...)
	}
	rejected, restored := build("Rejected"), build("Analyzed")

	if restored.Suppression.State != suppress.SupplyChainSuppressionStateActive {
		t.Fatalf("restored state = %q, want active once the record is no longer rejected", restored.Suppression.State)
	}
	if restored.AdvisoryRetraction != nil {
		t.Fatalf("restored finding still carries a retraction: %#v", restored.AdvisoryRetraction)
	}
	// A retracted record lends no CVSS severity (severityObservation), so the
	// rejected finding scores from its remaining evidence while the restored
	// one also earns the CVSS contribution. #10756 annotates that score; it
	// never zeroes or caps it, so the two differ only by what the evidence says.
	if restored.PriorityScore <= rejected.PriorityScore {
		t.Fatalf("restored score %d must exceed the retracted score %d by its CVSS contribution",
			restored.PriorityScore, rejected.PriorityScore)
	}
	assertPriorityNamesRetraction(t, rejected, advisory.AdvisoryRetractionRejected)
	assertNoCVSSContribution(t, rejected)
	if slices.Contains(restored.PriorityReasonCodes, "advisory_retracted") ||
		strings.Contains(restored.PriorityReason, "advisory retracted") {
		t.Fatalf("restored finding still reads as retracted: %v %q", restored.PriorityReasonCodes, restored.PriorityReason)
	}
	write := writer.SupplyChainImpactWrite{IntentID: "intent", ScopeID: "scope", GenerationID: "gen"}
	for name, pair := range map[string][2]string{
		"finding_id": {writer.SupplyChainImpactFindingID(rejected), writer.SupplyChainImpactFindingID(restored)},
		"stable key": {writer.SupplyChainImpactStableFactKey(write, rejected), writer.SupplyChainImpactStableFactKey(write, restored)},
	} {
		if pair[0] != pair[1] {
			t.Fatalf("%s moved when the advisory was retracted: %q vs %q", name, pair[0], pair[1])
		}
	}
	if rejected.AdvisoryID != restored.AdvisoryID || rejected.CVEID != restored.CVEID {
		t.Fatalf("identity moved: rejected=(%s,%s) restored=(%s,%s)", rejected.CVEID, rejected.AdvisoryID, restored.CVEID, restored.AdvisoryID)
	}
}

func TestRetractedProductFindingIsRetractedToo(t *testing.T) {
	t.Parallel()

	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2070", "nvd", "CVE-2026-2070", "Rejected", "CVE-2026-2071"),
		testutil.VulnerabilityAffectedProductFact("product-1", "CVE-2026-2070", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, true),
		testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := applyRetractionDecision(findings[0])
	if got, want := finding.Suppression.State, suppress.SupplyChainSuppressionStateAdvisoryRetracted; got != want {
		t.Fatalf("product finding state = %q, want %q", got, want)
	}
	if want := []string{"CVE-2026-2071"}; !reflect.DeepEqual(finding.AdvisoryRetraction.ReplacedBy, want) {
		t.Fatalf("ReplacedBy = %v, want %v", finding.AdvisoryRetraction.ReplacedBy, want)
	}
	assertPriorityNamesRetraction(t, finding, advisory.AdvisoryRetractionRejected)
}

func TestRetractionOutranksAnOperatorSuppression(t *testing.T) {
	t.Parallel()

	envelopes := append(
		[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2080", "nvd", "CVE-2026-2080", "Rejected")},
		testutil.RetractionPackageEvidence("CVE-2026-2080", "nvd", "CVE-2026-2080")...,
	)
	findings := evaluate.BuildSupplyChainImpactFindings(envelopes)
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	operator := []suppress.VulnerabilitySuppression{{
		SuppressionID: "op-1",
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: chain.VulnerabilitySuppressionJustificationAcceptedRisk,
		AuthoredAt:    time.Unix(10, 0).UTC(),
		Scope:         suppress.VulnerabilitySuppressionScope{CVEID: "CVE-2026-2080"},
	}}
	decision := suppress.EvaluateSupplyChainSuppression(findings[0], operator, time.Unix(20, 0).UTC())
	if decision.State != suppress.SupplyChainSuppressionStateAdvisoryRetracted {
		t.Fatalf("state = %q, want the source retraction to outrank an accepted-risk suppression", decision.State)
	}
}

func TestRetractedFindingPayloadCarriesReasonAndReplacement(t *testing.T) {
	t.Parallel()

	envelopes := append(
		[]facts.Envelope{testutil.RetractionCVEFact("nvd-cve", "CVE-2026-2090", "nvd", "CVE-2026-2090", "Rejected", "CVE-2026-2091")},
		testutil.RetractionPackageEvidence("CVE-2026-2090", "nvd", "CVE-2026-2090")...,
	)
	finding := buildRetractionFinding(t, envelopes...)
	payload := writer.SupplyChainImpactTypedPayload(writer.SupplyChainImpactWrite{IntentID: "i", ScopeID: "s", GenerationID: "g"}, finding)

	if payload.SuppressionState == nil || *payload.SuppressionState != string(suppress.SupplyChainSuppressionStateAdvisoryRetracted) {
		t.Fatalf("SuppressionState = %v, want advisory_retracted as the top-level key the read model filters on", payload.SuppressionState)
	}
	if reason, _ := payload.Suppression["reason"].(string); !strings.Contains(reason, "CVE-2026-2091") {
		t.Fatalf("suppression.reason = %q, want it to name the replacement", reason)
	}
	block, ok := payload.Provenance["advisory_retraction"].(map[string]any)
	if !ok {
		t.Fatalf("provenance.advisory_retraction missing: %#v", payload.Provenance)
	}
	if block["reason_code"] != advisory.AdvisoryRetractionRejected {
		t.Fatalf("reason_code = %v, want %q", block["reason_code"], advisory.AdvisoryRetractionRejected)
	}
	if !reflect.DeepEqual(block["replaced_by"], []string{"CVE-2026-2091"}) {
		t.Fatalf("replaced_by = %#v, want [CVE-2026-2091]", block["replaced_by"])
	}
}

func TestAdvisoryRetractedStateIsPartOfTheStateContract(t *testing.T) {
	t.Parallel()

	var listed, hidden bool
	for _, state := range suppress.SupplyChainSuppressionStates() {
		listed = listed || state == suppress.SupplyChainSuppressionStateAdvisoryRetracted
	}
	for _, state := range suppress.SupplyChainSuppressionHiddenStates() {
		hidden = hidden || state == suppress.SupplyChainSuppressionStateAdvisoryRetracted
	}
	if !listed || !hidden {
		t.Fatalf("advisory_retracted listed=%v hidden=%v, want both", listed, hidden)
	}
}
