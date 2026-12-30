// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

const (
	testImpactReferrerDigest      = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	testImpactRepositoryFilterIDs = "git-repository-scope:" + testutil.RepositoryID + "," + testutil.RepositoryID
)

func TestSupplyChainImpactHandlerExpandsActiveEvidenceUntilSBOMImagePathIsLoaded(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			packageRegistryPackageImpactFact("package-1", testutil.PackageID),
		},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			switch {
			case len(filter.PackageIDs) > 0:
				affected := testutil.VulnerabilityAffectedPackageFact(
					"affected-1",
					"CVE-2026-0001",
					testutil.PackageID,
					"npm",
					"example",
					"1.2.3",
					"1.3.0",
				)
				affected.Payload["purl"] = testutil.ImpactPURL
				return []facts.Envelope{
					affected,
				}
			case len(filter.PURLs) > 0:
				return []facts.Envelope{
					testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8),
					testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
				}
			case len(filter.DocumentIDs) > 0:
				return []facts.Envelope{
					testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
				}
			case len(filter.SubjectDigests) > 0:
				return []facts.Envelope{
					testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
				}
			default:
				return nil
			}
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "package-registry:npm:example",
		GenerationID: "generation-package",
		SourceSystem: "package_registry",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "package registry identity observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(loader.filters), 5; got != want {
		t.Fatalf("active evidence loads = %d, want %d: %#v", got, want, loader.filters)
	}
	if got, want := strings.Join(loader.filters[1].PURLs, ","), testutil.ImpactPURL; got != want {
		t.Fatalf("follow-up PURLs = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[2].DocumentIDs, ","), "doc-1"; got != want {
		t.Fatalf("follow-up document IDs = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[3].SubjectDigests, ","), testutil.ImpactSubjectDigest; got != want {
		t.Fatalf("follow-up subject digests = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[4].RepositoryIDs, ","), testImpactRepositoryFilterIDs; got != want {
		t.Fatalf("follow-up repository IDs = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	findingtest.AssertSupplyChainImpactStatus(t, writer.write.Findings[0], SupplyChainImpactAffectedExact)
	if writer.write.Findings[0].SubjectDigest != testutil.ImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", writer.write.Findings[0].SubjectDigest, testutil.ImpactSubjectDigest)
	}
	if writer.write.Findings[0].RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", writer.write.Findings[0].RepositoryID, testutil.RepositoryID)
	}
}

func TestSupplyChainImpactHandlerExpandsActiveEvidenceFromOCIReferrer(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			ociImageReferrerFact(
				"referrer-1",
				testutil.ImpactSubjectDigest,
				testImpactReferrerDigest,
				"application/vnd.cyclonedx+json",
			),
		},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			switch {
			case len(filter.SubjectDigests) > 0:
				return []facts.Envelope{
					testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
					testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
				}
			case len(filter.DocumentIDs) > 0:
				return []facts.Envelope{
					testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
				}
			case len(filter.PURLs) > 0:
				affected := testutil.VulnerabilityAffectedPackageFact(
					"affected-1",
					"CVE-2026-1457",
					testutil.PackageID,
					"npm",
					"example",
					"1.2.3",
					"1.3.0",
				)
				affected.Payload["purl"] = testutil.ImpactPURL
				return []facts.Envelope{
					testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1457", 9.4),
					affected,
				}
			default:
				return nil
			}
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact-oci",
		ScopeID:      "oci-registry://registry.example.com/team/api",
		GenerationID: "generation-oci",
		SourceSystem: "oci_registry",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "OCI image subject evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(loader.filters), 4; got != want {
		t.Fatalf("active evidence loads = %d, want %d: %#v", got, want, loader.filters)
	}
	if got, want := strings.Join(loader.filters[0].SubjectDigests, ","), testutil.ImpactSubjectDigest+","+testImpactReferrerDigest; got != want {
		t.Fatalf("initial subject digests = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[1].DocumentIDs, ","), "doc-1"; got != want {
		t.Fatalf("follow-up document IDs = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[1].RepositoryIDs, ","), testImpactRepositoryFilterIDs; got != want {
		t.Fatalf("document follow-up repository IDs = %q, want %q", got, want)
	}
	if got, want := strings.Join(loader.filters[2].PURLs, ","), testutil.ImpactPURL; got != want {
		t.Fatalf("follow-up PURLs = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	got := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.SubjectDigest != testutil.ImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, testutil.ImpactSubjectDigest)
	}
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "attachment-1")
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "image-1")
}

func TestSupplyChainImpactHandlerLoadsActiveWorkloadIdentityForRepositoryFinding(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0680", 9.1),
			testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0680", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
			testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			if strings.Join(filter.RepositoryIDs, ",") != testImpactRepositoryFilterIDs {
				return nil
			}
			return []facts.Envelope{
				testutil.WorkloadIdentityImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
			}
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      testutil.RepositoryID,
		GenerationID: "generation-repo",
		SourceSystem: "git",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "repository dependency observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	got := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "workload-1")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
	testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
	testutil.AssertContainsString(t, got.MissingEvidence, "service catalog correlation evidence missing")
	if len(got.ServiceIDs) != 0 {
		t.Fatalf("ServiceIDs = %#v, want no service identity without service catalog evidence", got.ServiceIDs)
	}
}

func TestSupplyChainImpactHandlerLoadsRepositoryPackageConsumptionFollowUp(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-1457", 9.4),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-1",
				"CVE-2026-1457",
				testutil.PackageID,
				"npm",
				"example",
				"1.2.3",
				"1.3.0",
			),
			securityAlertRepositoryAlertImpactFact(
				"alert-1",
				testutil.RepositoryID,
				testutil.PackageID,
				"CVE-2026-1457",
			),
		},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			if strings.Join(filter.RepositoryIDs, ",") != testImpactRepositoryFilterIDs {
				return nil
			}
			return []facts.Envelope{
				testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
			}
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "security-alerts:repo",
		GenerationID: "generation-alert",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "provider alert observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	got := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "consume-1")
}

func TestSupplyChainImpactHandlerStopsActiveEvidenceExpansionConservatively(t *testing.T) {
	t.Parallel()

	activeCalls := 0
	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-2635", 8.1),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-1",
				"CVE-2026-2635",
				testutil.PackageID,
				"npm",
				"example",
				"1.2.3",
				"1.3.0",
			),
			testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			if len(filter.PackageIDs) == 0 {
				return nil
			}
			activeCalls++
			return []facts.Envelope{
				packageRegistryPackageImpactFact(
					"package-expansion-"+string(rune('a'+activeCalls)), // #nosec G115 -- activeCalls counts expansion rounds capped at maxSupplyChainImpactActiveEvidenceLoads=8, so 'a'+activeCalls stays an ASCII letter
					"pkg:npm/expansion-"+string(rune('a'+activeCalls)), // #nosec G115 -- activeCalls counts expansion rounds capped at maxSupplyChainImpactActiveEvidenceLoads=8, so 'a'+activeCalls stays an ASCII letter
				),
			}
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      testutil.RepositoryID,
		GenerationID: "generation-repo",
		SourceSystem: "git",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "repository dependency observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(loader.filters), maxSupplyChainImpactActiveEvidenceLoads; got != want {
		t.Fatalf("active evidence loads = %d, want %d: %#v", got, want, loader.filters)
	}
	if got, want := writer.calls, 1; got != want {
		t.Fatalf("writer calls = %d, want %d", got, want)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	got := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	testutil.AssertContainsString(t, got.MissingEvidence, evidence.SupplyChainMissingActiveEvidenceExpansionLimit)
	if !strings.Contains(result.EvidenceSummary, "active_evidence_truncated=true") {
		t.Fatalf("EvidenceSummary = %q, want active evidence truncation marker", result.EvidenceSummary)
	}
}

func TestSupplyChainImpactHandlerRequestsParserFilesOnlyForNPMReachability(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		affected              facts.Envelope
		consumptionPackageID  string
		wantFileRepositoryIDs string
	}{
		{
			name: "maven finding keeps repository follow-up but does not request parser files",
			affected: testutil.VulnerabilityAffectedPackageFact(
				"affected-maven",
				"CVE-2026-118505",
				"pkg:maven/org.example/vulnerable-api",
				"maven",
				"org.example:vulnerable-api",
				"1.2.3",
				"1.3.0",
			),
			consumptionPackageID: "pkg:maven/org.example/vulnerable-api",
		},
		{
			name: "npm finding requests parser files for JS TS package API reachability",
			affected: testutil.VulnerabilityAffectedPackageFact(
				"affected-npm",
				"CVE-2026-118506",
				"pkg:npm/vulnerable-api",
				"npm",
				"vulnerable-api",
				"1.2.3",
				"1.3.0",
			),
			consumptionPackageID:  "pkg:npm/vulnerable-api",
			wantFileRepositoryIDs: testutil.RepositoryID,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			loader := &stubSupplyChainImpactFactLoader{
				scopeFacts: []facts.Envelope{
					testutil.VulnerabilityCVEFact("cve-1", payloadcore.PayloadStr(tc.affected.Payload, "cve_id"), 7.8),
					tc.affected,
					testutil.PackageConsumptionFactWithRange("consume-1", tc.consumptionPackageID, testutil.RepositoryID, "1.2.3"),
				},
			}
			writer := &recordingSupplyChainImpactWriter{}
			handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

			_, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-impact",
				ScopeID:      testutil.RepositoryID,
				GenerationID: "generation-repo",
				SourceSystem: "git",
				Domain:       reducercontract.DomainSupplyChainImpact,
				Cause:        "repository dependency observed",
			})
			if err != nil {
				t.Fatalf("Handle() error = %v, want nil", err)
			}

			if got, want := len(loader.filters), 1; got != want {
				t.Fatalf("active evidence loads = %d, want %d: %#v", got, want, loader.filters)
			}
			filter := loader.filters[0]
			if got, want := strings.Join(filter.RepositoryIDs, ","), testImpactRepositoryFilterIDs; got != want {
				t.Fatalf("RepositoryIDs = %q, want %q", got, want)
			}
			if got := strings.Join(filter.FileRepositoryIDs, ","); got != tc.wantFileRepositoryIDs {
				t.Fatalf("FileRepositoryIDs = %q, want %q", got, tc.wantFileRepositoryIDs)
			}
		})
	}
}

func securityAlertRepositoryAlertImpactFact(
	factID string,
	repositoryID string,
	packageID string,
	cveID string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: facts.SecurityAlertRepositoryAlertFactKind,
		Payload: map[string]any{
			"repository_id": repositoryID,
			"package_id":    packageID,
			"cve_ids":       []any{cveID},
		},
	}
}

// ociImageReferrerFact is a local copy of the sbom_attestation family's test
// fixture helper (see sbom_attestation_attachment_test.go in
// internal/reducer/sbomattest). It carries no sbom_attestation-specific logic
// and Go test files cannot share unexported symbols across package
// boundaries, so it is duplicated here rather than exported cross-package for
// test-only use.
func ociImageReferrerFact(
	factID string,
	subjectDigest string,
	referrerDigest string,
	artifactType string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.OCIImageReferrerFactKind,
		Payload: map[string]any{
			"subject_digest":      subjectDigest,
			"referrer_digest":     referrerDigest,
			"referrer_media_type": artifactType,
			"artifact_type":       artifactType,
		},
	}
}
