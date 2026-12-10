// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type extendedStubLookup struct {
	stubResourceLookup
	images     []ResolvedContainerImage
	shFindings []ResolvedSecurityHubFinding
}

func (l extendedStubLookup) ResolveContainerImagesByDigest(_ context.Context, digests []string) ([]ResolvedContainerImage, error) {
	var out []ResolvedContainerImage
	for _, img := range l.images {
		if slices.Contains(digests, img.Digest) {
			out = append(out, img)
		}
	}
	return out, nil
}

func (l extendedStubLookup) ResolveSecurityHubFindingsByDedupKeys(_ context.Context, accountID string, dedupKeys []string) ([]ResolvedSecurityHubFinding, error) {
	var out []ResolvedSecurityHubFinding
	for _, f := range l.shFindings {
		if f.AccountID == accountID && slices.Contains(dedupKeys, f.DedupKey) {
			out = append(out, f)
		}
	}
	return out, nil
}

type extendedRecordingGraphWriter struct {
	recordingGraphWriter
	postureWrites      [][]secfinding.PostureRow
	postureRetracts    [][]string
	taWrites           [][]secfinding.TrustedAdvisorCheckRow
	taRetracts         [][]string
	detectorSummaries  [][]secfinding.DetectorArchivedSummary
	listedScopeSources []string
}

func (w *extendedRecordingGraphWriter) ListScopeSourceServices(_ context.Context, _, _ []string) ([]string, error) {
	return w.listedScopeSources, nil
}

func (w *extendedRecordingGraphWriter) WriteVulnerabilityPostures(_ context.Context, rows []secfinding.PostureRow, _, _ string) error {
	w.postureWrites = append(w.postureWrites, slices.Clone(rows))
	return nil
}

func (w *extendedRecordingGraphWriter) RetractVulnerabilityPostures(_ context.Context, _ []string, _ string, activeUIDs []string) error {
	w.postureRetracts = append(w.postureRetracts, slices.Clone(activeUIDs))
	return nil
}

func (w *extendedRecordingGraphWriter) WriteTrustedAdvisorChecks(_ context.Context, rows []secfinding.TrustedAdvisorCheckRow, _, _ string) error {
	w.taWrites = append(w.taWrites, slices.Clone(rows))
	return nil
}

func (w *extendedRecordingGraphWriter) RetractTrustedAdvisorChecks(_ context.Context, _ []string, _ string, activeUIDs []string) error {
	w.taRetracts = append(w.taRetracts, slices.Clone(activeUIDs))
	return nil
}

func (w *extendedRecordingGraphWriter) WriteGuardDutyDetectorArchivedSummaries(_ context.Context, rows []secfinding.DetectorArchivedSummary) error {
	w.detectorSummaries = append(w.detectorSummaries, slices.Clone(rows))
	return nil
}

type stubPostureStore struct {
	writes []cloudposture.PostureGenerationWrite
}

func (s *stubPostureStore) ReplaceScopeGeneration(_ context.Context, write cloudposture.PostureGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

type stubSnapshotStore struct {
	batches [][]cloudposture.SnapshotRow
}

func (s *stubSnapshotStore) InsertSnapshots(_ context.Context, rows []cloudposture.SnapshotRow) (int64, error) {
	s.batches = append(s.batches, slices.Clone(rows))
	return int64(len(rows)), nil
}

type stubFindingStore struct {
	writes []cloudposture.FindingGenerationWrite
}

func (s *stubFindingStore) ReplaceScopeGeneration(_ context.Context, write cloudposture.FindingGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

type stubTAChecksStore struct {
	writes []cloudposture.TrustedAdvisorCheckGenerationWrite
}

func (s *stubTAChecksStore) ReplaceChecksScopeGeneration(_ context.Context, write cloudposture.TrustedAdvisorCheckGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

type stubTAResourcesStore struct {
	writes []cloudposture.TrustedAdvisorResourceGenerationWrite
}

func (s *stubTAResourcesStore) ReplaceResourcesScopeGeneration(_ context.Context, write cloudposture.TrustedAdvisorResourceGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

type stubAccountMetadataStore struct {
	writes []cloudposture.AccountMetadataGenerationWrite
}

func (s *stubAccountMetadataStore) ReplaceScopeGeneration(_ context.Context, write cloudposture.AccountMetadataGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return cloudposture.WriteResult{Upserted: int64(len(write.Rows))}, nil
}

func TestContainerImageDigestBridgePositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1:inspector2"
		genID   = "gen-img-1"
	)
	digestUnique := "sha256:" + strings.Repeat("a", 64)
	digestMissing := "sha256:" + strings.Repeat("b", 64)
	digestShared := "sha256:" + strings.Repeat("c", 64)

	makeVulnFinding := func(id, dk, digest, repo string) facts.Envelope {
		p := baseFindingPayload(id, dk, "inspector2", "CRITICAL", "ACTIVE", []map[string]any{
			{
				"resource_type":   "aws_ecr_image",
				"resource_id":     repo + "@" + digest,
				"platform":        "LINUX_AMD64",
				"image_digest":    digest,
				"repository_name": repo,
			},
		})
		p["category"] = "vulnerability"
		p["fix_available"] = true
		p["exploit_available"] = true
		p["epss_score"] = 0.88
		p["cve_id"] = "CVE-2026-12345"
		p["package_name"] = "openssl"
		p["installed_version"] = "3.0.1"
		p["fixed_version"] = "3.0.2"
		p["remediation_action"] = "Upgrade openssl to 3.0.2"
		p["archived_count"] = int64(2)
		return facts.Envelope{
			FactID: id, FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: p,
		}
	}

	lookup := extendedStubLookup{
		images: []ResolvedContainerImage{
			{UID: "oci:unique", Digest: digestUnique, RepositoryID: "123456789012.dkr.ecr.us-east-1.amazonaws.com/payments"},
			{UID: "oci:shared-1", Digest: digestShared, RepositoryID: "123456789012.dkr.ecr.us-east-1.amazonaws.com/api-a"},
			{UID: "oci:shared-2", Digest: digestShared, RepositoryID: "123456789012.dkr.ecr.us-east-1.amazonaws.com/api-b"},
		},
	}

	envelopes := []facts.Envelope{
		// Positive: unique sha256 digest resolves to oci:unique.
		makeVulnFinding("f-pos", "dk-pos", digestUnique, "payments"),
		// Negative: digest missing from graph -> zero image edges, no synthetic node fabricated.
		makeVulnFinding("f-missing", "dk-missing", digestMissing, "ghost"),
		// Negative: tag-only / non-sha256 digest -> rejected cleanly.
		makeVulnFinding("f-tag", "dk-tag", "payments:latest", "payments"),
		// Ambiguous: digest shared across 2 repos and no repository_name -> fails closed.
		makeVulnFinding("f-ambig", "dk-ambig", digestShared, ""),
		// Positive disambiguated: digest shared across 2 repos but repository_name uniquely matches api-b.
		makeVulnFinding("f-disambig", "dk-disambig", digestShared, "api-b"),
	}

	writer := &extendedRecordingGraphWriter{}
	findingStore := &stubFindingStore{}
	snapStore := &stubSnapshotStore{}

	handler := Handler{
		FactLoader:     stubFactLoader{envelopes: envelopes},
		ResourceLookup: lookup,
		GraphWriter:    writer,
		FindingStore:   findingStore,
		SnapshotStore:  snapStore,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-img-1",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 5 {
		t.Fatalf("writes = %d rows, want 5", len(writer.writes[0]))
	}

	byDedup := map[string]secfinding.Row{}
	for _, r := range writer.writes[0] {
		byDedup[r.DedupKey] = r
	}

	pos := byDedup["dk-pos"]
	if len(pos.AffectedImageEdges) != 1 || pos.AffectedImageEdges[0].ImageUID != "oci:unique" || pos.AffectedImageEdges[0].ImageDigest != digestUnique {
		t.Fatalf("positive image edges = %#v, want [oci:unique]", pos.AffectedImageEdges)
	}
	if pos.FixAvailable == nil || !*pos.FixAvailable || pos.ExploitAvailable == nil || !*pos.ExploitAvailable ||
		pos.EPSSScore == nil || *pos.EPSSScore != 0.88 || pos.CVEID == nil || *pos.CVEID != "CVE-2026-12345" ||
		pos.PackageName == nil || *pos.PackageName != "openssl" || pos.InstalledVersion == nil || *pos.InstalledVersion != "3.0.1" ||
		pos.FixedVersion == nil || *pos.FixedVersion != "3.0.2" || pos.RemediationAction == nil || *pos.RemediationAction != "Upgrade openssl to 3.0.2" ||
		pos.ArchivedCount == nil || *pos.ArchivedCount != 2 || pos.Platform == nil || *pos.Platform != "LINUX_AMD64" ||
		pos.ImageDigest == nil || *pos.ImageDigest != digestUnique {
		t.Fatalf("enrichment fields missing on finding row: %+v", pos)
	}

	if len(byDedup["dk-missing"].AffectedImageEdges) != 0 {
		t.Fatalf("missing digest must produce 0 image edges (no placeholders): %#v", byDedup["dk-missing"].AffectedImageEdges)
	}
	if len(byDedup["dk-tag"].AffectedImageEdges) != 0 {
		t.Fatalf("tag-only digest must produce 0 image edges: %#v", byDedup["dk-tag"].AffectedImageEdges)
	}
	if len(byDedup["dk-ambig"].AffectedImageEdges) != 0 {
		t.Fatalf("ambiguous digest must fail closed with 0 image edges: %#v", byDedup["dk-ambig"].AffectedImageEdges)
	}
	disambig := byDedup["dk-disambig"]
	if len(disambig.AffectedImageEdges) != 1 || disambig.AffectedImageEdges[0].ImageUID != "oci:shared-2" {
		t.Fatalf("disambiguated digest = %#v, want [oci:shared-2]", disambig.AffectedImageEdges)
	}

	if len(findingStore.writes) != 1 || len(findingStore.writes[0].Rows) != 5 {
		t.Fatalf("FindingStore writes = %+v, want 5 rows", findingStore.writes)
	}
	if len(snapStore.batches) != 1 || len(snapStore.batches[0]) != 5 {
		t.Fatalf("SnapshotStore batches = %+v, want 5 snapshot rows", snapStore.batches)
	}
}

func TestPostureMaterializationAndPostgresPersistence(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1:inspector2"
		genID   = "gen-posture-1"
	)
	digest := "sha256:" + strings.Repeat("d", 64)
	ec2UID := "aws:123456789012:us-east-1:aws_ec2_instance:i-0posture"

	envelopes := []facts.Envelope{
		{
			FactID: "p-img", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider":                            "aws",
				"source_service":                      "inspector2",
				"account_id":                          "123456789012",
				"region":                              "us-east-1",
				"resource_type":                       "aws_ecr_image",
				"resource_id":                         "payments@" + digest,
				"image_digest":                        digest,
				"image_tags":                          []any{"v1.2.3"},
				"repository_name":                     "payments",
				"platform":                            "LINUX_AMD64",
				"scan_status":                         "ACTIVE",
				"critical_count":                      int64(2),
				"high_count":                          int64(3),
				"medium_count":                        int64(1),
				"low_count":                           int64(0),
				"informational_count":                 int64(0),
				"total_findings_count":                int64(6),
				"public_exploit_count":                int64(1),
				"critical_with_exploit_and_fix_count": int64(1),
				"fix_os_update":                       int64(2),
				"fix_kernel_reboot":                   int64(0),
				"fix_app_dep":                         int64(3),
				"no_fix_yet":                          int64(1),
			},
		},
		{
			FactID: "p-ec2", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider":                            "aws",
				"source_service":                      "inspector2",
				"account_id":                          "123456789012",
				"region":                              "us-east-1",
				"resource_type":                       "aws_ec2_instance",
				"resource_id":                         "i-0posture",
				"resource_arn":                        "arn:aws:ec2:us-east-1:123456789012:instance/i-0posture",
				"scan_status":                         "ACTIVE",
				"critical_count":                      int64(0),
				"high_count":                          int64(1),
				"medium_count":                        int64(0),
				"low_count":                           int64(0),
				"informational_count":                 int64(0),
				"total_findings_count":                int64(1),
				"public_exploit_count":                int64(0),
				"critical_with_exploit_and_fix_count": int64(0),
				"fix_os_update":                       int64(1),
				"fix_kernel_reboot":                   int64(0),
				"fix_app_dep":                         int64(0),
				"no_fix_yet":                          int64(0),
			},
		},
	}

	lookup := extendedStubLookup{
		stubResourceLookup: stubResourceLookup{
			resources: []ResolvedResource{
				{
					UID: ec2UID, ARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-0posture",
					ResourceID: "i-0posture", ResourceType: "aws_ec2_instance",
					AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:ec2",
				},
			},
		},
		images: []ResolvedContainerImage{
			{UID: "oci:posture-img", Digest: digest, RepositoryID: "payments"},
		},
	}

	writer := &extendedRecordingGraphWriter{}
	postureStore := &stubPostureStore{}
	snapStore := &stubSnapshotStore{}

	handler := Handler{
		FactLoader:     stubFactLoader{envelopes: envelopes},
		ResourceLookup: lookup,
		GraphWriter:    writer,
		PostureStore:   postureStore,
		SnapshotStore:  snapStore,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-posture-1",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID:      scopeID,
		GenerationID: genID,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.postureWrites) != 1 || len(writer.postureWrites[0]) != 2 {
		t.Fatalf("postureWrites = %+v, want 2 rows", writer.postureWrites)
	}
	wantImgUID := ComputePostureUID(scopeID, "aws", "inspector2", "123456789012", "us-east-1", "aws_ecr_image", "payments@"+digest)
	var foundImg, foundEC2 bool
	for _, r := range writer.postureWrites[0] {
		if r.UID == wantImgUID {
			foundImg = true
			if len(r.AffectedImageEdges) != 1 || r.AffectedImageEdges[0].ImageUID != "oci:posture-img" {
				t.Fatalf("posture image edges = %#v, want [oci:posture-img]", r.AffectedImageEdges)
			}
		}
		if r.ResourceID == "i-0posture" {
			foundEC2 = true
			if len(r.AffectedResourceEdges) != 1 || r.AffectedResourceEdges[0].ResourceUID != ec2UID {
				t.Fatalf("posture EC2 edges = %#v, want [%s]", r.AffectedResourceEdges, ec2UID)
			}
		}
	}
	if !foundImg || !foundEC2 {
		t.Fatalf("missing expected posture nodes: foundImg=%v foundEC2=%v", foundImg, foundEC2)
	}
	if len(postureStore.writes) != 1 || len(postureStore.writes[0].Rows) != 2 {
		t.Fatalf("PostureStore writes = %+v, want 2 rows", postureStore.writes)
	}
	if len(snapStore.batches) != 1 || len(snapStore.batches[0]) != 2 {
		t.Fatalf("SnapshotStore batches = %+v, want 2 posture snapshot rows", snapStore.batches)
	}
}

func TestGuardDutyAttackSequenceFanOutAndDetectorArchivedSummaryPreservedOnZeroFindingRetract(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1:guardduty"
		gen1    = "gen-gd-1"
		gen2    = "gen-gd-2-zero"
	)

	ec2UID := "aws:123456789012:us-east-1:aws_ec2_instance:i-attack1"
	roleUID := "aws:123456789012:global:aws_iam_role:attack-role"
	s3UID := "aws:123456789012:us-east-1:aws_s3_bucket:attack-bucket"

	lookup := extendedStubLookup{
		stubResourceLookup: stubResourceLookup{
			resources: []ResolvedResource{
				{UID: ec2UID, ARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-attack1", ResourceID: "i-attack1", ResourceType: "aws_ec2_instance", AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:ec2"},
				{UID: roleUID, ARN: "arn:aws:iam::123456789012:role/attack-role", ResourceID: "attack-role", ResourceType: "aws_iam_role", AccountID: "123456789012", ScopeID: "aws:123456789012:aws-global:iam"},
				{UID: s3UID, ARN: "arn:aws:s3:::attack-bucket", ResourceID: "attack-bucket", ResourceType: "aws_s3_bucket", AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:s3"},
				// Ambiguous duplicate bare ID:
				{UID: "dup-1", ResourceID: "shared-id", ResourceType: "aws_ec2_instance", AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:ec2"},
				{UID: "dup-2", ResourceID: "shared-id", ResourceType: "aws_ec2_instance", AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:ec2"},
			},
		},
	}

	attackPayload := baseFindingPayload("gd-seq-1", "dk-seq-1", "guardduty", "CRITICAL", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_id": "i-attack1", "resource_arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-attack1"},
		{"resource_type": "aws_iam_role", "resource_arn": "arn:aws:iam::123456789012:role/attack-role"},
		{"resource_type": "aws_s3_bucket", "resource_arn": "arn:aws:s3:::attack-bucket"},
		{"resource_type": "aws_ec2_instance", "resource_id": "i-missing"},
		{"resource_type": "aws_ec2_instance", "resource_id": "shared-id"},
	})
	attackPayload["finding_type"] = "AttackSequence:IAM/CompromisedCredentials"
	attackPayload["archived_count"] = int64(3)

	detectorEnv := func(gen string) facts.Envelope {
		return facts.Envelope{
			FactID: "det-" + gen, FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: gen,
			Payload: map[string]any{
				"account_id":    "123456789012",
				"region":        "us-east-1",
				"resource_type": "aws_guardduty_detector",
				"resource_id":   "det-1234",
				"attributes": map[string]any{
					"status":                 "ENABLED",
					"archived_finding_count": int64(9),
					"archived_counts_by_type": []any{
						map[string]any{"finding_type": "Recon:EC2/PortProbeUnprotectedPort", "count": int64(6)},
						map[string]any{"finding_type": "Backdoor:EC2/C&CActivity.B", "count": int64(3)},
					},
				},
			},
		}
	}

	writer := &extendedRecordingGraphWriter{listedScopeSources: []string{"guardduty"}}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID: "f-seq", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
				ScopeID: scopeID, GenerationID: gen1, Payload: attackPayload,
			},
			detectorEnv(gen1),
			// Generation 2 has ZERO active findings, ONLY the detector metadata!
			detectorEnv(gen2),
		}},
		ResourceLookup: lookup,
		GraphWriter:    writer,
	}

	// Gen 1: multi-resource fan-out resolves all 3 valid targets, skips missing + ambiguous.
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "gd-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: gen1,
	}); err != nil {
		t.Fatalf("Handle(gen1) error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("writes(gen1) = %+v, want 1 finding row", writer.writes)
	}
	row := writer.writes[0][0]
	if len(row.AffectedResourceEdges) != 3 {
		t.Fatalf("AttackSequence fan-out edges = %d (%#v), want 3 (EC2+IAM+S3)", len(row.AffectedResourceEdges), row.AffectedResourceEdges)
	}
	if row.ArchivedCount == nil || *row.ArchivedCount != 3 {
		t.Fatalf("ArchivedCount = %v, want 3", row.ArchivedCount)
	}

	// Gen 2: zero-finding generation retracts GuardDuty findings AND still writes detector archived summary!
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "gd-2", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: gen2,
	}); err != nil {
		t.Fatalf("Handle(gen2) error = %v", err)
	}
	if len(writer.retracts) < 2 || writer.retracts[1].sourceService != "guardduty" || len(writer.retracts[1].activeUIDs) != 0 {
		t.Fatalf("expected zero-finding guardduty retraction in gen2, got retracts=%+v", writer.retracts)
	}
	if len(writer.detectorSummaries) != 2 || len(writer.detectorSummaries[1]) != 1 {
		t.Fatalf("expected detector archived summary preserved in gen2, got %+v", writer.detectorSummaries)
	}
	det := writer.detectorSummaries[1][0]
	if det.ArchivedFindingCount != 9 || len(det.ArchivedCountsByType) != 2 ||
		det.ArchivedCountsByType[0].FindingType != "Backdoor:EC2/C&CActivity.B" ||
		det.ArchivedCountsByType[1].FindingType != "Recon:EC2/PortProbeUnprotectedPort" {
		t.Fatalf("unexpected detector archived summary: %+v", det)
	}
}

func TestTrustedAdvisorMaterializationSecurityHubDedupAndAccountMetadata(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1:trustedadvisor"
		genID   = "gen-ta-1"
	)

	s3UID := "aws:123456789012:us-east-1:aws_s3_bucket:flagged-bucket"
	existingSHUID := "cloud_security_finding:aws:123456789012:us-east-1:existing-sh"

	lookup := extendedStubLookup{
		stubResourceLookup: stubResourceLookup{
			resources: []ResolvedResource{
				{UID: s3UID, ARN: "arn:aws:s3:::flagged-bucket", ResourceID: "flagged-bucket", ResourceType: "aws_s3_bucket", AccountID: "123456789012", ScopeID: "aws:123456789012:us-east-1:s3"},
			},
		},
		shFindings: []ResolvedSecurityHubFinding{
			{UID: existingSHUID, DedupKey: "shared-sh-ta-dedup", AccountID: "123456789012", Region: "us-east-1"},
		},
	}

	envelopes := []facts.Envelope{
		// Duplicate TA check from both ta_check and security_hub sharing dedup_key -> MUST coalesce into ONE node & ONE Postgres row!
		{
			FactID: "ta-chk-1", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-pub", "dedup_key": "shared-sh-ta-dedup",
				"name": "S3 Bucket Permissions", "status": "WARNING", "source": "ta_check",
				"error_count": int64(1), "warning_count": int64(2), "ok_count": int64(5), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-chk-2", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-pub", "dedup_key": "shared-sh-ta-dedup",
				"name": "S3 Bucket Permissions (SH)", "status": "ERROR", "source": "security_hub",
				"error_count": int64(3), "warning_count": int64(0), "ok_count": int64(5), "suppressed_count": int64(1),
			},
		},
		// Flagged resource (ERROR, not excluded) -> attaches :AFFECTS edge.
		{
			FactID: "ta-res-1", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-pub", "resource_id": "ta-rec-1", "target_resource_id": "flagged-bucket",
				"resource_type": "aws_s3_bucket", "resource_arn": "arn:aws:s3:::flagged-bucket",
				"dedup_key": "res-dk-1", "status": "ERROR", "is_excluded": false,
			},
		},
		// Excluded resource -> persisted in Postgres, NOT attached as active :AFFECTS edge.
		{
			FactID: "ta-res-2", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-pub", "resource_id": "ta-rec-2", "target_resource_id": "flagged-bucket",
				"resource_arn": "arn:aws:s3:::flagged-bucket",
				"dedup_key":    "res-dk-2", "status": "ERROR", "is_excluded": true,
			},
		},
		// AWS Organizations account -> persisted with deterministic environment classification.
		{
			FactID: "org-acct-prod", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_organizations_account", "resource_id": "123456789012",
				"name": "payments-prod", "state": "ACTIVE",
				"tags": map[string]any{"Environment": "production"},
				"attributes": map[string]any{
					"account_id":    "123456789012",
					"org_unit_id":   "ou-prod-1",
					"org_unit_path": "/Root/Production",
				},
			},
		},
		{
			FactID: "org-acct-nonprod", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID, ObservedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_organizations_account", "resource_id": "000000000001",
				"name": "payments-staging", "state": "ACTIVE",
				"attributes": map[string]any{
					"account_id": "000000000001",
					"parent_id":  "ou-dev-1",
				},
			},
		},
	}

	writer := &extendedRecordingGraphWriter{}
	taChecksStore := &stubTAChecksStore{}
	taResourcesStore := &stubTAResourcesStore{}
	acctStore := &stubAccountMetadataStore{}

	handler := Handler{
		FactLoader:                   stubFactLoader{envelopes: envelopes},
		ResourceLookup:               lookup,
		GraphWriter:                  writer,
		TrustedAdvisorChecksStore:    taChecksStore,
		TrustedAdvisorResourcesStore: taResourcesStore,
		AccountMetadataStore:         acctStore,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "ta-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: genID,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if len(writer.taWrites) != 1 || len(writer.taWrites[0]) != 1 {
		t.Fatalf("taWrites = %+v, want 1 deduplicated TrustedAdvisorCheck node", writer.taWrites)
	}
	chk := writer.taWrites[0][0]
	if chk.Source != "ta_check" || !slices.Equal(chk.Sources, []string{"security_hub", "ta_check"}) {
		t.Fatalf("coalesced sources = (%q, %v), want (ta_check, [security_hub ta_check])", chk.Source, chk.Sources)
	}
	if chk.Status != "ERROR" || chk.ErrorCount != 3 || chk.WarningCount != 2 {
		t.Fatalf("coalesced status/counts = (%q, %d, %d), want (ERROR, 3, 2)", chk.Status, chk.ErrorCount, chk.WarningCount)
	}
	if !chk.DeduplicatedAgainstSecurityHub || chk.CanonicalFindingUID != existingSHUID {
		t.Fatalf("expected canonical Security Hub linkage %q, got (%v, %q)", existingSHUID, chk.DeduplicatedAgainstSecurityHub, chk.CanonicalFindingUID)
	}
	if len(chk.AffectedResourceEdges) != 1 || chk.AffectedResourceEdges[0].ResourceUID != s3UID {
		t.Fatalf("AffectedResourceEdges = %#v, want 1 edge to %s (excluding suppressed resource)", chk.AffectedResourceEdges, s3UID)
	}

	if len(taChecksStore.writes) != 1 || len(taChecksStore.writes[0].Rows) != 1 {
		t.Fatalf("TrustedAdvisorChecksStore writes = %+v, want 1 deduplicated check row", taChecksStore.writes)
	}
	if len(taResourcesStore.writes) != 1 || len(taResourcesStore.writes[0].Rows) != 2 {
		t.Fatalf("TrustedAdvisorResourcesStore writes = %+v, want 2 resource rows", taResourcesStore.writes)
	}
	if len(acctStore.writes) != 1 || len(acctStore.writes[0].Rows) != 2 {
		t.Fatalf("AccountMetadataStore writes = %+v, want 2 account rows", acctStore.writes)
	}
	acctByID := map[string]cloudposture.AccountMetadataRow{}
	for _, r := range acctStore.writes[0].Rows {
		acctByID[r.AccountID] = r
	}
	if acctByID["123456789012"].Environment != cloudposture.AccountEnvProd {
		t.Fatalf("prod account env = %q, want PROD", acctByID["123456789012"].Environment)
	}
	if acctByID["000000000001"].Environment != cloudposture.AccountEnvNonProd {
		t.Fatalf("staging account env = %q, want NON-PROD", acctByID["000000000001"].Environment)
	}
}
