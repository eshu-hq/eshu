// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

type stubSupplyChainImpactFactLoader struct {
	scopeFacts      []facts.Envelope
	active          []facts.Envelope
	activeTruncated bool
	activeCalls     [][]facts.Envelope
	activeForFilter func(SupplyChainImpactFactFilter) []facts.Envelope
	kindCalls       [][]string
	filters         []SupplyChainImpactFactFilter
}

func (s *stubSupplyChainImpactFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

func (s *stubSupplyChainImpactFactLoader) ListFactsByKind(
	_ context.Context,
	_ string,
	_ string,
	kinds []string,
) ([]facts.Envelope, error) {
	s.kindCalls = append(s.kindCalls, append([]string(nil), kinds...))
	return append([]facts.Envelope(nil), s.scopeFacts...), nil
}

// ListActivePackageManifestDependencyFactsWithRefusals keeps the shared
// stub on the refusing seam (#10109): it holds no manifest rows, so it
// reports no refusal, matching the pre-#10109 skip for these tests.
func (s *stubSupplyChainImpactFactLoader) ListActivePackageManifestDependencyFactsWithRefusals(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, bool, error) {
	return nil, false, nil
}

func (s *stubSupplyChainImpactFactLoader) ListActiveSupplyChainImpactFacts(
	_ context.Context,
	filter SupplyChainImpactFactFilter,
) ([]facts.Envelope, bool, error) {
	s.filters = append(s.filters, filter)
	if s.activeForFilter != nil {
		return append([]facts.Envelope(nil), s.activeForFilter(filter)...), false, nil
	}
	if len(s.activeCalls) > 0 {
		active := s.activeCalls[0]
		s.activeCalls = s.activeCalls[1:]
		return append([]facts.Envelope(nil), active...), false, nil
	}
	return append([]facts.Envelope(nil), s.active...), s.activeTruncated, nil
}

type recordingSupplyChainImpactWriter struct {
	write SupplyChainImpactWrite
	calls int
	// retracted is echoed back as FactsRetracted so handler tests can drive
	// the #6831 retraction telemetry.
	retracted int
	// repairs is echoed back as StaleCopyRepairs so handler tests can drive
	// the #10765 stale-copy repair telemetry.
	repairs StaleCopyRepairs
	// changed is echoed back as ChangedCVEIDs and touched as TouchedGroupIDs
	// so handler tests can drive the #10972 pass-outcome signals.
	changed []string
	touched []string
}

func (w *recordingSupplyChainImpactWriter) WriteSupplyChainImpactFindings(
	_ context.Context,
	write SupplyChainImpactWrite,
) (SupplyChainImpactWriteResult, error) {
	w.calls++
	w.write = write
	return SupplyChainImpactWriteResult{
		CanonicalWrites:  suppress.SupplyChainImpactCanonicalWrites(write.Findings),
		FactsWritten:     len(write.Findings),
		FactsRetracted:   w.retracted,
		StaleCopyRepairs: w.repairs,
		ChangedCVEIDs:    w.changed,
		TouchedGroupIDs:  w.touched,
	}, nil
}

func TestBuildSupplyChainImpactFindingsClassifiesEvidencePaths(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		sctestutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8),
		sctestutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", sctestutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		sctestutil.VulnerabilityEPSSFact("epss-1", "CVE-2026-0001", "0.71", "0.98"),
		sctestutil.VulnerabilityKEVFact("kev-1", "CVE-2026-0001"),
		sctestutil.PackageConsumptionFactWithRange("consume-1", sctestutil.PackageID, sctestutil.RepositoryID, "1.2.3"),

		sctestutil.VulnerabilityCVEFact("cve-fixed", "CVE-2026-0002", 9.8),
		sctestutil.VulnerabilityAffectedPackageFact("affected-fixed", "CVE-2026-0002", "pkg:npm/fixed", "npm", "fixed", "1.2.3", "1.3.0"),
		sctestutil.PackageConsumptionFactWithRange("consume-fixed", "pkg:npm/fixed", sctestutil.RepositoryID, "1.3.0"),

		sctestutil.VulnerabilityCVEFact("cve-unanchored", "CVE-2026-0003", 5.0),
		sctestutil.VulnerabilityAffectedPackageFact("affected-unanchored", "CVE-2026-0003", "pkg:npm/other", "npm", "other", "", "2.0.0"),

		sctestutil.VulnerabilityCVEFact("cve-unknown", "CVE-2026-0004", 7.5),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)
	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-0001"], SupplyChainImpactAffectedExact)
	if got["CVE-2026-0001"].PriorityReason == "" || !got["CVE-2026-0001"].KnownExploited {
		t.Fatalf("CVE-2026-0001 priority signals missing: %#v", got["CVE-2026-0001"])
	}
	if got["CVE-2026-0001"].RuntimeReachability == "" {
		t.Fatalf("CVE-2026-0001 RuntimeReachability = blank, want package reachability")
	}
	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-0002"], SupplyChainImpactNotAffectedKnownFixed)
	if got["CVE-2026-0002"].RepositoryID == "" {
		t.Fatalf("CVE-2026-0002 RepositoryID = blank, want anchored known-fixed finding")
	}
	if _, ok := got["CVE-2026-0003"]; ok {
		t.Fatalf("CVE-2026-0003 produced an impact finding without owned package, repository, or image evidence: %#v", got["CVE-2026-0003"])
	}
	if _, ok := got["CVE-2026-0004"]; ok {
		t.Fatalf("CVE-2026-0004 produced an impact finding from source-only CVE evidence: %#v", got["CVE-2026-0004"])
	}
}

func TestBuildSupplyChainImpactFindingsDerivesImagePathFromSBOMAttachment(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		sctestutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 8.0),
		sctestutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", sctestutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		sctestutil.SBOMComponentImpactFact("component-1", "doc-1", sctestutil.ImpactPURL),
		sctestutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", sctestutil.ImpactSubjectDigest),
		sctestutil.ContainerImageIdentityImpactFact("image-1", sctestutil.ImpactSubjectDigest, sctestutil.RepositoryID),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0001"]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.SubjectDigest != sctestutil.ImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, sctestutil.ImpactSubjectDigest)
	}
	if !strings.Contains(strings.Join(got.EvidencePath, " -> "), "sbom.component") {
		t.Fatalf("EvidencePath = %#v, want SBOM component path", got.EvidencePath)
	}
}

func TestBuildSupplyChainImpactFindingsRequiresAffectedVersionForExactImpact(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		sctestutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 8.0),
		sctestutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", sctestutil.PackageID, "npm", "example", "", "1.3.0"),
		sctestutil.PackageConsumptionFactWithRange("consume-1", sctestutil.PackageID, sctestutil.RepositoryID, "1.2.3"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0001"]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactPossiblyAffected)
	if got.RuntimeReachability != scfinding.JsTSPackageAPIMissingEvidence {
		t.Fatalf("RuntimeReachability = %q, want JS/TS package API missing evidence", got.RuntimeReachability)
	}
	if got.Confidence != "partial" || got.Reachability == nil || got.Reachability.Confidence != "unknown" {
		t.Fatalf("impact/reachability confidence = %q/%#v, want separate partial impact and unknown reachability", got.Confidence, got.Reachability)
	}
	if !sctestutil.StringSliceContains(got.MissingEvidence, reach.JsTSParserOrSCIPMissingReason) {
		t.Fatalf("MissingEvidence = %#v, want JS/TS parser or SCIP package API gap", got.MissingEvidence)
	}
}

func TestSupplyChainImpactFilterUsesRiskSignalCVEIDs(t *testing.T) {
	t.Parallel()

	filter := evidence.SupplyChainImpactFilter([]facts.Envelope{
		sctestutil.VulnerabilityEPSSFact("epss-1", "CVE-2026-0001", "0.71", "0.98"),
		sctestutil.VulnerabilityKEVFact("kev-1", "CVE-2026-0002"),
	})

	if got, want := strings.Join(filter.CVEIDs, ","), "CVE-2026-0001,CVE-2026-0002"; got != want {
		t.Fatalf("CVEIDs = %q, want %q", got, want)
	}
}

func TestSupplyChainImpactStableFactKeyIncludesRepository(t *testing.T) {
	t.Parallel()

	write := SupplyChainImpactWrite{
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
	}
	left := scwriter.SupplyChainImpactStableFactKey(write, SupplyChainImpactFinding{
		CVEID:         "CVE-2026-0001",
		PackageID:     sctestutil.PackageID,
		RepositoryID:  "repo://example/api",
		SubjectDigest: sctestutil.ImpactSubjectDigest,
	})
	right := scwriter.SupplyChainImpactStableFactKey(write, SupplyChainImpactFinding{
		CVEID:         "CVE-2026-0001",
		PackageID:     sctestutil.PackageID,
		RepositoryID:  "repo://example/worker",
		SubjectDigest: sctestutil.ImpactSubjectDigest,
	})
	if left == right {
		t.Fatalf("stable fact keys collapsed distinct repositories: %q", left)
	}
	if !strings.Contains(left, ":repo://example/api:") {
		t.Fatalf("stable fact key = %q, want repository identity segment", left)
	}
}

func TestSupplyChainImpactStableFactKeyIgnoresSourceScopeGeneration(t *testing.T) {
	t.Parallel()

	finding := SupplyChainImpactFinding{
		CVEID:            "CVE-2026-0001",
		PackageID:        sctestutil.PackageID,
		ObservedVersion:  "1.2.3",
		RequestedRange:   "^1.2.0",
		Status:           SupplyChainImpactAffectedExact,
		RepositoryID:     sctestutil.RepositoryID,
		SubjectDigest:    sctestutil.ImpactSubjectDigest,
		FixedVersion:     "1.3.0",
		MatchReason:      "npm_semver_affected_range",
		Remediation:      SupplyChainImpactRemediation{FirstPatchedVersion: "1.3.0"},
		EvidenceFactIDs:  []string{"cve-1", "affected-1", "consume-1"},
		EvidencePath:     []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedPackageFactKind},
		DetectionProfile: DetectionProfilePrecise,
	}
	writes := []SupplyChainImpactWrite{
		{ScopeID: "vuln-intel://osv/npm/example", GenerationID: "generation-vulnerability-1"},
		{ScopeID: "vuln-intel://osv/npm/example", GenerationID: "generation-vulnerability-2"},
		{ScopeID: "package-registry:npm:example", GenerationID: "generation-package-1"},
	}
	wantKey := scwriter.SupplyChainImpactStableFactKey(writes[0], finding)
	wantFindingID := scwriter.SupplyChainImpactFindingID(finding)
	for _, write := range writes {
		gotKey := scwriter.SupplyChainImpactStableFactKey(write, finding)
		if gotKey != wantKey {
			t.Fatalf("stable fact key differs by source scope/generation: got=%q want=%q for %#v", gotKey, wantKey, write)
		}
		if gotID := scwriter.SupplyChainImpactFindingID(finding); gotID != wantFindingID {
			t.Fatalf("finding id differs by source scope/generation: got=%q want=%q", gotID, wantFindingID)
		}
		if strings.Contains(gotKey, "generation-") || strings.Contains(gotKey, "vuln-intel://") || strings.Contains(gotKey, "package-registry:") {
			t.Fatalf("stable fact key = %q, want canonical logical identity without source scope/generation", gotKey)
		}
	}
}

func TestPostgresSupplyChainImpactWriterPersistsSignalsWithoutPriorityCollapse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 16, 16, 0, 0, 0, time.UTC)
	db := &testutil.FakeExecer{}
	writer := PostgresSupplyChainImpactWriter{
		DB:  newFakeImpactBeginner(db),
		Now: func() time.Time { return now },
	}

	result, err := writer.WriteSupplyChainImpactFindings(context.Background(), SupplyChainImpactWrite{
		FencingToken: 1,
		IntentID:     "intent-impact",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Cause:        "vulnerability evidence observed",
		Findings: []SupplyChainImpactFinding{
			{
				CVEID:               "CVE-2026-0001",
				PackageID:           sctestutil.PackageID,
				PURL:                sctestutil.ImpactPURL,
				ObservedVersion:     "1.2.3",
				RequestedRange:      "^1.2.0",
				FixedVersion:        "1.3.0",
				MatchReason:         "npm_semver_affected_range",
				Status:              SupplyChainImpactAffectedExact,
				Confidence:          "exact",
				CVSSScore:           9.8,
				EPSSProbability:     "0.71",
				EPSSPercentile:      "0.98",
				KnownExploited:      true,
				RuntimeReachability: "package_manifest",
				RepositoryID:        sctestutil.RepositoryID,
				CanonicalWrites:     1,
				EvidenceFactIDs:     []string{"cve-1", "affected-1", "version-1"},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v, want nil", err)
	}
	if result.CanonicalWrites != 1 || result.FactsWritten != 1 {
		t.Fatalf("result = %#v, want one canonical fact", result)
	}
	rows := testutil.DecodeBatchedVersionedFactCalls(t, db.Execs)
	if got, want := len(rows), 1; got != want {
		t.Fatalf("decoded rows = %d, want %d", got, want)
	}
	if got, want := rows[0].SchemaVersion, "1.0.0"; got != want {
		t.Fatalf("schema_version = %v, want %v", got, want)
	}
	if got, want := rows[0].SourceConfidence, facts.SourceConfidenceInferred; got != want {
		t.Fatalf("source_confidence = %v, want %v", got, want)
	}
	payload := unmarshalSupplyChainImpactPayload(t, rows[0].Payload)
	if got, want := payload["impact_status"], string(SupplyChainImpactAffectedExact); got != want {
		t.Fatalf("impact_status = %#v, want %#v", got, want)
	}
	if got, want := payload["requested_range"], "^1.2.0"; got != want {
		t.Fatalf("requested_range = %#v, want %#v", got, want)
	}
	if got, want := payload["match_reason"], "npm_semver_affected_range"; got != want {
		t.Fatalf("match_reason = %#v, want %#v", got, want)
	}
	if _, exists := payload["priority"]; exists {
		t.Fatalf("payload must keep risk signals separate instead of emitting opaque priority: %#v", payload)
	}
	if got, want := payload["known_exploited"], true; got != want {
		t.Fatalf("known_exploited = %#v, want %#v", got, want)
	}
}

func unmarshalSupplyChainImpactPayload(t *testing.T, raw any) map[string]any {
	t.Helper()

	var payload map[string]any
	bytes, ok := raw.([]byte)
	if !ok {
		t.Fatalf("payload arg type = %T, want []byte", raw)
	}
	if err := json.Unmarshal(bytes, &payload); err != nil {
		t.Fatalf("json.Unmarshal payload: %v", err)
	}
	return payload
}

func packageRegistryPackageImpactFact(factID string, packageID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.PackageRegistryPackageFactKind,
		Payload: map[string]any{
			"package_id":      packageID,
			"ecosystem":       "npm",
			"raw_name":        "example",
			"normalized_name": "example",
		},
	}
}
